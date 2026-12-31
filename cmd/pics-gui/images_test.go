package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// photos is a fake screen on the photo at, of 30, with the direction dir.
type photos struct {
	fakeScreen
	at, dir, tiles int
	src            string
}

func file(i int) (string, pics.File) {
	return testDay, pics.File{Name: fmt.Sprintf("p%02d", i), Size: 1}
}

func newPhotos() *photos {
	p := &photos{at: -1, dir: 1}
	p.draw = func(s *state, w *gui.Window) gui.View {
		if s.session == nil {
			return label("")
		}
		if p.at >= 0 {
			p.src, _ = s.photo(w, p.at, 30, p.dir, file)
		}
		for i := range p.tiles {
			day, f := file(i)
			s.tile(w, day, f, false)
		}
		return label("")
	}
	return p
}

func (p *photos) show(t *testing.T, w *gui.Window, at, dir int) {
	p.at, p.dir = at, dir
	w.InvalidateLayout()
	w.FrameFn()
}

// names turns the paths of pictures or logged calls into "05 large".
func names(list []picture) (out []string) {
	for _, p := range list {
		out = append(out, strings.TrimPrefix(p.path, testDay+"/p")+map[int]string{tileSize: " small", photoSize: " large"}[p.max])
	}
	return out
}

func TestNeighboursFirst(t *testing.T) {
	f := newFake()
	f.imgHold = make(chan struct{})
	p := newPhotos()
	p.at = 5
	p.draw = func(s *state, w *gui.Window) gui.View {
		if s.session == nil {
			return label("")
		}
		day, outside := file(20)
		s.tile(w, day, outside, true)
		if p.at >= 0 {
			s.photo(w, p.at, 30, p.dir, file)
		}
		day, visible := file(10)
		s.tile(w, day, visible, false)
		return label("")
	}
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	defer close(f.imgHold)
	until(t, w, func() bool { return len(f.calls("img")) == 4 })
	got := f.calls("img")
	slices.Sort(got)
	img := "img " + testDay + "/p"
	if want := []string{img + "05 large", img + "05 small", img + "06 large", img + "07 large"}; !slices.Equal(got, want) {
		t.Errorf("loaded first: %q", got)
	}
	for _, c := range []struct {
		at, dir int
		want    []string
	}{
		{5, 1, []string{"05 small", "05 large", "06 large", "07 large", "04 large", "08 large", "10 small", "20 small"}},
		{5, -1, []string{"05 small", "05 large", "04 large", "03 large", "06 large", "02 large", "10 small", "20 small"}},
		{0, 1, []string{"00 small", "00 large", "01 large", "02 large", "03 large", "10 small", "20 small"}},
	} {
		p.show(t, w, c.at, c.dir)
		if got := names(slices.Concat(s.images.wanted, s.images.later)); !slices.Equal(got, c.want) {
			t.Errorf("at %d going %d: %q, want %q", c.at, c.dir, got, c.want)
		}
	}
}

func TestSkippedPhotosAreNotLoaded(t *testing.T) {
	f := newFake()
	f.imgHold = make(chan struct{})
	p := newPhotos()
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	p.show(t, w, 5, 1) // wanted, but the key comes before the loader
	p.at = 0
	press(w, gui.KeyL)
	for _, at := range []int{0, 10, 20} { // 10 is passed while the four loaders are busy
		p.show(t, w, at, 1)
		idle(w)
	}
	close(f.imgHold)
	until(t, w, func() bool { return len(s.images.running) == 0 && len(s.images.wanted) == 0 })
	if got := f.calls("img " + testDay + "/p1"); len(got) != 1 || !strings.Contains(got[0], "p19") {
		t.Errorf("loaded for the passed photo: %q", got)
	}
	if got := f.calls("img " + testDay + "/p05"); len(got) != 0 {
		t.Errorf("loaded after the key left it: %q", got)
	}
}

func TestPhotoShowsTheLargestThatIsThere(t *testing.T) {
	f := newFake()
	f.imgHold = make(chan struct{})
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	w.FrameFn()
	f.imgHold <- struct{}{} // the tile
	until(t, w, func() bool { return len(s.images.running) == 0 })
	p.show(t, w, 0, 1)
	if !strings.HasSuffix(p.src, ":480") {
		t.Errorf("before the large image: %q", p.src)
	}
	close(f.imgHold)
	until(t, w, func() bool { return strings.HasSuffix(p.src, ":1920") })
}

func TestFourAtMost(t *testing.T) {
	f := newFake()
	f.imgHold = make(chan struct{})
	p := newPhotos()
	p.tiles = 20
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	idle(w)
	if got := f.calls("img"); len(got) != 4 {
		t.Fatalf("%d requests at once", len(got))
	}
	close(f.imgHold)
	until(t, w, func() bool { return len(f.calls("img")) == 20 && len(s.images.running) == 0 })
	if f.most != 4 {
		t.Errorf("%d requests at once", f.most)
	}
}

func TestEvictedImageIsLoadedAgain(t *testing.T) {
	f := newFake()
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	day, first := file(0)
	key := s.key(day, first, tileSize)
	until(t, w, func() bool { return gui.HasImage(key) })
	gui.DropImage(key)
	w.InvalidateLayout()
	until(t, w, func() bool { return gui.HasImage(key) })
	if got := f.calls("img"); len(got) != 2 {
		t.Error(got)
	}
}

// width of the image that the only tile shows.
func width(s *state, w *gui.Window) int {
	day, f := file(0)
	src, _ := s.tile(w, day, f, false)
	m, _ := gui.LookupImage(src)
	return m.W
}

func TestOtherLibrarySamePath(t *testing.T) {
	f, other := newFake(), newFake()
	other.width = 16
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	until(t, w, func() bool { return width(s, w) == 8 })
	s.open = open(other)
	s.connect(w, settings{}, func(error) {})
	until(t, w, func() bool { return s.Source == other && width(s, w) == 16 })
}

func TestReloadShowsNewPixels(t *testing.T) {
	f := newFake()
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	until(t, w, func() bool { return width(s, w) == 8 })
	f.mu.Lock()
	f.width = 16
	f.mu.Unlock()
	press(w, gui.KeyR)
	until(t, w, func() bool { return width(s, w) == 16 })
}

func TestFailedImageIsKeptUntilReload(t *testing.T) {
	f := newFake()
	f.imgErr = pics.ErrNotFound
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	day, first := file(0)
	until(t, w, func() bool { _, err := s.tile(w, day, first, false); return err == pics.ErrNotFound })
	w.InvalidateLayout()
	idle(w)
	if got := f.calls("img"); len(got) != 1 {
		t.Fatal(got)
	}
	press(w, gui.KeyR)
	until(t, w, func() bool { return len(f.calls("img")) == 2 })
}

func TestOfflineStopsImages(t *testing.T) {
	f := newFake()
	f.imgErr = app.ErrOffline
	p := newPhotos()
	p.tiles = 20
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	until(t, w, func() bool { return s.paused != nil && len(s.images.running) == 0 })
	idle(w)
	if got := len(f.calls("img")); got != 4 || len(s.images.failed) != 0 {
		t.Fatalf("%d requests, %d failures", got, len(s.images.failed))
	}
	f.mu.Lock()
	f.imgErr = nil
	f.mu.Unlock()
	press(w, gui.KeyR)
	until(t, w, func() bool { return len(f.calls("img")) == 24 })
}

func TestStaleFailureDoesNotPause(t *testing.T) {
	f := newFake()
	f.imgHold, f.imgErr = make(chan struct{}), app.ErrOffline
	p := newPhotos()
	p.tiles = 1
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	until(t, w, func() bool { return len(f.calls("img")) == 1 })
	f.mu.Lock()
	f.imgErr = nil
	f.mu.Unlock()
	press(w, gui.KeyR) // the request under way is of no use now
	close(f.imgHold)
	until(t, w, func() bool { return len(f.calls("img")) == 2 && len(s.images.running) == 0 })
	if s.paused != nil {
		t.Error("paused by it:", s.paused)
	}
}

func TestLoadingSettles(t *testing.T) {
	const cols = 11 // tiles of 200 in a window of 2560
	f := newFake()
	f.width, f.height = tileSize, tileSize // the largest a tile can be
	grid := &fakeScreen{draw: func(s *state, w *gui.Window) gui.View {
		return gui.VirtualList(gui.VirtualListCfg{ID: "grid", Sizing: gui.FillFill, ItemCount: 100,
			ItemHeight: func(int, float32) float32 { return 180 },
			ItemView: func(n int, _ float32) gui.View {
				var cells []gui.View
				for i := n * cols; s.session != nil && i < (n+1)*cols; i++ {
					day, photo := file(i)
					src, _ := s.tile(w, day, photo, false)
					if src != "" {
						cells = append(cells, gui.Image(gui.ImageCfg{Src: src, Width: 170, Height: 170}))
					}
				}
				return row(cells...)
			}})
	}}
	w, s := start(t, f, grid, 2560, 1440)
	until(t, w, func() bool { return len(f.calls("img")) > 0 && len(s.images.running) == 0 && len(s.images.wanted) == 0 })
	loaded := len(f.calls("img"))
	idle(w)
	if got := len(f.calls("img")); got != loaded || loaded < 8*cols || loaded > 20*cols {
		t.Errorf("%d requests, then %d", loaded, got)
	}
	if w.FrameFn() {
		t.Error("still building frames")
	}
}
