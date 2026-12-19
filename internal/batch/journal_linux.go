//go:build linux

// Package batch executes a bounded Generic JSON plan using a local translation
// engine. Progress describes validated private artifacts, never editable input.
package batch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"golang.org/x/sys/unix"
)

const (
	manifestName = "manifest.jsonl"
	maxManifest  = 16 << 20
	running      = "running"
	failed       = "failed"
	canceled     = "canceled"
	done         = "done"
	ready        = "ready"
	published    = "published"
)

var (
	ErrManifest    = errors.New("inconsistent batch manifest or settings")
	ErrWork        = errors.New("batch directory unavailable, unsafe or busy")
	ErrRetry       = errors.New("batch retry must identify the single interrupted or failed batch")
	ErrChanged     = errors.New("batch or translation memory verification failed")
	ErrUnconfirmed = errors.New("matching output without final publication event")
)

type header struct {
	Schema      string                 `json:"schema"`
	Plan        *genericjson.BatchPlan `json:"plan"`
	Backend     string                 `json:"backend"`
	Model       string                 `json:"model"`
	ModelSHA256 string                 `json:"model_sha256"`
	Profile     string                 `json:"profile_sha256"`
	Destination string                 `json:"output_path_sha256"`
}

type event struct {
	State     string `json:"state"`
	Number    int    `json:"batch,omitempty"`
	Attempt   int    `json:"attempt,omitempty"`
	Output    string `json:"output_sha256,omitempty"`
	Committed bool   `json:"tm_committed"`
}

type record struct {
	Event event  `json:"event"`
	Chain string `json:"chain_sha256"`
}

func digest(p []byte) string {
	h := sha256.Sum256(p)
	return hex.EncodeToString(h[:])
}

func validDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// One sequential worker means only a prefix can be complete. A trailing
// "running" event is an interrupted attempt and needs an explicit retry.
type progress struct {
	total    int
	complete []event
	current  event
	final    event
}

func (p *progress) apply(e event) error {
	if len(p.complete) == p.total {
		if e.Number != 0 || e.Attempt != 0 || e.Committed || !validDigest(e.Output) {
			return ErrManifest
		}
		switch {
		case e.State == ready && p.final.State == "":
		case e.State == published && p.final.State == ready && e.Output == p.final.Output:
		default:
			return ErrManifest
		}
		p.final = e
		return nil
	}
	if e.Number != len(p.complete)+1 || e.Attempt <= 0 {
		return ErrManifest
	}
	if e.State == running {
		if e.Output != "" || e.Committed || e.Attempt != p.current.Attempt+1 {
			return ErrManifest
		}
		p.current = e
		return nil
	}
	if p.current.State != running || p.current.Attempt != e.Attempt {
		return ErrManifest
	}
	switch e.State {
	case failed, canceled:
		if e.Output != "" {
			return ErrManifest
		}
		p.current = e
	case done:
		if !e.Committed || !validDigest(e.Output) {
			return ErrManifest
		}
		p.complete = append(p.complete, e)
		p.current = event{}
	default:
		return ErrManifest
	}
	return nil
}

type journal struct {
	progress
	dir, file *os.File
	path      string
	chain     string
	raw       []byte
}

func openPrivate(parent int, name string, flags int, mode uint64) (*os.File, error) {
	fd, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: uint64(flags | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK), Mode: mode, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func privateFile(f *os.File, directory bool) bool {
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		return false
	}
	if directory {
		return st.Mode&unix.S_IFMT == unix.S_IFDIR
	}
	return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1
}

func openJournal(path string, h header, create, readOnly bool) (*journal, error) {
	path = strings.TrimRight(path, "/")
	parent, name := filepath.Split(path)
	if parent == "" {
		parent = "."
	}
	if name == "" || name == "." || name == ".." {
		return nil, ErrWork
	}
	base, err := openPrivate(unix.AT_FDCWD, parent, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, ErrWork
	}
	defer base.Close()
	if create {
		if err = unix.Mkdirat(int(base.Fd()), name, 0700); err != nil {
			return nil, ErrWork
		}
		if err = base.Sync(); err != nil {
			return nil, ErrWork
		}
	}
	dir, err := openPrivate(int(base.Fd()), name, unix.O_DIRECTORY|unix.O_RDONLY, 0)
	if err != nil {
		return nil, ErrWork
	}
	if !privateFile(dir, true) || unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		dir.Close()
		return nil, ErrWork
	}
	flags := unix.O_RDWR | unix.O_APPEND
	var mode uint64
	if create {
		flags |= unix.O_CREAT | unix.O_EXCL
		mode = 0600
	} else if readOnly {
		flags = unix.O_RDONLY
	}
	file, err := openPrivate(int(dir.Fd()), manifestName, flags, mode)
	if err != nil {
		dir.Close()
		return nil, ErrWork
	}
	j := &journal{dir: dir, file: file, path: path, progress: progress{total: len(h.Plan.Batches)}}
	if !privateFile(file, false) {
		j.close()
		return nil, ErrWork
	}
	first, err := json.Marshal(h)
	if err == nil && len(first)+1 <= maxManifest {
		j.chain = digest(first)
		if create {
			if err = j.write(first); err == nil {
				err = dir.Sync()
			}
		} else {
			err = j.load(first)
		}
	} else {
		err = ErrManifest
	}
	if err != nil {
		j.close()
		return nil, err
	}
	return j, nil
}

func (j *journal) close() error { return errors.Join(j.file.Close(), j.dir.Close()) }

// Derive every path from a sequential attempt, never from serialized text.
func (j *journal) attempt(e event) string {
	return filepath.Join(j.path, attemptName(e.Number, e.Attempt))
}

func attemptName(number, attempt int) string {
	return fmt.Sprintf("batch-%04d-attempt-%04d", number, attempt)
}

func (j *journal) unchanged() bool {
	current, err := j.file.Stat()
	if err != nil || current.Size() != int64(len(j.raw)) {
		return false
	}
	at, err := os.Lstat(filepath.Join(j.path, manifestName))
	return err == nil && os.SameFile(at, current) && privateFile(j.file, false)
}

func (j *journal) write(line []byte) error {
	if !j.unchanged() || int64(len(line))+1+int64(len(j.raw)) > maxManifest {
		return ErrManifest
	}
	n, err := j.file.Write(append(line, '\n'))
	if err != nil {
		return err
	}
	if n != len(line)+1 {
		return io.ErrShortWrite
	}
	j.raw = append(j.raw, line...)
	j.raw = append(j.raw, '\n')
	return j.file.Sync()
}

func (j *journal) encode(e event) ([]byte, string, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, "", err
	}
	chain := digest(append([]byte(j.chain), raw...))
	line, err := json.Marshal(record{e, chain})
	return line, chain, err
}

func (j *journal) append(e event) error {
	line, chain, err := j.encode(e)
	if err != nil {
		return err
	}
	// Reserve space for the result of the attempt and final publication.
	if e.State == running && int64(len(j.raw))+2048 > maxManifest {
		return ErrManifest
	}
	p := j.progress
	if err = p.apply(e); err != nil {
		return err
	}
	if err = j.write(line); err != nil {
		return err
	}
	j.progress, j.chain = p, chain
	return nil
}

func (j *journal) load(first []byte) error {
	raw, err := io.ReadAll(io.LimitReader(j.file, maxManifest+1))
	if err != nil || len(raw) > maxManifest || len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return ErrManifest
	}
	j.raw = raw
	line, rest, _ := bytes.Cut(raw, []byte{'\n'})
	if !bytes.Equal(line, first) || !j.unchanged() {
		return ErrManifest
	}
	for len(rest) > 0 {
		line, rest, _ = bytes.Cut(rest, []byte{'\n'})
		var rec record
		if len(line) > 1024 || json.Unmarshal(line, &rec) != nil {
			return ErrManifest
		}
		exact, chain, err := j.encode(rec.Event)
		if err != nil || !bytes.Equal(exact, line) || j.apply(rec.Event) != nil {
			return ErrManifest
		}
		j.chain = chain
	}
	return nil
}

// A lost journal tail must not make an existing attempt look unstarted.
// Ignore the contents of failed attempts. They remain recovery evidence.
func (j *journal) checkWorkspace() error {
	dir, err := openPrivate(unix.AT_FDCWD, j.path, unix.O_DIRECTORY|unix.O_RDONLY, 0)
	if err != nil {
		return ErrWork
	}
	defer dir.Close()
	original, err := j.dir.Stat()
	if err != nil {
		return ErrWork
	}
	current, err := dir.Stat()
	if err != nil || !os.SameFile(original, current) || !privateFile(dir, true) {
		return ErrWork
	}
	known := map[string]bool{manifestName: true}
	for _, e := range append(j.complete, j.current) {
		for i := 1; i <= e.Attempt; i++ {
			known[attemptName(e.Number, i)] = true
		}
	}
	for {
		names, err := dir.Readdirnames(256)
		for _, name := range names {
			if !known[name] {
				return ErrManifest
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrWork
		}
	}
}

func (j *journal) check() error {
	if err := j.checkWorkspace(); err != nil {
		return err
	}
	if !j.unchanged() {
		return ErrManifest
	}
	data, err := io.ReadAll(io.NewSectionReader(j.file, 0, int64(len(j.raw))+1))
	if err != nil || !bytes.Equal(data, j.raw) {
		return ErrManifest
	}
	return nil
}
