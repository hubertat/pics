package main

import (
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
)

// drawn are the images in the window, each after the box that holds it.
func drawn(w *gui.Window) (out [][2]gui.Shape) {
	var walk func(*gui.Layout)
	walk = func(l *gui.Layout) {
		for i := range l.Children {
			if c := l.Children[i].Shape; c != nil && strings.HasPrefix(c.Resource, "mem:") {
				out = append(out, [2]gui.Shape{*l.Shape, *c})
			}
			walk(&l.Children[i])
		}
	}
	walk(w.TestRender(nil))
	return out
}

func TestRateFiveHundred(t *testing.T) {
	for _, next := range []bool{false, true} {
		a := newAlbum(500)
		a.sizes = map[string]image.Point{} // the width of the pixels tells whose they are
		for n, c := range a.captures {
			a.sizes[c.Files[0].Name] = image.Point{101 + n, 100}
		}
		var rated []string
		w, s, g := loaded(t, a, newGrid(testDay))
		a.hold = make(chan struct{}) // the archive answers late
		if next {
			press(w, gui.KeyN)
		}
		press(w, gui.KeyEnter)
		// onScreen waits until the photo shows the pixels of the n-th capture.
		onScreen := func(n int) {
			t.Helper()
			until(t, w, func() bool {
				d := drawn(w)
				if len(d) != 1 {
					return false
				}
				img, ok := gui.LookupImage(d[0][1].Resource)
				return ok && img.W == 101+n && strings.Contains(d[0][1].Resource, a.captures[n].Files[0].Name+"@")
			})
		}
		opened := time.Now()
		onScreen(0)
		t.Log("first 1920 image after", time.Since(opened))

		for i := range 500 {
			key := fmt.Sprintf("DSC_%04d", i+1)
			if title := s.screens[len(s.screens)-1].title(); !strings.HasPrefix(title, key+" ") {
				t.Fatal(next, "shows", title, "not", key)
			}
			onScreen(i)
			press(w, gui.Key2)
			if last := s.edits[len(s.edits)-1]; last.key != key {
				t.Fatal(next, "rates", last.key, "while it shows", key)
			}
			rated = append(rated, "rate "+key+" 2")
			if c, m := s.capture(g.ids[i]); c.Rating != "2" || m != unsaved {
				t.Fatal(next, key, c.Rating, m)
			}
			if !next {
				if !strings.Contains(shown(w), "saving…") {
					t.Fatal(key, "the rating is not on the screen")
				}
				press(w, gui.KeyL)
			}
		}
		if text := shown(w); !strings.Contains(text, "500 of 500") || !strings.Contains(text, "500 unsaved") {
			t.Fatal(next, text)
		}
		close(a.hold)
		until(t, w, func() bool { return len(s.edits) == 0 })
		if !strings.Contains(shown(w), "all saved") {
			t.Fatal(next, "not all saved")
		}
		if got := a.calls("rate "); !slices.Equal(got, rated) {
			t.Fatal(next, "the archive was sent", len(got), "changes, not those of the photos shown")
		}
		for _, c := range a.captures {
			if c.Rating != "2" {
				t.Fatal(next, c.Key, "did not arrive")
			}
		}
	}
}

func TestPortraitIsNotStretched(t *testing.T) {
	a := newAlbum(2)
	a.sizes = map[string]image.Point{"DSC_0001.JPG": {300, 600}, "DSC_0002.JPG": {600, 400}}
	for _, size := range [][2]int{{900, 600}, {2560, 1440}} {
		g := newGrid(testDay)
		w, _ := open4(t, a, a, g, size[0], size[1])
		check := func(n int) {
			t.Helper()
			until(t, w, func() bool { return len(drawn(w)) == n })
			for _, d := range drawn(w) {
				box, s := d[0], d[1]
				got, portrait := s.Width/s.Height, s.Width < s.Height
				if want := map[bool]float32{true: 0.5, false: 1.5}[portrait]; got < want*0.99 || got > want*1.01 {
					t.Fatal(size, "drawn", s.Width, "×", s.Height)
				}
				if s.Width > box.Width+1 || s.Height > box.Height+1 {
					t.Fatal(size, "cut off:", s.Width, "×", s.Height, "in", box.Width, "×", box.Height)
				}
			}
		}
		check(2)
		press(w, gui.KeyEnter)
		check(1)
		if s := drawn(w)[0][1]; s.Height < float32(size[1]-around)-1 {
			t.Fatal(size, "the photo does not fill its frame", s.Height)
		}
	}
}

func TestPhotoLoadingAndNoPreview(t *testing.T) {
	a := newAlbum(1)
	a.imgHold, a.imgErr = make(chan struct{}), pics.ErrNotFound
	w, s, _ := loaded(t, a, newGrid(testDay))
	press(w, gui.KeyEnter)
	if strings.Contains(shown(w), "loading…") {
		t.Fatal("loading is said at once")
	}
	until(t, w, func() bool { return strings.Contains(shown(w), "loading…") })
	close(a.imgHold)
	until(t, w, func() bool { return strings.Contains(shown(w), "no preview: ") && strings.Contains(shown(w), "JPG\n") })
	press(w, gui.Key1)
	until(t, w, func() bool { return len(a.calls("rate DSC_0001 1")) == 1 && len(s.edits) == 0 })
}

func TestPhotoRoom(t *testing.T) {
	a := newAlbum(5)
	a.sizes = map[string]image.Point{}
	for _, c := range a.captures {
		a.sizes[c.Files[0].Name] = image.Point{600, 400}
	}
	w, s, g := loaded(t, a, newFind())
	if !strings.Contains(shown(w), testDay+"\n") {
		t.Fatal("find does not say the day")
	}
	press(w, gui.KeyEnter)
	photo := func() gui.Shape {
		t.Helper()
		until(t, w, func() bool { return len(drawn(w)) == 1 })
		return drawn(w)[0][1]
	}
	panel := func() bool { return len(w.ResolveID("panel")) == 1 }
	if title := s.screens[len(s.screens)-1].title(); title != "DSC_0001 · 1 of 5" || photo().Width < 600 || !panel() {
		t.Fatal(title, photo().Width)
	}
	press(w, gui.KeyP)
	if got := photo(); got.Height < 500 || panel() {
		t.Fatal("p does not give the photo the room of the panel", got.Height)
	}
	press(w, gui.Key2)
	if sign, _ := badgeOf(w, "badge"); sign != "2" {
		t.Fatal("the rating is nowhere to be seen", sign)
	}
	typeKeys(w, gui.KeyEscape, gui.KeyEnter)
	if !g.bare || panel() {
		t.Fatal("the grid forgets that the panel is hidden")
	}
	press(w, gui.KeyT)
	until(t, w, func() bool { return strings.HasSuffix(w.FocusID(), fieldPrefix+"tag") })
}

func TestNeighboursFollowTheMove(t *testing.T) {
	a := newAlbum(9)
	w, s, _ := loaded(t, a, newGrid(testDay))
	a.imgHold = make(chan struct{})
	defer close(a.imgHold)
	typeKeys(w, gui.KeyEnd, gui.KeyEnter)
	for _, k := range []struct {
		key  gui.KeyCode
		next int // the first neighbour that is wanted
	}{{gui.KeyH, 7}, {gui.KeyH, 6}, {gui.KeyL, 9}, {gui.KeyHome, 0}, {gui.KeyL, 3}, {gui.KeyH, 0}, {gui.KeyH, 2}} {
		press(w, k.key)
		w.InvalidateLayout()
		w.FrameFn()
		if k.next == 0 {
			continue
		}
		if got := s.images.wanted[2].path; got != fmt.Sprintf("%s/DSC_%04d.JPG", testDay, k.next) {
			t.Fatal("key", k.key, "wants", got)
		}
	}
}
