package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"slices"
	"strconv"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const (
	tileSize  = 480
	photoSize = 1920
	loaders   = 4
)

// tile returns the Src of the grid image of f, "" while it loads; call it in each view build.
// outside marks a tile just out of view, loaded after all others.
func (s *state) tile(w *gui.Window, day string, f pics.File, outside bool) (string, error) {
	return s.want(w, day, f, tileSize, outside)
}

// photo returns the largest image of file i of n that is there, and wants its neighbours
// in the direction dir (1 or -1) of the last move. Call it before the tiles of a view.
func (s *state) photo(w *gui.Window, i, n, dir int, file func(int) (day string, f pics.File)) (string, error) {
	day, f := file(i)
	small, smallErr := s.want(w, day, f, tileSize, false)
	large, largeErr := s.want(w, day, f, photoSize, false)
	for _, step := range []int{1, 2, -1, 3} {
		if j := i + step*dir; j >= 0 && j < n {
			day, f := file(j)
			s.want(w, day, f, photoSize, false)
		}
	}
	if src := cmp.Or(large, small); src != "" {
		return src, nil
	}
	return "", cmp.Or(largeErr, smallErr)
}

// key changes with content, reload and library: go-gui keeps the pixels of a known key.
func (s *session) key(day string, f pics.File, max int) string {
	version := cmp.Or(string(f.Digest), strconv.FormatInt(f.Size, 10))
	return fmt.Sprintf("%d:%d:%s/%s@%s:%d", s.n, s.gen, day, f.Name, version, max)
}

func (s *state) want(w *gui.Window, day string, f pics.File, max int, outside bool) (string, error) {
	ses := s.session
	im := &ses.images
	p := picture{key: ses.key(day, f, max), path: day + "/" + f.Name, max: max}
	if gui.HasImage(p.key) {
		return "mem:" + p.key, nil
	}
	if err := im.failed[p.key]; err != nil {
		return "", err
	}
	if outside {
		im.later = append(im.later, p)
	} else {
		im.wanted = append(im.wanted, p)
	}
	// Loading starts when the whole view is built, so that the order holds. Queue only what
	// can start: the Test functions of go-gui build the view again after every command.
	if !im.queued && !im.running[p.key] && len(im.running) < loaders && !errors.Is(ses.paused, app.ErrOffline) {
		im.queued = true
		w.QueueCommand(s.load)
	}
	return "", nil
}

func (s *state) load(w *gui.Window) {
	ses := s.session
	im := &ses.images
	im.queued = false
	if errors.Is(ses.paused, app.ErrOffline) {
		return
	}
	for _, p := range slices.Concat(im.wanted, im.later) {
		if len(im.running) == loaders {
			return
		}
		if im.running[p.key] || im.failed[p.key] != nil || gui.HasImage(p.key) {
			continue
		}
		im.running[p.key] = true
		gen := ses.gen
		go func() {
			data, err := ses.Preview(ses.ctx, p.path, p.max)
			var img *image.RGBA
			if err == nil {
				img, err = decode(data)
			}
			s.later(w, ses, func() {
				delete(im.running, p.key)
				switch {
				case gen != ses.gen: // asked before the last reload
				case errors.Is(err, app.ErrOffline):
					ses.pause(err)
				case err != nil:
					im.failed[p.key] = err
				default:
					gui.UseImage(p.key, img.Rect.Dx(), img.Rect.Dy(), img.Pix)
				}
			})
		}()
	}
}

// decode turns a preview into the pixels go-gui takes; opaque RGBA is the same as NRGBA.
func decode(data []byte) (*image.RGBA, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if max(cfg.Width, cfg.Height) > 4096 {
		return nil, fmt.Errorf("%w preview of %d×%d pixels", pics.ErrInvalid, cfg.Width, cfg.Height)
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rectangle{Max: src.Bounds().Size()})
	draw.Draw(img, img.Rect, src, src.Bounds().Min, draw.Src)
	return img, nil
}
