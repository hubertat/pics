package app

import (
	"context"
	"runtime"

	"github.com/hubertat/pics/archive"
)

// previews holds a slot for each preview being made: a decode can need the memory of a whole original.
var previews = make(chan struct{}, min(4, runtime.NumCPU()))

// Preview returns an upright JPEG of an archived photo, see archive.Preview.
func (a *App) Preview(ctx context.Context, path string, max int) ([]byte, error) {
	select {
	case previews <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-previews }()
	// The select may take a free slot although the caller has gone.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := a.lib.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return archive.Preview(f, info.Size(), max)
}
