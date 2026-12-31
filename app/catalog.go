package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
)

// Collection reads a collection from the archive.
func (a *App) Collection(path string) (pics.Collection, error) {
	return a.lib.Collection(path)
}

// Collections lists the indexed collections.
func (a *App) Collections(ctx context.Context) ([]pics.CollectionInfo, error) {
	return a.ix.Collections(ctx)
}

// Days lists the indexed days of a collection, or all of them for "".
func (a *App) Days(ctx context.Context, collection string) ([]pics.DayInfo, error) {
	return a.ix.Days(ctx, collection)
}

// Captures finds captures in the index.
func (a *App) Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error) {
	return a.ix.Captures(ctx, q)
}

// Tags lists the indexed tags.
func (a *App) Tags(ctx context.Context) ([]pics.TagCount, error) {
	return a.ix.Tags(ctx)
}

// Day reads a day from the archive, with the EXIF that the index has.
func (a *App) Day(ctx context.Context, path string) (pics.Day, error) {
	d, err := a.lib.Day(path)
	if err != nil {
		return d, err
	}
	// The page of a day does not depend on the index: without it, only EXIF is missing.
	known, _ := a.ix.Exif(ctx, path)
	a.addExif(&d, known, false)
	return d, nil
}

// SetRating sets or, with Unrated, clears the rating of a capture. With ErrIndex, a zero
// Key in the result means that the change is saved but could not be read back.
func (a *App) SetRating(ctx context.Context, day, key string, r pics.Rating) (pics.Capture, error) {
	return a.edit(ctx, day, key, func(tx *archive.Tx) error { return tx.SetRating(day, key, r) })
}

// EditTags adds and removes tags of a capture. With ErrIndex, a zero Key in the result
// means that the change is saved but could not be read back.
func (a *App) EditTags(ctx context.Context, day, key string, add, remove []string) (pics.Capture, error) {
	return a.edit(ctx, day, key, func(tx *archive.Tx) error { return tx.EditTags(day, key, add, remove) })
}

// edit applies change and returns the capture as saved, also with ErrIndex.
func (a *App) edit(ctx context.Context, day, key string, change func(*archive.Tx) error) (saved pics.Capture, err error) {
	err = a.lib.Update(ctx, func(tx *archive.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		d, err := a.indexDay(ctx, day)
		if i := slices.IndexFunc(d.Captures, func(c pics.Capture) bool { return c.Key == key }); i >= 0 {
			saved = d.Captures[i]
		}
		return err
	})
	return saved, err
}

// indexDay reads a changed day and puts it into the index. The caller holds the writer
// lock, so that an older view cannot replace a newer one.
func (a *App) indexDay(ctx context.Context, day string) (pics.Day, error) {
	// The change is saved: a caller that goes away must not leave the index behind.
	ctx = context.WithoutCancel(ctx)
	d, err := a.lib.Day(day)
	if err != nil {
		return d, fmt.Errorf("%w: %w", ErrIndex, err)
	}
	known, err := a.ix.Exif(ctx, day)
	if err != nil {
		// Not all files: reading them all would hold the lock too long on every change.
		return d, fmt.Errorf("%w: %w", ErrIndex, err)
	}
	a.addExif(&d, known, true)

	// The collection is the nearest one above; organizational directories may lie between.
	for dir := path.Dir(day); dir != "."; dir = path.Dir(dir) {
		c, err := a.lib.Collection(dir)
		if errors.Is(err, pics.ErrNotFound) {
			continue
		}
		// A malformed collection .pics is indexed without title, as Reindex does.
		if err == nil || errors.Is(err, pics.ErrMalformed) {
			err = a.ix.PutDay(ctx, c, d)
		}
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrIndex, err)
		}
		return d, err
	}
	return d, nil // outside a collection: not listed, so not indexed
}

// addExif fills the EXIF of the photos from known, the indexed files by name. With read,
// a file that is not there with the same size is read from the archive.
func (a *App) addExif(d *pics.Day, known map[string]pics.File, read bool) {
	for _, c := range d.Captures {
		for i := range c.Files {
			f := &c.Files[i]
			if k, ok := known[f.Name]; ok && k.Size == f.Size {
				f.Exif = k.Exif
			} else if read {
				f.Exif = a.readExif(path.Join(d.Path, f.Name))
			}
		}
	}
}

// readExif returns the zero Exif for a file that has none or cannot be read.
func (a *App) readExif(p string) pics.Exif {
	f, err := a.lib.OpenFile(p)
	if err != nil {
		return pics.Exif{}
	}
	defer f.Close()
	e, err := archive.ReadExif(f)
	if err != nil {
		return pics.Exif{}
	}
	return e
}
