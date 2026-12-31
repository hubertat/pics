package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/backend/soft"
	"github.com/hubertat/pics"
)

// painted is an album whose previews are sky over land in the size of a camera, some upright.
type painted struct{ *album }

func (p painted) Preview(_ context.Context, path string, max int) ([]byte, error) {
	if p.imgHold != nil {
		<-p.imgHold
	}
	if strings.HasSuffix(path, ".CR3") {
		return nil, pics.ErrNotFound
	}
	width, height := max, max*2/3
	if strings.Contains(path, "2.") {
		width, height = height, width
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{150, 190, 230, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, height*3/5, width, height), image.NewUniform(color.RGBA{80, 120, 60, 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	err := jpeg.Encode(&b, img, nil)
	return b.Bytes(), err
}

// shoot writes the window in both themes, as name-dark.png and name-light.png in dir. themed
// redoes what keeps the colours of the theme it was made in.
func shoot(t *testing.T, w *gui.Window, dir, name string, scale float32, themed ...func()) {
	t.Helper()
	for mode, theme := range map[string]gui.Theme{"dark": darkTheme, "light": lightTheme} {
		w.SetTheme(theme)
		for _, redo := range themed {
			redo()
		}
		w.FrameFn()
		suffix := "-" + mode
		if width, _ := w.WindowSize(); width > 2000 {
			suffix += "-wide"
		}
		if err := soft.RenderToPNG(w, scale, filepath.Join(dir, name+suffix+".png")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScreenshots(t *testing.T) {
	dir := os.Getenv("PICS_SHOTS")
	if dir == "" {
		t.Skip("PICS_SHOTS names no directory")
	}
	sample := func() *album {
		a := newAlbum(60)
		a.captures[1].Rating, a.captures[2].Rating, a.captures[3].Rating = "1", "2", "0"
		a.captures[4].Key = "DSC_0005 with a very long name after renaming"
		a.captures[4].Files[0].Name = a.captures[4].Key + ".JPG"
		a.captures[5] = pics.Capture{Key: "DSC_0006", Problem: `"DSC_0006.ARW" is listed twice`,
			Files: []pics.File{{Name: "DSC_0006.ARW", Size: 34_100_000}}}
		a.captures[6].Files = []pics.File{{Name: "DSC_0007.CR3", Size: 34_100_000}}
		a.captures[0].Tags = []string{"forest", "family"}
		a.captures[0].Files = []pics.File{
			{Name: "DSC_0001.JPG", Size: 11_400_000, Digest: "ab12cd34ef567890",
				Exif: pics.Exif{Taken: time.Date(2025, 1, 21, 10, 4, 5, 0, time.UTC), Make: "NIKON CORPORATION", Model: "NIKON Z 6_2"}},
			{Name: "DSC_0001.ARW", Size: 34_100_000, Digest: "99aa8877665544"}}
		a.others = []pics.File{{Name: "C0001.MP4", Size: 1_200_000_000}}
		a.problems = []string{`rating for "DSC_0999": no such capture`}
		a.tags = []pics.TagCount{{Tag: "forest"}, {Tag: "kampinos"}, {Tag: "lake"}, {Tag: "winter"}}
		return a
	}
	filtered := func(t *testing.T, w *gui.Window) { click(t, w, "filter-unrated") }
	for _, shot := range []struct {
		name  string
		album func() *album
		open  screen
		do    func(*testing.T, *gui.Window)
		hold  bool // previews never come
	}{
		{name: "grid", album: sample, open: newGrid(testDay)},
		{name: "find", album: sample, open: newFind(), do: filtered},
		{name: "badges", album: func() *album { a := sample(); a.answers = []error{pics.ErrConflict}; return a }, open: newGrid(testDay),
			do: func(_ *testing.T, w *gui.Window) {
				press(w, gui.Key1) // refused
				settle(w)
				gui.State[state](w).Source.(painted).hold = make(chan struct{}) // the rest waits
				typeKeys(w, gui.KeyL, gui.KeyL, gui.KeyL, gui.Key2, gui.KeyL)
				gui.State[state](w).message = ""
			}},
		{name: "bare", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			press(w, gui.KeyL)
			typeKeys(w, gui.KeyEnter, gui.KeyP)
		}},
		{name: "photo", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) { press(w, gui.KeyEnter) }},
		{name: "portrait", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			press(w, gui.KeyL)
			press(w, gui.KeyEnter)
			press(w, gui.Key2)
		}},
		{name: "problem", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			for range 5 {
				press(w, gui.KeyL)
			}
			press(w, gui.KeyEnter)
		}},
		{name: "scrolled", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			for range 3 {
				press(w, gui.KeyDown)
				settle(w)
			}
		}},
		{name: "end", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			press(w, gui.KeyEnd)
			settle(w)
			w.TestScroll(w.ResolveID("grid " + testDay)[0], 0, -100)
		}},
		{name: "collections-filter", album: sample, open: newFind(), do: func(t *testing.T, w *gui.Window) { click(t, w, fieldPrefix+"collection") }},
		{name: "find-more", album: func() *album { return newAlbum(250) }, open: newFind()},
		{name: "long", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			for range 4 {
				press(w, gui.KeyL)
			}
			press(w, gui.KeyEnter)
			gui.State[state](w).say("Not saved: DSC_0005 with a very long name after renaming: the archive has a conflict here, " +
				"and the reason goes on for a long while")
			w.InvalidateLayout()
		}},
		{name: "tags", album: sample, open: newGrid(testDay), do: func(_ *testing.T, w *gui.Window) {
			press(w, gui.KeyT)
			settle(w)
			press(w, gui.KeyDown)
		}},
		{name: "empty", album: func() *album { a := newAlbum(0); return a }, open: newGrid(testDay)},
		{name: "loading", album: sample, open: newGrid(testDay), hold: true},
		{name: "photo-loading", album: sample, open: newGrid(testDay), hold: true,
			do: func(_ *testing.T, w *gui.Window) { press(w, gui.KeyEnter) }},
		{name: "error", album: func() *album { a := newAlbum(0); a.dayErr = pics.ErrNotFound; return a }, open: newGrid(testDay)},
	} {
		for _, size := range [][2]int{{900, 600}, {2560, 1440}} {
			if size[0] > 900 && shot.name != "grid" && shot.name != "photo" {
				continue
			}
			a := shot.album()
			if shot.hold {
				a.imgHold = make(chan struct{})
			}
			w, s := open4(t, a, painted{a}, shot.open, size[0], size[1])
			s.screens[0] = titled{s.screens[0], "pics / Kampinos"}
			settle(w)
			if shot.do != nil {
				shot.do(t, w)
			}
			settle(w)
			time.Sleep(slow)
			settle(w)
			shoot(t, w, dir, shot.name, 1)
			soft.Release(w)
			if shot.hold {
				close(a.imgHold)
			}
			*shot.open.(*grid) = *fresh(shot.open.(*grid))
		}
	}
}

// titled stands for the screens below a day in the breadcrumbs.
type titled struct {
	screen
	name string
}

func (s titled) title() string { return s.name }

// fresh is g as it was made.
func fresh(g *grid) *grid {
	if g.find {
		return newFind().(*grid)
	}
	return newGrid(g.day).(*grid)
}

// settle draws until no more images come in.
func settle(w *gui.Window) {
	for range 100 {
		w.FrameFn()
		time.Sleep(2 * time.Millisecond)
	}
}
