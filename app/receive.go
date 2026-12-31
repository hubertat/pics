package app

import (
	"context"
	"errors"
	"io"
	"path"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
)

// Put stores one uploaded file, or records or confirms an archived file with the same
// content. body is read only for a file that is not in the archive.
func (a *App) Put(ctx context.Context, u Upload, body io.Reader) (PutResult, error) {
	var result string
	var publish func(*archive.Tx) (changed bool, err error)

	found, err := a.lib.Existing(ctx, u.Path, u.Size, u.Digest)
	switch {
	case errors.Is(err, pics.ErrNotFound):
		temp, err := a.lib.Receive(ctx, u.Path, u.Size, u.Digest, u.Seen, body)
		if err != nil {
			return PutResult{}, err
		}
		defer temp.Discard()
		publish = func(tx *archive.Tx) (bool, error) {
			result = "stored"
			return true, tx.Commit(temp, u.Origin, u.Seen)
		}
	case err != nil:
		return PutResult{}, err
	default:
		defer found.Close()
		if found.Recorded() {
			return PutResult{Result: "present"}, nil
		}
		publish = func(tx *archive.Tx) (bool, error) {
			recorded, err := tx.Record(found, u.Origin)
			result = "present"
			if recorded {
				result = "recorded"
			}
			return recorded, err
		}
	}

	err = a.lib.Update(ctx, func(tx *archive.Tx) error {
		changed, err := publish(tx)
		if err != nil || !changed {
			return err
		}
		_, err = a.indexDay(ctx, path.Dir(u.Path))
		return err
	})
	switch {
	case errors.Is(err, ErrIndex):
		return PutResult{Result: result, Warning: err.Error()}, nil
	case err != nil:
		return PutResult{}, err
	}
	return PutResult{Result: result}, nil
}
