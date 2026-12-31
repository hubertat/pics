package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/appinfo"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const testDay = "trip/day"

var idA, idB = id{testDay, "A"}, id{testDay, "B"}

// fake is an archive in memory with one day. The embedded Source stays nil.
type fake struct {
	app.Source
	mu       sync.Mutex
	captures []pics.Capture
	answers  []error       // of the next changes, one each; nil saves
	tagsErr  error         // of Tags
	log      []string      // calls in order
	hold     chan struct{} // if set, a change waits for it
	dayHold  chan struct{} // if set, Day waits for it with what it has read
	imgHold  chan struct{} // if set, Preview waits for it
	imgErr   error
	dayErr   error // of Day
	width    int   // of the previews
	height   int
	busy     int // previews under way
	most     int // and the most at once
	closed   int
	closing  chan struct{}     // if set, close waits for it
	ctxs     []context.Context // of Day, SetRating and Preview
}

func (f *fake) took(ctx context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctxs = append(f.ctxs, ctx)
}

func newFake() *fake {
	return &fake{width: 8, height: 8, captures: []pics.Capture{
		{Key: "A", Rating: "0", Files: []pics.File{{Name: "A.JPG", Size: 1}}},
		{Key: "B", Files: []pics.File{{Name: "B.JPG", Size: 1}}},
	}}
}

func (f *fake) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, call)
}

// calls returns the logged calls that start with prefix.
func (f *fake) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.log), func(s string) bool { return !strings.HasPrefix(s, prefix) })
}

func (f *fake) Day(ctx context.Context, _ string) (pics.Day, error) {
	f.took(ctx)
	f.mu.Lock()
	d, err := pics.Day{Path: testDay, Captures: slices.Clone(f.captures)}, f.dayErr
	f.mu.Unlock()
	f.note("day")
	if f.dayHold != nil {
		<-f.dayHold
	}
	return d, err
}

func (f *fake) Tags(context.Context) ([]pics.TagCount, error) {
	f.note("tags")
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil, f.tagsErr
}

func (f *fake) change(call, key string, apply func(*pics.Capture)) (pics.Capture, error) {
	f.note(call)
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var err error
	if len(f.answers) > 0 {
		err, f.answers = f.answers[0], f.answers[1:]
	}
	if err != nil && err != app.ErrIndex {
		return pics.Capture{}, err
	}
	c := &f.captures[slices.IndexFunc(f.captures, func(c pics.Capture) bool { return c.Key == key })]
	apply(c)
	return *c, err
}

func (f *fake) SetRating(ctx context.Context, _, key string, r pics.Rating) (pics.Capture, error) {
	f.took(ctx)
	return f.change("rate "+key+" "+string(r), key, func(c *pics.Capture) { c.Rating = r })
}

func (f *fake) EditTags(_ context.Context, _, key string, add, _ []string) (pics.Capture, error) {
	return f.change("tag "+key+" "+strings.Join(add, ","), key, func(c *pics.Capture) { c.Tags = append(c.Tags, add...) })
}

func (f *fake) Preview(ctx context.Context, path string, max int) ([]byte, error) {
	f.took(ctx)
	f.mu.Lock()
	f.busy++
	if f.busy > f.most {
		f.most = f.busy
	}
	width, height, err := f.width, f.height, f.imgErr
	f.mu.Unlock()
	f.note("img " + path + " " + map[int]string{tileSize: "small", photoSize: "large"}[max])
	if f.imgHold != nil {
		<-f.imgHold
	}
	f.mu.Lock()
	f.busy--
	f.mu.Unlock()
	var b bytes.Buffer
	if err == nil {
		err = jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, width, height)), nil)
	}
	return b.Bytes(), err
}

// fakeScreen rates capture A on the key 2.
type fakeScreen struct {
	draw func(*state, *gui.Window) gui.View
}

func (*fakeScreen) title() string { return "fake" }

func (*fakeScreen) help() string { return "arrows" }

func (f *fakeScreen) view(s *state, w *gui.Window) gui.View {
	if f.draw != nil {
		return f.draw(s, w)
	}
	return gui.Input(gui.InputCfg{ID: fieldPrefix + "tag"})
}

func (*fakeScreen) key(s *state, w *gui.Window, e *gui.Event) bool {
	if e.KeyCode != gui.Key2 {
		return false
	}
	s.rate(w, idA, "2")
	return true
}

func open(f *fake) opener {
	return func(context.Context, settings) (*library, error) {
		return &library{Source: f, close: func() error {
			if f.closing != nil {
				<-f.closing
			}
			f.closed++
			return nil
		}}, nil
	}
}

// start opens a window of the given size on f, with the day read.
func start(t *testing.T, f *fake, sc *fakeScreen, width, height int) (*gui.Window, *state) {
	t.Helper()
	s := &state{open: open(f), screens: []screen{sc}}
	cfg := windowCfg(s)
	cfg.AppInfo, cfg.Width, cfg.Height = appinfo.Info{ID: "test.pics"}, width, height
	w := gui.NewTestWindow(t, cfg)
	s.connect(w, settings{Dir: "/photos"}, func(error) { s.loadDay(w, testDay, func(pics.Day, error) {}) })
	until(t, w, func() bool { return s.session != nil && s.readOnly != nil && len(s.confirmed) > 0 })
	return w, s
}

// until draws frames until done, and fails the test after 5 s.
func until(t *testing.T, w *gui.Window, done func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		w.FrameFn()
		if done() {
			return
		}
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
	}
}

// idle draws frames long enough for anything that was wrongly started to show.
func idle(w *gui.Window) {
	for range 20 {
		w.FrameFn()
		time.Sleep(time.Millisecond)
	}
}

func press(w *gui.Window, key gui.KeyCode) {
	w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: key})
	w.FrameFn()
}
