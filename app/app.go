package app

import (
	"context"
	"os"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
)

// App runs the local operations on a library and its index.
type App struct {
	lib *archive.Library
	ix  Index
}

// New returns an App; the caller closes lib and ix, and calls EnsureIndex before any change.
func New(lib *archive.Library, ix Index) *App {
	return &App{lib: lib, ix: ix}
}

// Inventory lists what the archive holds, read from the archive itself.
func (a *App) Inventory(ctx context.Context) (Inventory, error) {
	files, days, problems, err := a.lib.Inventory(ctx)
	return Inventory{Files: files, Days: days, Problems: problems}, err
}

// EnsureDay creates the day if it is missing and indexes it.
func (a *App) EnsureDay(ctx context.Context, d pics.DaySpec) (created bool, err error) {
	err = a.lib.Update(ctx, func(tx *archive.Tx) error {
		if created, err = tx.EnsureDay(d); err != nil {
			return err
		}
		_, err = a.indexDay(ctx, d.Collection+"/"+d.Name)
		return err
	})
	return created, err
}

// OpenFile opens an archived file for reading.
func (a *App) OpenFile(path string) (*os.File, error) {
	return a.lib.OpenFile(path)
}

// Verify checks the files below a library path, or the whole library for "".
func (a *App) Verify(ctx context.Context, path string, report func(pics.Check) error) error {
	return a.lib.Verify(ctx, path, report)
}
