// Package app holds the workflows of pics.
package app

import (
	"context"
	"errors"
	"io"

	"github.com/hubertat/pics"
)

// Index is the replaceable search index of the archive.
type Index interface {
	SchemaOK(ctx context.Context) (bool, error)
	Rebuild(ctx context.Context, fill func(put func(pics.Collection, pics.Day) error) error) error
	PutDay(ctx context.Context, c pics.Collection, d pics.Day) error
	Exif(ctx context.Context, day string) (map[string]pics.File, error)
	Collections(ctx context.Context) ([]pics.CollectionInfo, error)
	Days(ctx context.Context, collection string) ([]pics.DayInfo, error)
	Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error)
	Tags(ctx context.Context) ([]pics.TagCount, error)
}

// Target is where an import goes.
type Target interface {
	Inventory(ctx context.Context) (Inventory, error)
	EnsureDay(ctx context.Context, d pics.DaySpec) (created bool, err error)
	Put(ctx context.Context, u Upload, body io.Reader) (PutResult, error)
}

// Inventory is what the target archive holds.
type Inventory struct {
	Files    []pics.Entry    `json:"files"`
	Days     []pics.DayState `json:"days"`
	Problems []pics.Problem  `json:"problems"`
}

// Upload describes one file to send.
type Upload struct {
	Path   string
	Size   int64
	Digest pics.Digest
	Origin pics.Origin
	Seen   []string
}

// PutResult is the answer to an upload: stored, present or recorded.
type PutResult struct {
	Result  string `json:"result"`
	Warning string `json:"warning,omitempty"`
}

// ErrIndex means that the change is saved but not indexed.
var ErrIndex = errors.New("saved, index not updated")
