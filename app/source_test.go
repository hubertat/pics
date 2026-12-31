package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/hubertat/pics"
)

func TestSaveCopy(t *testing.T) {
	ctx := context.Background()
	files := oneDay()
	files[testDay+"/RAW.ARW"] = "raw bytes"
	a, _ := newApp(t, files)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "RAW.ARW"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := pics.File{Name: "RAW.ARW", Size: 9}
	for _, want := range []string{"RAW (2).ARW", "RAW (3).ARW"} {
		p, err := SaveCopy(ctx, a, testDay, f, dir)
		if b, _ := os.ReadFile(p); err != nil || filepath.Base(p) != want || string(b) != "raw bytes" {
			t.Errorf("%q holds %q, %v; want %s", p, b, err, want)
		}
	}
	f.Size = 10
	if _, err := SaveCopy(ctx, a, testDay, f, dir); !errors.Is(err, pics.ErrMismatch) {
		t.Error("short copy:", err)
	}
	if _, err := SaveCopy(ctx, a, testDay, pics.File{Name: "none.ARW"}, dir); !errors.Is(err, pics.ErrNotFound) {
		t.Error("missing original:", err)
	}
	entries, err := os.ReadDir(dir)
	if b, _ := os.ReadFile(filepath.Join(dir, "RAW.ARW")); err != nil || len(entries) != 3 || string(b) != "mine" {
		t.Errorf("%v, %v, RAW.ARW holds %q", entries, err, b)
	}
}

func TestSaveCopyStops(t *testing.T) {
	files := oneDay()
	files[testDay+"/RAW.ARW"] = "raw bytes"
	a, _ := newApp(t, files)
	f, dir := pics.File{Name: "RAW.ARW", Size: 9}, t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	opened := 0
	s := onOpen{a, func() { opened++; cancel() }}
	for _, when := range []string{"while copying", "before opening"} {
		if _, err := SaveCopy(ctx, s, testDay, f, dir); !errors.Is(err, context.Canceled) {
			t.Error(when, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 || opened != 1 {
		t.Errorf("%v, %v, opened %d times", entries, err, opened)
	}
}

// onOpen calls then when an original has been opened.
type onOpen struct {
	*App
	then func()
}

func (o onOpen) Original(ctx context.Context, path string) (io.ReadCloser, error) {
	r, err := o.App.Original(ctx, path)
	o.then()
	return r, err
}
