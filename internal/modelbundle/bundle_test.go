package modelbundle

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	license, err := os.ReadFile("../../licenses/plamo-community/LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range append(slices.Clone(files), weights) {
		data := []byte("fixture")
		if file.name == "config.json" {
			data = []byte(`{"model_type":"plamo3"}`)
		}
		if file.name == "LICENSE.txt" {
			data = license
		}
		path := filepath.Join(dir, file.source)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBundleSnapshot(t *testing.T) {
	source := fixture(t)
	var a, b bytes.Buffer
	if err := Pack(context.Background(), &a, source); err != nil {
		t.Fatal(err)
	}
	if err := Pack(context.Background(), &b, source); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("package identity is nondeterministic")
	}
	path := filepath.Join(t.TempDir(), "sealed.model")
	if err := os.WriteFile(path, a.Bytes(), 0400); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Unpack(context.Background(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(snapshot)
	if err := os.WriteFile(filepath.Join(source, "tokenizer.jsonl"), []byte("mutated"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(snapshot, "tokenizer.jsonl"))
	if err != nil || string(got) != "fixture" {
		t.Fatalf("mutable snapshot: %q %v", got, err)
	}
	for _, file := range append(slices.Clone(files), weights) {
		info, err := os.Stat(filepath.Join(snapshot, file.name))
		if err != nil || info.Mode().Perm() != 0400 {
			t.Fatalf("snapshot mode: %v %v", info, err)
		}
	}
}

const (
	shardOne = "model-00001-of-00002.safetensors"
	shardTwo = "model-00002-of-00002.safetensors"
)

func shardedFixture(t *testing.T) string {
	t.Helper()
	dir := fixture(t)
	if err := os.Remove(filepath.Join(dir, weights.source)); err != nil {
		t.Fatal(err)
	}
	license, err := os.ReadFile("../../licenses/plamo-community/LICENSE-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "LICENSE/en"), license, 0600); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		shardIndex.source:      `{"metadata":{"total_size":6},"weight_map":{"z":"` + shardTwo + `","x":"` + shardOne + `","y":"` + shardOne + `"}}`,
		shardOne:               "abcd",
		shardTwo:               "ef",
		"unlisted.safetensors": "ignored",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestShardedBundleSnapshot(t *testing.T) {
	source := shardedFixture(t)
	var a, b bytes.Buffer
	for _, out := range []*bytes.Buffer{&a, &b} {
		if err := Pack(t.Context(), out, source); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("sharded package identity is nondeterministic")
	}
	archive := tar.NewReader(bytes.NewReader(a.Bytes()[len(Magic):]))
	var names []string
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
	}
	want := make([]string, 0, len(files)+3)
	for _, spec := range files {
		want = append(want, spec.name)
	}
	want = append(want, shardIndex.name, shardOne, shardTwo)
	if !slices.Equal(names, want) {
		t.Fatalf("archive entries %q, want %q", names, want)
	}
	path := filepath.Join(t.TempDir(), "sharded.model")
	if err := os.WriteFile(path, a.Bytes(), 0400); err != nil {
		t.Fatal(err)
	}
	dir, err := Unpack(t.Context(), path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{shardIndex.name, shardOne, shardTwo} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil || st.Mode().Perm() != 0400 || !bytes.Equal(got, want) {
			t.Fatalf("snapshot %s: contents=%q, mode=%v, error=%v", name, got, st, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	parent := t.TempDir()
	dir, err = Unpack(ctx, path, parent)
	entries, readErr := os.ReadDir(parent)
	if !errors.Is(err, context.Canceled) || readErr != nil || dir != "" || len(entries) != 0 {
		t.Fatalf("canceled sharded unpack leaked snapshot: dir=%q, entries=%v, error=%v, read=%v", dir, entries, err, readErr)
	}
}

func TestShardedBundleRejectsUnsafeSource(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(dir string) error
	}{
		{"path traversal", func(dir string) error {
			data := `{"weight_map":{"x":"` + shardOne + `","y":"../` + shardTwo + `"}}`
			return os.WriteFile(filepath.Join(dir, shardIndex.source), []byte(data), 0600)
		}},
		{"missing shard", func(dir string) error {
			return os.Remove(filepath.Join(dir, shardTwo))
		}},
		{"symlinked shard", func(dir string) error {
			target := filepath.Join(dir, shardTwo)
			if err := os.Remove(target); err != nil {
				return err
			}
			return os.Symlink(shardOne, target)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := shardedFixture(t)
			if err := test.change(dir); err != nil {
				t.Fatal(err)
			}
			if err := Pack(t.Context(), io.Discard, dir); err == nil {
				t.Fatal("unsafe sharded checkpoint accepted")
			}
		})
	}
}

func TestShardedBundleRejectsUnsafeArchive(t *testing.T) {
	for _, second := range []string{"../" + shardTwo, shardOne} {
		t.Run(second, func(t *testing.T) {
			source := shardedFixture(t)
			var buf bytes.Buffer
			buf.WriteString(Magic)
			writer := tar.NewWriter(&buf)
			for _, spec := range append(slices.Clone(files), shardIndex) {
				data, err := os.ReadFile(filepath.Join(source, spec.source))
				if err != nil {
					t.Fatal(err)
				}
				if err := archiveFile(writer, spec, bytes.NewReader(data), int64(len(data))); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{shardOne, second} {
				if err := archiveFile(writer, fileSpec{name: name}, strings.NewReader("data"), 4); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "unsafe.model")
			if err := os.WriteFile(path, buf.Bytes(), 0400); err != nil {
				t.Fatal(err)
			}
			parent := t.TempDir()
			dir, err := Unpack(t.Context(), path, parent)
			entries, readErr := os.ReadDir(parent)
			if err == nil || readErr != nil || dir != "" || len(entries) != 0 {
				t.Fatalf("unsafe sharded archive accepted or leaked: dir=%q, entries=%v, error=%v, read=%v", dir, entries, err, readErr)
			}
		})
	}
}

func TestBundleRejectsUnsafeSource(t *testing.T) {
	for _, kind := range []string{"symlink", "fifo", "missing", "bad-license"} {
		t.Run(kind, func(t *testing.T) {
			source := fixture(t)
			target := filepath.Join(source, "tokenizer.jsonl")
			if kind == "bad-license" {
				target = filepath.Join(source, "LICENSE/en")
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "symlink":
				if err := os.Symlink(filepath.Join(source, "config.json"), target); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := unix.Mkfifo(target, 0600); err != nil {
					t.Fatal(err)
				}
			case "bad-license":
				if err := os.WriteFile(target, []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			err := Pack(context.Background(), &buf, source)
			if kind == "bad-license" {
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(t.TempDir(), "bad.model")
				if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
				parent := t.TempDir()
				dir, err := Unpack(context.Background(), path, parent)
				entries, _ := os.ReadDir(parent)
				if err == nil || dir != "" || len(entries) != 0 {
					t.Fatalf("bad license accepted or leaked snapshot: %q %v %v", dir, err, entries)
				}
			} else if err == nil {
				t.Fatal("unsafe source accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Pack(ctx, io.Discard, fixture(t)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestBundleRejectsArchiveEntries(t *testing.T) {
	for _, header := range []*tar.Header{
		{Name: "../outside", Typeflag: tar.TypeReg, Size: 1},
		{Name: "config.json", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "config.json", Typeflag: tar.TypeReg, Size: 2 << 20},
	} {
		t.Run(header.Name+string(header.Typeflag), func(t *testing.T) {
			var buf bytes.Buffer
			buf.WriteString(Magic)
			writer := tar.NewWriter(&buf)
			if err := writer.WriteHeader(header); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "bad.model")
			if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			parent := t.TempDir()
			dir, err := Unpack(context.Background(), path, parent)
			entries, _ := os.ReadDir(parent)
			if err == nil || dir != "" || len(entries) != 0 {
				t.Fatalf("unsafe archive accepted or leaked: %q %v", dir, err)
			}
		})
	}
}
