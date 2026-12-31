package app

import (
	"context"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
)

// Reindex rebuilds the index from the archive under the writer lock and returns what is
// wrong in the archive. On failure the old index stays.
func (a *App) Reindex(ctx context.Context) ([]pics.Problem, error) {
	var problems []pics.Problem
	err := a.lib.Update(ctx, func(*archive.Tx) error {
		return a.ix.Rebuild(ctx, func(put func(pics.Collection, pics.Day) error) error {
			var inDays []pics.Problem
			outside, err := a.lib.Walk(ctx, func(c pics.Collection, p string) error {
				d, err := a.lib.Day(p)
				if err != nil {
					return err
				}
				// All EXIF is read again: a rebuild takes nothing from the old index.
				a.addExif(&d, nil, true)
				for _, text := range d.Problems {
					inDays = append(inDays, pics.Problem{Path: p, Text: text})
				}
				return put(c, d)
			})
			problems = append(outside, inDays...)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return problems, nil
}

// EnsureIndex rebuilds an index that is new or has another schema version.
func (a *App) EnsureIndex(ctx context.Context) error {
	ok, err := a.ix.SchemaOK(ctx)
	if err != nil || ok {
		return err
	}
	_, err = a.Reindex(ctx)
	return err
}
