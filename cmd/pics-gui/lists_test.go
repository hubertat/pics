package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/appinfo"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// browse is a fake with collections and days to list.
type browse struct {
	*fake
	collections []pics.CollectionInfo
	days        []pics.DayInfo
	err         error         // of Collections and Days
	openErr     error         // of opening a library
	hold        chan struct{} // if set, reads and opening wait for it
}

func newBrowse() *browse { return &browse{fake: newFake()} }

func (b *browse) wait() {
	if b.hold != nil {
		<-b.hold
	}
}

func (b *browse) Collections(context.Context) ([]pics.CollectionInfo, error) {
	b.wait()
	return b.collections, b.err
}

func (b *browse) Days(context.Context, string) ([]pics.DayInfo, error) {
	b.wait()
	return b.days, b.err
}

func (b *browse) Captures(context.Context, pics.Query) ([]pics.Hit, error) { return nil, nil }

// selected is the path of the selected row.
func selected[T any](l *rowList[T]) string { return l.pathOf(l.items[l.sel]) }

// collections makes one collection per path, with the path as its title.
func collections(paths ...string) []pics.CollectionInfo {
	var out []pics.CollectionInfo
	for _, p := range paths {
		out = append(out, pics.CollectionInfo{Collection: pics.Collection{Path: p, Title: p}, Days: 2, Captures: 9, Unrated: 1})
	}
	return out
}

// window opens a window on b with root as its first screen, and no library open.
func window(t *testing.T, b *browse, root screen) (*gui.Window, *state) {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // connect saves its settings
	s := &state{screens: []screen{root}, open: func(context.Context, settings) (*library, error) {
		b.wait()
		if b.openErr != nil {
			return nil, b.openErr
		}
		return &library{Source: b, close: func() error { return nil }}, nil
	}}
	cfg := windowCfg(s)
	cfg.AppInfo, cfg.Width, cfg.Height = appinfo.Info{ID: "test.pics"}, 800, 600
	return gui.NewTestWindow(t, cfg), s
}

// listWindow is window with the library b already open.
func listWindow(t *testing.T, b *browse, root screen) (*gui.Window, *state) {
	w, s := window(t, b, root)
	s.session = newSession(w.Ctx(), &library{Source: b, close: func() error { return nil }})
	return w, s
}

// connect types server into the start screen and presses connect.
func connect(t *testing.T, w *gui.Window, server string) {
	t.Helper()
	w.FrameFn()
	if err := w.TestType(fieldPrefix+"server", server); err != nil {
		t.Fatal(err)
	}
	if err := w.TestClick("connect"); err != nil {
		t.Fatal(err)
	}
}

// settled reports whether the rows of l are read for the current gen.
func settled[T any](l *rowList[T], s *state) bool { return l.gen == s.gen && l.since.IsZero() }

func TestStartConnects(t *testing.T) {
	w, s := window(t, newBrowse(), &startScreen{})
	connect(t, w, "photos")
	until(t, w, func() bool { return s.session != nil && len(s.screens) == 2 })
	if _, ok := s.screens[1].(*rowList[pics.CollectionInfo]); !ok {
		t.Fatalf("pushed %T, want the collections", s.screens[1])
	}
	var kept settings
	if err := gui.LoadSettings(w, &kept); err != nil || kept.Server != "photos" {
		t.Error(kept, err)
	}
}

func TestStartShowsErrorAndKeepsInput(t *testing.T) {
	b := newBrowse()
	b.openErr = errors.New("ssh failed (exit status 255): photos: Permission denied (publickey).")
	b.hold = make(chan struct{})
	st := &startScreen{}
	w, s := window(t, b, st)
	connect(t, w, "photos")
	until(t, w, func() bool { return strings.Contains(shown(w), "connecting to photos…") })
	close(b.hold)
	until(t, w, func() bool { return st.err != nil })
	if !strings.Contains(shown(w), b.openErr.Error()) || st.server != "photos" || s.session != nil || len(s.screens) != 1 {
		t.Errorf("shown %q, server %q, session %v, screens %d", shown(w), st.server, s.session != nil, len(s.screens))
	}
}

func TestEmptyLoadingError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		root  func() screen
		empty string
	}{
		{"collections", newCollections, "No collections yet. Press i to import a card."},
		{"days", func() screen { return newDays(pics.CollectionInfo{}) }, "No days yet. Press i to import a card."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBrowse()
			sc := tc.root()
			w, _ := listWindow(t, b, sc)
			until(t, w, func() bool { return strings.Contains(shown(w), tc.empty) })

			b = newBrowse()
			b.hold = make(chan struct{})
			defer close(b.hold)
			sc = tc.root()
			w, _ = listWindow(t, b, sc)
			w.FrameFn()
			if strings.Contains(shown(w), "loading…") {
				t.Error("loading text at once")
			}
			until(t, w, func() bool { return strings.Contains(shown(w), "loading…") })

			b = newBrowse()
			b.err = errors.New("no index")
			sc = tc.root()
			w, _ = listWindow(t, b, sc)
			until(t, w, func() bool { return strings.Contains(shown(w), "no index") })
		})
	}
}

func TestEnterAndEscKeepPosition(t *testing.T) {
	b := newBrowse()
	b.collections = collections("a", "b", "c")
	b.days = []pics.DayInfo{{Path: "b/1", Date: "2025-01-21"}, {Path: "b/2", Date: "2025-01-22"}}
	w, s := window(t, b, &startScreen{})
	connect(t, w, "photos")
	until(t, w, func() bool { return len(s.screens) == 2 })
	cols := s.screens[1].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	press(w, gui.KeyDown)
	press(w, gui.KeyEnter)
	until(t, w, func() bool { return len(s.screens) == 3 })
	days := s.screens[2].(*rowList[pics.DayInfo])
	until(t, w, func() bool { return settled(days, s) })
	press(w, gui.KeyDown)
	press(w, gui.KeyEscape)
	if len(s.screens) != 2 || cols.sel != 1 || selected(cols) != "b" || days.sel != 1 {
		t.Fatalf("screens %d, collections at %d %q", len(s.screens), cols.sel, selected(cols))
	}
	press(w, gui.KeyEscape)
	if len(s.screens) != 1 {
		t.Fatal("Esc on the collections did not lead to the start screen")
	}
}

func TestKeysMoveSelection(t *testing.T) {
	b := newBrowse()
	for i := range 25 {
		b.collections = append(b.collections, collections(fmt.Sprintf("%02d", i))...)
	}
	w, s := listWindow(t, b, newCollections())
	cols := s.screens[0].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	for _, step := range []struct {
		key  gui.KeyCode
		mod  gui.Modifier
		want int
	}{
		{gui.KeyDown, 0, 1}, {gui.KeyJ, 0, 2}, {gui.KeyUp, 0, 1}, {gui.KeyK, 0, 0}, {gui.KeyUp, 0, 0},
		{gui.KeyPageDown, 0, 15}, {gui.KeyPageDown, 0, 24}, {gui.KeyPageUp, 0, 9},
		{gui.KeyHome, 0, 0}, {gui.KeyEnd, 0, 24}, {gui.KeyG, 0, 0}, {gui.KeyG, gui.ModShift, 24}, {gui.KeyDown, 0, 24},
	} {
		w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: step.key, Modifiers: step.mod})
		w.FrameFn()
		if want := fmt.Sprintf("%02d", step.want); cols.sel != step.want || selected(cols) != want {
			t.Fatalf("key %d: at %d %q, want %d %q", step.key, cols.sel, selected(cols), step.want, want)
		}
	}
}

func TestClickSelectsAndOpens(t *testing.T) {
	b := newBrowse()
	b.collections = collections("alpha", "beta")
	w, s := listWindow(t, b, newCollections())
	cols := s.screens[0].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	clickText(t, w, "beta")
	if cols.sel != 1 || selected(cols) != "beta" || len(s.screens) != 1 {
		t.Fatal("a click does not select", cols.sel, len(s.screens))
	}
	clickText(t, w, "beta")
	if len(s.screens) != 2 {
		t.Fatal("a double click does not open")
	}
}

func TestReloadKeepsSelection(t *testing.T) {
	b := newBrowse()
	b.collections = collections("a", "b", "c")
	w, s := listWindow(t, b, newCollections())
	cols := s.screens[0].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	press(w, gui.KeyDown)
	press(w, gui.KeyDown)
	b.collections = collections("0", "a", "b", "c")
	press(w, gui.KeyR)
	until(t, w, func() bool { return settled(cols, s) })
	if cols.sel != 3 || selected(cols) != "c" {
		t.Errorf("selection at %d %q, want 3 \"c\"", cols.sel, selected(cols))
	}
}

// TestShots renders the screens into the directory PICS_SHOTS names.
func TestShots(t *testing.T) {
	dir := os.Getenv("PICS_SHOTS")
	if dir == "" {
		t.Skip("PICS_SHOTS names no directory")
	}
	b := newBrowse()
	b.collections = collections("kampinos", "tatry")
	b.days = []pics.DayInfo{{Path: "kampinos/14950121", Date: "2025-01-21", Title: "Kampinos", Captures: 271, Unrated: 40, Problems: []string{"x"}}, {Path: "kampinos/14950122", Date: "2025-01-22", Captures: 122, Unrated: 11}}
	for _, sh := range []struct {
		name string
		root screen
	}{{"start-ready", &startScreen{}}, {"start", &startScreen{}}, {"collections", newCollections()}, {"days", newDays(collections("kampinos")[0])}} {
		w, s := window(t, b, sh.root)
		b.openErr = nil
		if sh.name == "start" {
			b.openErr = errors.New("ssh failed (exit status 255): photos: Permission denied (publickey).")
			connect(t, w, "photos")
			until(t, w, func() bool { return strings.Contains(shown(w), "Permission denied") })
		} else if sh.name == "start-ready" {
			st := sh.root.(*startScreen)
			s.set.Server, st.shown = "photos.local", false
			w.InvalidateLayout()
			until(t, w, func() bool { return w.FocusID() != "" })
			idle(w)
		} else {
			s.session = newSession(w.Ctx(), &library{Source: b, close: func() error { return nil }})
			until(t, w, func() bool { return strings.Contains(shown(w), "captures") })
		}
		shoot(t, w, dir, sh.name, 2)
	}
}

func TestKeysOfTheLists(t *testing.T) {
	b := newBrowse()
	for i := range 100 {
		b.collections = append(b.collections, collections(fmt.Sprintf("c%03d", i))...)
	}
	w, s := listWindow(t, b, &startScreen{})
	s.push(w, newCollections())
	cols := s.screens[1].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	press(w, gui.KeyEnd)
	idle(w)
	if last := shapes(w, func(s *gui.Shape) bool { return s.TC != nil && strings.TrimSpace(s.TC.Text) == "c099" }); len(last) != 1 || last[0].Y > 560 {
		t.Fatal("the list does not scroll to the selection", last)
	}
	typeKeys(w, gui.KeyLeft, gui.KeyH) // not back: the way here would be a new connect
	if len(s.screens) != 2 {
		t.Fatal("left the collections")
	}
	for _, k := range []struct {
		key   gui.KeyCode
		title string
	}{{gui.KeyKPEnter, "c099"}, {gui.KeyF, "find in all days"}} {
		press(w, k.key)
		if got := s.screens[len(s.screens)-1].title(); got != k.title {
			t.Fatal("key", k.key, "opens", got)
		}
		press(w, gui.KeyEscape)
	}
}

func TestCountsAreReadAfterRating(t *testing.T) {
	for _, answer := range []error{nil, errors.New("cut off")} { // saved, or read back
		countsAfterRating(t, answer)
	}
}

func countsAfterRating(t *testing.T, answer error) {
	b := newBrowse()
	b.collections = collections("a")
	w, s := listWindow(t, b, newCollections())
	until(t, w, func() bool { return strings.Contains(shown(w), "1 unrated") })
	s.loadDay(w, testDay, func(pics.Day, error) {})
	until(t, w, func() bool { return s.why(idB) == "" })
	s.push(w, &fakeScreen{})
	b.answers = []error{answer}
	s.rate(w, idB, "2")
	until(t, w, func() bool { return len(s.edits) == 0 })
	b.collections = collections("a") // a new slice: the screen holds the old one
	b.collections[0].Unrated = 0
	press(w, gui.KeyEscape)
	until(t, w, func() bool { return strings.Contains(shown(w), "0 unrated") })
}

func TestStaleListIsDropped(t *testing.T) {
	w, s := listWindow(t, newBrowse(), newCollections())
	cols := s.screens[0].(*rowList[pics.CollectionInfo])
	until(t, w, func() bool { return settled(cols, s) })
	reads := make(chan chan []pics.CollectionInfo, 2)
	cols.read = func(context.Context, app.Source) ([]pics.CollectionInfo, error) {
		answer := make(chan []pics.CollectionInfo)
		reads <- answer
		return <-answer, nil
	}
	press(w, gui.KeyR)
	old := <-reads
	press(w, gui.KeyR)
	newest := <-reads
	newest <- collections("new")
	until(t, w, func() bool { return settled(cols, s) })
	old <- collections("old")
	idle(w)
	if selected(cols) != "new" {
		t.Fatal("an old answer counts", selected(cols))
	}
}

func TestRows(t *testing.T) {
	b := newBrowse()
	b.collections = []pics.CollectionInfo{
		{Collection: pics.Collection{Path: "empty"}},
		{Collection: pics.Collection{Path: "one"}, First: "2025-01-21", Last: "2025-01-21", Days: 1, Captures: 1},
		{Collection: pics.Collection{Path: "two"}, First: "2025-01-21", Last: "2025-02-01", Days: 2, Captures: 12},
	}
	w, _ := listWindow(t, b, newCollections())
	until(t, w, func() bool { return strings.Contains(shown(w), "empty") })
	text := shown(w)
	for _, want := range []string{" 1 day\n", "2 days", " 1 capture\n", "12 captures", "2025-01-21 – 2025-02-01", "2025-01-21 "} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %q", want, text)
		}
	}
	if strings.Count(text, "–") != 1 {
		t.Error("a dash without two dates", text)
	}
}

func TestStartFieldIsReady(t *testing.T) {
	st := &startScreen{}
	w, s := window(t, newBrowse(), st)
	s.set.Server, st.shown = "photos", false // as main.go would have set it before the first frame
	w.InvalidateLayout()
	ready := func() bool { return w.FocusID() == fieldPrefix+"server" && st.server == "photos" }
	until(t, w, ready)
	idle(w)
	if err := w.TestType(w.FocusID(), "2"); err != nil || st.server != "photos2" {
		t.Fatal("the cursor is not at the end", st.server, err)
	}
	st.server = "photos"
	w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: gui.KeyEnter})
	until(t, w, func() bool { return len(s.screens) == 2 })
	press(w, gui.KeyEscape)
	until(t, w, ready)
}

func TestVerifyScope(t *testing.T) {
	day := newGrid("trip/d1").(*grid)
	for _, c := range []struct {
		on   screen
		want string
	}{{newCollections(), ""}, {newDays(collections("trip")[0]), "trip"}, {day, "trip/d1"}, {&photo{grid: day}, "trip/d1"}, {newFind(), ""}} {
		if got := newVerify(&state{screens: []screen{c.on}}).(*verifyScreen).path; got != c.want {
			t.Errorf("%T: v verifies %q, want %q", c.on, got, c.want)
		}
	}
}
