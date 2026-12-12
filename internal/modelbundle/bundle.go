// Package modelbundle stores the files of a PLaMo 3 checkpoint in one deterministic artifact.
package modelbundle

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const Magic = "YAKPLM3\n"
const LicenseSHA256 = "d9979039b8f1a96fa81e1be61c4550d06f8542b25119e3f765c7c011a68597fb"
const currentLicenseSHA256 = "0a91796807d0f1641a0543f2ace9a973190d3acd71a6336251988af410d6c2f7"

type fileSpec struct {
	source, name string
	limit        int64
}

var files = []fileSpec{
	{"config.json", "config.json", 1 << 20},
	{"generation_config.json", "generation_config.json", 1 << 20},
	{"tokenizer_config.json", "tokenizer_config.json", 2 << 20},
	{"tokenizer.jsonl", "tokenizer.jsonl", 32 << 20},
	{"chat_template.jinja", "chat_template.jinja", 128 << 10},
	{"LICENSE/en", "LICENSE.txt", 64 << 10},
}

var weights = fileSpec{"model.safetensors", "model.safetensors", (8 << 30) - 1}
var shardIndex = fileSpec{"model.safetensors.index.json", "model.safetensors.index.json", 1 << 20}

// The largest supported official checkpoint uses fourteen shards below 5 GiB each.
const (
	maxShards = 16
	shardSize = 5 << 30
)

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// Pack copies only the inference files, using pinned directory descriptors and no symlink traversal.
func Pack(ctx context.Context, dst io.Writer, source string) (err error) {
	root, err := unix.Open(source, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Close(root)) }()
	if _, err = io.WriteString(dst, Magic); err != nil {
		return err
	}
	writer := tar.NewWriter(dst)
	for _, spec := range files {
		if err := packFile(ctx, writer, root, spec); err != nil {
			return err
		}
	}
	var stat unix.Stat_t
	switch err := unix.Fstatat(root, weights.source, &stat, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if err := packFile(ctx, writer, root, weights); err != nil {
			return err
		}
	case errors.Is(err, unix.ENOENT):
		if err := packShards(ctx, writer, root); err != nil {
			return err
		}
	default:
		return err
	}
	return writer.Close()
}

func packFile(ctx context.Context, writer *tar.Writer, root int, spec fileSpec) (err error) {
	f, size, err := openRegularSource(root, spec)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return archiveFile(writer, spec, contextReader{ctx, f}, size)
}

func packShards(ctx context.Context, writer *tar.Writer, root int) (err error) {
	f, size, err := openRegularSource(root, shardIndex)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data := make([]byte, size)
	if _, err := io.ReadFull(contextReader{ctx, f}, data); err != nil {
		return err
	}
	shards, err := parseShardIndex(data)
	if err != nil {
		return err
	}
	if err := archiveFile(writer, shardIndex, bytes.NewReader(data), size); err != nil {
		return err
	}
	for _, shard := range shards {
		if err := packFile(ctx, writer, root, shard); err != nil {
			return err
		}
	}
	return nil
}

func archiveFile(writer *tar.Writer, spec fileSpec, data io.Reader, size int64) error {
	if err := writer.WriteHeader(&tar.Header{Name: spec.name, Mode: 0400, Size: size, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
		return err
	}
	_, err := io.CopyN(writer, data, size)
	return err
}

func openRegularSource(root int, spec fileSpec) (*os.File, int64, error) {
	f, err := openSource(root, spec.source)
	if err != nil {
		return nil, 0, fmt.Errorf("PLaMo checkpoint missing or unsafe %s: %w", spec.source, err)
	}
	info, err := f.Stat()
	if err != nil {
		return nil, 0, errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > spec.limit {
		return nil, 0, errors.Join(fmt.Errorf("invalid PLaMo checkpoint file %s", spec.source), f.Close())
	}
	return f, info.Size(), nil
}

func openSource(root int, name string) (*os.File, error) {
	dir := root
	if name == "LICENSE/en" {
		fd, err := unix.Openat(root, "LICENSE", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		defer unix.Close(fd)
		dir = fd
		name = "en"
	}
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func Is(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, len(Magic))
	n, err := io.ReadFull(f, buf)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	return n == len(Magic) && string(buf) == Magic, err
}

// Unpack accepts the exact uncompressed format and returns a private read-only snapshot.
// The caller removes it after both loaders have consumed it; Linux keeps mapped weights alive after unlink.
func Unpack(ctx context.Context, path, parent string) (snapshot string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil && snapshot != "" {
			err = errors.Join(err, os.RemoveAll(snapshot))
			snapshot = ""
		}
	}()
	magic := make([]byte, len(Magic))
	if _, err = io.ReadFull(f, magic); err != nil {
		return "", err
	}
	if string(magic) != Magic {
		return "", errors.New("unsupported model bundle")
	}
	snapshot, err = os.MkdirTemp(parent, "yakuori-plamo3-*")
	if err != nil {
		return "", err
	}
	reader := tar.NewReader(contextReader{ctx, f})
	for _, spec := range files {
		if err = unpackFile(reader, snapshot, spec); err != nil {
			return snapshot, err
		}
	}
	if err = validate(snapshot); err != nil {
		return snapshot, err
	}
	if err = unpackWeights(reader, snapshot); err != nil {
		return snapshot, err
	}
	if _, err = reader.Next(); err == nil {
		return snapshot, errors.New("model bundle has additional entries")
	} else if !errors.Is(err, io.EOF) {
		return snapshot, fmt.Errorf("read model bundle end: %w", err)
	}
	return snapshot, nil
}

func unpackFile(reader *tar.Reader, snapshot string, spec fileSpec) error {
	h, err := reader.Next()
	if err != nil {
		return fmt.Errorf("read model bundle: %w", err)
	}
	if err := checkEntry(h, spec); err != nil {
		return err
	}
	return writeSnapshot(reader, snapshot, spec, h.Size)
}

func unpackWeights(reader *tar.Reader, snapshot string) error {
	h, err := reader.Next()
	if err != nil {
		return fmt.Errorf("read PLaMo bundle weights: %w", err)
	}
	if h.Name == weights.name {
		if err := checkEntry(h, weights); err != nil {
			return err
		}
		return writeSnapshot(reader, snapshot, weights, h.Size)
	}
	if err := checkEntry(h, shardIndex); err != nil {
		return err
	}
	data := make([]byte, h.Size)
	if _, err := io.ReadFull(reader, data); err != nil {
		return err
	}
	shards, err := parseShardIndex(data)
	if err != nil {
		return err
	}
	if err := writeSnapshot(bytes.NewReader(data), snapshot, shardIndex, h.Size); err != nil {
		return err
	}
	for _, shard := range shards {
		if err := unpackFile(reader, snapshot, shard); err != nil {
			return err
		}
	}
	return nil
}

func checkEntry(h *tar.Header, spec fileSpec) error {
	if h.Name != spec.name || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > spec.limit {
		return errors.New("unsupported model bundle entry")
	}
	return nil
}

func writeSnapshot(data io.Reader, dir string, spec fileSpec, size int64) error {
	out, err := os.OpenFile(filepath.Join(dir, spec.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(out, data, size)
	return errors.Join(copyErr, out.Close())
}

func parseShardIndex(data []byte) ([]fileSpec, error) {
	var index struct {
		WeightMap map[string]string `json:"weight_map"`
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("invalid PLaMo shard index: %w", err)
	}
	names := make(map[string]struct{})
	for tensor, name := range index.WeightMap {
		if tensor == "" {
			return nil, errors.New("empty tensor name in PLaMo shard index")
		}
		names[name] = struct{}{}
		if len(names) > maxShards {
			return nil, errors.New("too many PLaMo checkpoint shards")
		}
	}
	if len(names) < 2 {
		return nil, errors.New("PLaMo shard index must name at least two shards")
	}
	specs := make([]fileSpec, len(names))
	for i := range specs {
		name := fmt.Sprintf("model-%05d-of-%05d.safetensors", i+1, len(specs))
		if _, ok := names[name]; !ok {
			return nil, fmt.Errorf("PLaMo shard index does not name %s", name)
		}
		specs[i] = fileSpec{name, name, shardSize}
	}
	return specs, nil
}

func validate(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return err
	}
	var cfg struct {
		ModelType string `json:"model_type"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.ModelType != "plamo3" {
		return errors.New("model bundle requires a PLaMo 3 config")
	}
	license, err := os.ReadFile(filepath.Join(dir, "LICENSE.txt"))
	if err != nil {
		return err
	}
	switch fmt.Sprintf("%x", sha256.Sum256(license)) {
	case LicenseSHA256, currentLicenseSHA256:
	default:
		return errors.New("unrecognized PLaMo Community License")
	}
	return nil
}
