package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
)

// Card is a scanned source directory.
type Card struct {
	dir     string
	days    []PlanDay // Others holds every file of the directory; Compare groups them
	outside []PlanFile
	unread  []string
}

// ScanCard lists the files below dir and reads their EXIF. It never writes there.
func ScanCard(ctx context.Context, dir string) (*Card, error) {
	abs, err := filepath.Abs(dir)
	c := &Card{dir: abs}
	if err == nil {
		err = c.scan(ctx, ".")
	}
	if err != nil {
		return nil, fmt.Errorf("scan card: %w", err)
	}
	slices.SortFunc(c.days, func(a, b PlanDay) int { return cmp.Compare(a.Source, b.Source) })
	slices.SortFunc(c.outside, func(a, b PlanFile) int { return cmp.Compare(a.Source, b.Source) })
	sources := map[string]string{}
	for _, d := range c.days {
		if first, ok := sources[d.Name]; ok {
			return nil, fmt.Errorf("%w: day directories %q and %q have the same name", pics.ErrConflict, first, d.Source)
		}
		sources[d.Name] = d.Source
	}
	return c, nil
}

func (c *Card) scan(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(filepath.Join(c.dir, dir))
	if err != nil {
		if dir == "." {
			return err
		}
		c.unread = append(c.unread, dir)
	}
	var files []PlanFile
	isDay := false
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pics.Ignored(e.Name()) {
			continue
		}
		source := path.Join(dir, e.Name())
		if e.IsDir() {
			if err := c.scan(ctx, source); err != nil {
				return err
			}
			continue
		}
		isDay = isDay || e.Type().IsRegular() && pics.CheckName(e.Name()) == nil && pics.KindOf(e.Name()) != pics.Other
		f := PlanFile{Source: source, Name: e.Name()}
		if err := c.look(&f, e); err != nil {
			f.unusable(err.Error())
		}
		files = append(files, f)
	}
	if !isDay {
		c.outside = append(c.outside, files...)
		return nil
	}

	name, source := path.Base(dir), dir
	if dir == "." {
		name = filepath.Base(c.dir)
		source = name
	}
	if err := pics.CheckName(name); err != nil {
		for i := range files {
			files[i].unusable(err.Error())
		}
		c.outside = append(c.outside, files...)
		return nil
	}
	d := PlanDay{Source: strings.ToValidUTF8(source, "\uFFFD"), Name: name, Others: files}
	photos := make([]pics.File, len(files))
	for i, f := range files {
		photos[i] = pics.File{Name: f.Name, Exif: f.Exif}
		if d.Device == "" {
			d.Device = strings.TrimSpace(f.Exif.Make + " " + f.Exif.Model)
		}
	}
	d.Date = pics.DayDate(photos)
	c.days = append(c.days, d)
	return nil
}

// look fills in a listed file; an error means that it cannot be imported.
func (c *Card) look(f *PlanFile, e fs.DirEntry) error {
	info, err := e.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("symlink or irregular file")
	}
	f.Size, f.modTime = info.Size(), info.ModTime()
	if err := pics.CheckName(f.Name); err != nil {
		return err
	}
	file, err := c.open(*f)
	if err != nil {
		return err
	}
	defer file.Close()
	if pics.KindOf(f.Name) != pics.Other {
		f.Exif, _ = archive.ReadExif(file) // broken EXIF only means missing fields
	}
	return nil
}

var errSourceChanged = errors.New("source changed")

// open opens a scanned file, and refuses it if it is no longer what was scanned.
func (c *Card) open(f PlanFile) (*os.File, error) {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// os.Root follows symlinks that stay inside it, so every component is checked.
	for p := f.Source; p != "."; p = path.Dir(p) {
		info, err := root.Lstat(p)
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, errSourceChanged
		}
	}
	file, err := root.OpenFile(f.Source, os.O_RDONLY|syscall.O_NONBLOCK, 0) // a FIFO must not block
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() != f.Size || !info.ModTime().Equal(f.modTime)) {
		err = errSourceChanged
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// cardReader hashes and counts what is read from a card file of a known size.
type cardReader struct {
	ctx     context.Context
	r       io.Reader
	h       hash.Hash
	n, size int64
	tick    func(n int64)
}

func (r *cardReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	r.h.Write(p[:n])
	r.n += int64(n)
	r.tick(r.n)
	if r.n > r.size || err == io.EOF && r.n < r.size {
		err = errSourceChanged
	}
	return n, err
}

func (r *cardReader) digest() pics.Digest { return pics.Digest(hex.EncodeToString(r.h.Sum(nil))) }

func (c *Card) hash(ctx context.Context, f PlanFile, tick func(int64)) (pics.Digest, error) {
	file, err := c.open(f)
	if err != nil {
		return "", err
	}
	defer file.Close()
	r := &cardReader{ctx: ctx, r: file, h: sha256.New(), size: f.Size, tick: tick}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return "", err
	}
	return r.digest(), nil
}
