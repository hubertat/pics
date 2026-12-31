package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/hubertat/pics"
)

// Source is a library to browse, rate and tag: an *App or, for one on a server, a *Client.
type Source interface {
	Collections(ctx context.Context) ([]pics.CollectionInfo, error)
	Days(ctx context.Context, collection string) ([]pics.DayInfo, error)
	Day(ctx context.Context, path string) (pics.Day, error)
	Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error)
	Tags(ctx context.Context) ([]pics.TagCount, error)
	SetRating(ctx context.Context, day, key string, r pics.Rating) (pics.Capture, error)
	EditTags(ctx context.Context, day, key string, add, remove []string) (pics.Capture, error)
	Preview(ctx context.Context, path string, max int) ([]byte, error)
	Original(ctx context.Context, path string) (io.ReadCloser, error)
}

// Importer is a library to import into and to verify.
type Importer interface {
	Target
	Verify(ctx context.Context, path string, report func(pics.Check) error) error
}

// ErrOffline means that the server gave no usable answer; a change may have been saved or not.
var ErrOffline = errors.New("no answer from the server")

// Original opens an archived file.
func (a *App) Original(_ context.Context, path string) (io.ReadCloser, error) {
	f, err := a.lib.OpenFile(path)
	if err != nil {
		return nil, err // not a nil *os.File in a non-nil interface
	}
	return f, nil
}

// SaveCopy copies an original into dir and returns the new path. A name that is taken
// gets a number. No file stays if ctx ends.
func SaveCopy(ctx context.Context, s Source, day string, f pics.File, dir string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r, err := s.Original(ctx, day+"/"+f.Name)
	if err != nil {
		return "", err
	}
	defer r.Close()
	ext := path.Ext(f.Name)
	name := filepath.Join(dir, f.Name)
	var w *os.File
	for n := 2; ; n++ {
		w, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		name = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(f.Name, ext), n, ext))
	}
	if err != nil {
		return "", err
	}
	size, err := io.Copy(w, contextReader{ctx, r})
	if err == nil && size != f.Size {
		err = fmt.Errorf("%w: %s: received %d of %d bytes", pics.ErrMismatch, f.Name, size, f.Size)
	}
	if err = errors.Join(err, w.Close()); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// contextReader stops between two chunks when ctx has ended; a local file does not look.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
