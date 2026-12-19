//go:build linux

package publication

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
)

func TestReserveCreateDefersStage(t *testing.T) {
	for _, mode := range []string{"cancel", "source", "destination", "publish"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			src, out := filepath.Join(root, "source"), filepath.Join(root, "result")
			original := bytes.Repeat([]byte("s"), 2000)
			if err := os.WriteFile(src, original, 0600); err != nil {
				t.Fatal(err)
			}
			limits := config.DefaultLimits()
			limits.ArtifactBytes = len(original)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r, err := ReserveCreate(ctx, src, out, limits)
			if errors.Is(err, ErrUnsupportedFilesystem) {
				t.Skip("requires ext4/Btrfs")
			}
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if !bytes.Equal(r.SourceSnapshot(), original) || r.runDir != nil {
				t.Fatal("early stage or invalid snapshot")
			}
			if _, err := ReserveCreate(ctx, src, out, limits); !errors.Is(err, ErrBusy) {
				t.Fatal("reservation did not lock parents")
			}
			switch mode {
			case "cancel":
				cancel()
			case "source":
				if err := os.WriteFile(src, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			case "destination":
				if err := os.WriteFile(out, []byte("external"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err = r.Stage(ctx, func(w io.Writer) error {
				if mode != "publish" {
					t.Fatal("wrote after change")
				}
				_, err := io.WriteString(w, "complete")
				return err
			}, func(rd io.Reader) error {
				b, err := io.ReadAll(rd)
				if string(b) != "complete" {
					t.Fatal("bad stage")
				}
				return err
			})
			if mode == "publish" {
				if err != nil {
					t.Fatal(err)
				}
				res, err := r.Publish(ctx)
				if err != nil || res.State != Published {
					t.Fatal("failed to publish")
				}
			} else {
				if mode == "cancel" && !errors.Is(err, context.Canceled) || mode != "cancel" && !errors.Is(err, ErrChanged) {
					t.Fatal(err)
				}
				if r.runDir != nil {
					t.Fatal("created orphan stage")
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if mode != "publish" {
				matches, err := filepath.Glob(filepath.Join(root, ".yakuori-run-*"))
				if err != nil || len(matches) != 0 {
					t.Fatal("left work behind")
				}
			}
			switch raw, err := os.ReadFile(out); mode {
			case "destination":
				if err != nil || string(raw) != "external" {
					t.Fatal("changed external file")
				}
			case "publish":
				if err != nil || string(raw) != "complete" {
					t.Fatal("missing publication")
				}
			default:
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("unexpected output")
				}
			}
		})
	}
}
