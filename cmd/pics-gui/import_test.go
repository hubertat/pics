package main

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/appinfo"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
)

// noIndex stands for the search index.
type noIndex struct{ app.Index }

func (noIndex) SchemaOK(context.Context) (bool, error)                     { return true, nil }
func (noIndex) PutDay(context.Context, pics.Collection, pics.Day) error    { return nil }
func (noIndex) Exif(context.Context, string) (map[string]pics.File, error) { return nil, nil }
func (noIndex) Collections(context.Context) ([]pics.CollectionInfo, error) { return nil, nil }
func (noIndex) Tags(context.Context) ([]pics.TagCount, error)              { return nil, nil }

// testTarget is the real archive, with places to stop it.
type testTarget struct {
	*app.App
	inventory, before, after chan struct{} // if set, the call waits for it
	lose, deaf               bool          // Put gets no answer, before or after storing
}

func waitFor(ctx context.Context, c chan struct{}) {
	if c != nil {
		select {
		case <-c:
		case <-ctx.Done():
		}
	}
}

func (t *testTarget) Inventory(ctx context.Context) (app.Inventory, error) {
	waitFor(ctx, t.inventory)
	return t.App.Inventory(ctx)
}

func (t *testTarget) Put(ctx context.Context, u app.Upload, body io.Reader) (app.PutResult, error) {
	waitFor(ctx, t.before)
	data, err := io.ReadAll(body)
	if err != nil || t.lose {
		return app.PutResult{}, cmp.Or(err, app.ErrLost)
	}
	waitFor(ctx, t.after) // all bytes are there, the reply is not
	if ctx.Err() != nil {
		return app.PutResult{}, ctx.Err()
	}
	res, err := t.App.Put(ctx, u, bytes.NewReader(data))
	if t.deaf {
		return app.PutResult{}, app.ErrLost
	}
	return res, err
}

// writeTree puts files into dir; a name that ends in / makes a directory nobody can read.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, "/") {
			if err := os.Mkdir(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(p, 0o755) })
		} else if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// testLibrary is a temporary archive that holds files, recorded as imported into trip.
func testLibrary(t *testing.T, files map[string]string) *testTarget {
	t.Helper()
	dir, card := t.TempDir(), t.TempDir()
	writeTree(t, dir, map[string]string{".pics": "version = 1\nrole = \"library\"\n"})
	lib, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lib.Close() })
	a := app.New(lib, noIndex{})
	if len(files) > 0 {
		writeTree(t, card, files)
		c, err := app.ScanCard(t.Context(), card)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := app.Compare(t.Context(), c, app.Inventory{}, "trip", nil)
		if err == nil {
			err = plan.Select(nil, false)
		}
		if err == nil {
			err = app.Transfer(t.Context(), c, a, plan, nil)
		}
		if err != nil || len(plan.Summary().NotInArchive) > 0 {
			t.Fatal(err, plan.Summary())
		}
	}
	return &testTarget{App: a}
}

// importing opens a window on tg with the import form for a card with these files, to go
// into the collection trip, and returns both.
func importing(t *testing.T, tg *testTarget, files map[string]string) (*gui.Window, *state, *importScreen) {
	t.Helper()
	card := t.TempDir()
	writeTree(t, card, files)
	s := &state{screens: []screen{&fakeScreen{}},
		open: func(context.Context, settings) (*library, error) {
			return &library{Source: tg.App, close: func() error { return nil },
				dial: func() (app.Importer, func() error, error) { return tg, func() error { return nil }, nil }}, nil
		}}
	cfg := windowCfg(s)
	cfg.AppInfo, cfg.Width, cfg.Height = appinfo.Info{ID: "test.pics"}, 1000, 700
	w := gui.NewTestWindow(t, cfg)
	s.connect(w, settings{Dir: "/photos"}, func(error) {})
	until(t, w, func() bool { return s.session != nil })
	press(w, gui.KeyI)
	sc := s.screens[len(s.screens)-1].(*importScreen)
	sc.card, sc.collection, sc.path = card, newCollection, "trip"
	w.FrameFn()
	return w, s, sc
}

// compared runs the comparison to the plan.
func compared(t *testing.T, w *gui.Window, sc *importScreen) {
	t.Helper()
	press(w, gui.KeyEnter)
	until(t, w, func() bool { return sc.step == stepPlan || sc.step == stepForm })
	if sc.step != stepPlan {
		t.Fatal(sc.problem)
	}
}

// copied clicks the copy button and waits for the account.
func copied(t *testing.T, w *gui.Window, sc *importScreen) {
	t.Helper()
	clickID(t, w, "import-copy")
	until(t, w, func() bool { return sc.step == stepDone })
}

func clickID(t *testing.T, w *gui.Window, id string) {
	t.Helper()
	if err := w.TestClick(id); err != nil {
		t.Fatal(err)
	}
	w.FrameFn()
}

func wants(t *testing.T, w *gui.Window, parts ...string) {
	t.Helper()
	all := shown(w)
	for _, part := range parts {
		if !strings.Contains(all, part) {
			t.Errorf("not shown: %q in\n%s", part, all)
		}
	}
}

func TestPlanShowsNewPresentConflict(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/OLD.JPG": "old", "d1/SAME.JPG": "theirs", "d1/PAIR.JPG": "jpeg"})
	w, _, sc := importing(t, tg, map[string]string{"d1/OLD.JPG": "old", "d1/SAME.JPG": "mine", "d1/SAME.ARW": "raw",
		"d1/PAIR.JPG": "jpeg", "d1/PAIR.ARW": "raw2", "d1/NEW.JPG": "new", "MISC/notes.xml": "x"})
	compared(t, w, sc)
	// The folded day shows only what needs a look.
	wants(t, w, "7 files on the card:", "2 to copy, 7 B", "2 already there", "3 will NOT be copied",
		"d1  no date  6 files: 3 new, 2 already there, 1 conflict", "[-]",
		"conflict: archive has another SAME.JPG; whole capture stays on card",
		"joins a capture in the archive: check it is the same shot",
		"1 file outside day directories will NOT be copied: MISC/notes.xml", "copy 2 files, 7 B")
	sc.sel = 4 // the conflict: its row is repeated in full below the list
	w.InvalidateLayout()
	wants(t, w, "SAME JPG+ARW conflict: archive has another SAME.JPG; whole capture stays on card")
	if all := shown(w); strings.Contains(all, "\nNEW\n") {
		t.Error("a folded day shows an ordinary capture:", all)
	}
	sc.sel = 2 // the day, below the warning and its file
	press(w, gui.KeyEnter)
	wants(t, w, "\nNEW\n", "\nOLD\n", "already there")
}

func TestCardPathIsExact(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/A.JPG": "a"})
	w, s, sc := importing(t, tg, nil)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"camera /d1/B.JPG": "not yet there", "camera/d1/A.JPG": "a"})
	sc.card = filepath.Join(root, "camera ")
	compared(t, w, sc)
	wants(t, w, "1 to copy")
	if s.set.Card != sc.card {
		t.Errorf("remembered %q", s.set.Card)
	}
}

func TestNewCollection(t *testing.T) {
	tg := testLibrary(t, nil)
	w, s, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a"})
	sc.name = "My trip"
	compared(t, w, sc)
	s.set.Collection = "other" // as a later comparison of another card leaves it
	sc.card = "/another/card"
	w.InvalidateLayout()
	wants(t, w, "→  trip (new collection)", sc.dir, "new day")
	if err := w.TestType(w.ResolveID(fieldPrefix + "day-d1")[0], "lake 2"); err != nil {
		t.Fatal(err)
	}
	if sc.step != stepPlan || sc.off["d1"] {
		t.Error("typing in the description acted on the plan")
	}
	copied(t, w, sc)
	d, err := tg.Day(t.Context(), "trip/d1")
	if err != nil || d.Description != "lake 2" || s.set.Card != sc.dir || sc.collection != "trip" {
		t.Error(d.Description, err, s.set)
	}
	inv, err := tg.Inventory(t.Context())
	if err != nil || len(inv.Problems) > 0 {
		t.Fatal(inv.Problems, err)
	}
	if meta, err := os.ReadFile(filepath.Join(filepath.Dir(fileOf(t, tg, "trip/d1/A.JPG")), "..", ".pics")); !strings.Contains(string(meta), "My trip") {
		t.Error("the title is not saved", string(meta), err)
	}
}

func TestPhasesInOrder(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/A.JPG": "same size"})
	tg.inventory, tg.before, tg.after = make(chan struct{}), make(chan struct{}), make(chan struct{})
	w, s, sc := importing(t, tg, map[string]string{"d1/B.JPG": "also this"})
	press(w, gui.KeyEnter)
	wants(t, w, "scanning the card")
	until(t, w, func() bool { return sc.prog.what == "reading the inventory" })
	close(tg.inventory)
	until(t, w, func() bool { return sc.step == stepPlan })
	if p := sc.prog; p.what != "comparing" || p.done != 9 || p.total != 9 {
		t.Error("compared:", p)
	}
	clickID(t, w, "import-copy")
	until(t, w, func() bool { return sc.prog.what == "sending" })
	s.set.Collection = "other"
	w.InvalidateLayout()
	wants(t, w, "sending  0 B of 9 B", "Copying into trip: ")
	s.back(w)
	wants(t, w, "importing 0 %")
	press(w, gui.KeyI)
	close(tg.before)
	until(t, w, func() bool { return sc.prog.what == "verifying on the server" })
	wants(t, w, "verifying on the server  9 B of 9 B")
	close(tg.after)
	until(t, w, func() bool { return sc.step == stepDone })
}

func TestPartialDayLeavesOtherFiles(t *testing.T) {
	tg := testLibrary(t, map[string]string{"x/A.JPG": "a"})
	w, _, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a", "d1/B.JPG": "bb", "d1/C.MP4": "video", "MISC/X.MP4": "a"})
	compared(t, w, sc)
	clickID(t, w, "import-existing") // also what is only elsewhere
	sc.sel = 2                       // the day, below the warning about MISC and its file
	press(w, gui.KeyEnter)           // unfolds
	press(w, gui.KeyDown)
	press(w, gui.KeySpace) // unticks A
	wants(t, w, "[-]", "1 capture unticked, other files are left out", "1 to copy, 2 B")
	clickID(t, w, "import-existing")
	wants(t, w, "[ ]", "1 capture unticked, other files are left out", "1 to copy, 2 B") // not back by itself
	press(w, gui.KeyUp)
	press(w, gui.KeyEnter) // folds
	wants(t, w, "1 capture unticked, other files are left out")
	press(w, gui.KeySpace)
	wants(t, w, "2 to copy, 7 B")
	copied(t, w, sc)
	wants(t, w, "only elsewhere: MISC/X.MP4 is at trip/x/A.JPG", "only elsewhere: d1/A.JPG is at trip/x/A.JPG",
		"2 copied and verified now")
}

func TestNothingTickedCopiesNothing(t *testing.T) {
	tg := testLibrary(t, nil)
	w, s, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a", "d2/B.JPG": "bb", "d2/C.MP4": "video"})
	compared(t, w, sc)
	press(w, gui.KeySpace)
	press(w, gui.KeyDown)
	press(w, gui.KeySpace)
	wants(t, w, "nothing to copy", "3 will NOT be copied", "[ ]")
	if w.TestClick("import-copy") == nil || sc.step != stepPlan || sc.pending != 0 {
		t.Fatal("copies with nothing ticked")
	}
	press(w, gui.KeyC)
	idle(w)
	if inv, err := tg.Inventory(t.Context()); err != nil || len(inv.Files) > 0 || s.job.phase != "comparing" || sc.step != stepPlan {
		t.Fatal("c copies with nothing ticked", s.job.phase, inv.Files, err)
	}
	press(w, gui.KeyA)
	wants(t, w, "copy 3 files, 8 B")
}

func TestRecordsWithoutBytes(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/A.JPG": "a"})
	root := filepath.Dir(filepath.Dir(filepath.Dir(fileOf(t, tg, "trip/d1/A.JPG"))))
	writeTree(t, root, map[string]string{"trip/d1/SHA256SUMS": ""}) // archived, without a checksum
	w, _, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a"})
	compared(t, w, sc)
	wants(t, w, "1 to verify and record", "verify and record 1 file", "1 unknown")
	copied(t, w, sc)
	wants(t, w, "The 1 file on the card is in the archive.", "1 verified and recorded")
}

func fileOf(t *testing.T, tg *testTarget, p string) string {
	t.Helper()
	f, err := tg.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	return f.Name()
}

func TestCompleteOnlyBySummary(t *testing.T) {
	const all = "on the card is in the archive."
	for name, c := range map[string]struct {
		there, card map[string]string
		keys        []gui.KeyCode // on the plan
		cancel      bool
		headline    string
	}{
		"conflict": {there: map[string]string{"d1/A.JPG": "theirs"}, card: map[string]string{"d1/A.JPG": "mine", "d1/B.JPG": "b"},
			headline: "1 of 2 files is NOT confirmed"},
		"unticked": {card: map[string]string{"d1/A.JPG": "a", "d2/B.JPG": "bb"}, keys: []gui.KeyCode{gui.KeySpace},
			headline: "1 of 2 files is NOT confirmed"},
		"unreadable": {card: map[string]string{"d1/A.JPG": "a", "d2/": ""}, headline: "NOT all of the card was read"},
		// Everything is there, only elsewhere; the option copies it again, and that is cancelled.
		"cancelled": {there: map[string]string{"x/A.JPG": "a"}, card: map[string]string{"d1/A.JPG": "a"},
			cancel: true, headline: "The 1 file " + all},
	} {
		t.Run(name, func(t *testing.T) {
			tg := testLibrary(t, c.there)
			w, s, sc := importing(t, tg, c.card)
			compared(t, w, sc)
			for _, k := range c.keys {
				press(w, k)
			}
			if c.cancel {
				wants(t, w, "The 1 file "+all, "nothing to copy")
				clickID(t, w, "import-existing")
				// The connection is slow, so the cancel comes before anything is sent.
				hold, dial := make(chan struct{}), s.dial
				s.session.dial = func() (app.Importer, func() error, error) {
					<-hold
					return dial()
				}
				clickID(t, w, "import-copy")
				clickID(t, w, "import-cancel")
				close(hold)
				until(t, w, func() bool { return sc.step == stepDone })
				wants(t, w, "cancelled", "only elsewhere: d1/A.JPG is at trip/x/A.JPG")
			} else {
				copied(t, w, sc)
			}
			wants(t, w, c.headline)
			if !c.cancel && (strings.Contains(shown(w), "card is in") || strings.Contains(shown(w), "card are in")) {
				t.Error("claims all files:", shown(w))
			}
			if s.running() {
				t.Error("still running")
			}
		})
	}
}

func TestBrowseWhileImporting(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d0/Z.JPG": "z"})
	tg.after = make(chan struct{})
	w, s, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a", "d1/B.JPG": "bb"})
	compared(t, w, sc)
	press(w, gui.KeyC)
	press(w, gui.KeyEscape)
	var reads sync.WaitGroup
	for range 5 {
		reads.Add(1)
		s.loadDay(w, "trip/d0", func(d pics.Day, err error) {
			if err != nil || len(d.Captures) != 1 {
				t.Error(d, err)
			}
			reads.Done()
		})
	}
	read := make(chan struct{})
	go func() { reads.Wait(); close(read) }()
	until(t, w, func() bool {
		select {
		case <-read:
			return true
		default:
			return false
		}
	})
	s.say("Not saved: the rating of X")
	close(tg.after)
	until(t, w, func() bool { return !s.running() })
	wants(t, w, "import finished: i", "Not saved: the rating of X")
	press(w, gui.KeyI)
	if s.screens[len(s.screens)-1] != screen(sc) {
		t.Fatal("the result of the hidden import is gone")
	}
	wants(t, w, "All 2 files on the card are in the archive.", "2 copied and verified now")
	if strings.Contains(shown(w), "import finished") {
		t.Error("the header still tells of a result that is shown")
	}
}

// However the transfer breaks, the next comparison offers exactly what the archive lacks.
func TestLostConnection(t *testing.T) {
	for name, c := range map[string]struct {
		lose, deaf, cancel bool
		account            []string
		left               []string // by the second comparison
	}{
		"no answer": {lose: true, left: []string{"2 to copy, 3 B"}, account: []string{"2 of 2 files are NOT confirmed",
			"d1/A.JPG: not confirmed, compare again: ", "d1/B.JPG: not sent", "The import stopped: "}},
		"reply lost after the file was stored": {deaf: true, left: []string{"1 to copy, 2 B", "1 already there"},
			account: []string{"2 of 2 files are NOT confirmed", "d1/B.JPG: not sent"}},
		"cancelled during the second file": {cancel: true, left: []string{"1 to copy, 2 B", "1 already there"},
			account: []string{"1 of 2 files is NOT confirmed", "d1/B.JPG: interrupted", "The import stopped: cancelled."}},
	} {
		t.Run(name, func(t *testing.T) {
			tg := testLibrary(t, nil)
			tg.lose, tg.deaf = c.lose, c.deaf
			if c.cancel {
				tg.after = make(chan struct{}, 1)
				tg.after <- struct{}{} // the first file passes
			}
			w, _, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a", "d1/B.JPG": "bb"})
			compared(t, w, sc)
			clickID(t, w, "import-copy")
			if c.cancel {
				until(t, w, func() bool {
					return sc.prog.what == "verifying on the server" && strings.HasSuffix(sc.prog.file, "B.JPG")
				})
				clickID(t, w, "import-cancel")
			}
			until(t, w, func() bool { return sc.step == stepDone })
			wants(t, w, c.account...)
			tg.lose, tg.deaf = false, false
			clickID(t, w, "import-again")
			until(t, w, func() bool { return sc.step == stepPlan })
			wants(t, w, c.left...)
		})
	}
}

func TestOpenImported(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d0/R.JPG": "r", "d1/A.JPG": "a"})
	root := filepath.Dir(filepath.Dir(filepath.Dir(fileOf(t, tg, "trip/d0/R.JPG"))))
	writeTree(t, root, map[string]string{"trip/d0/SHA256SUMS": ""}) // d0 is only recorded, nothing is stored there
	w, s, sc := importing(t, tg, map[string]string{"d0/R.JPG": "r", "d1/A.JPG": "a", "d2/B.JPG": "bb"})
	compared(t, w, sc)
	wants(t, w, "1 already there")
	copied(t, w, sc)
	wants(t, w, "1 copied and verified now", "1 verified and recorded", matched)
	gen := s.gen
	clickID(t, w, "import-open")
	if g, ok := s.screens[len(s.screens)-1].(*grid); !ok || g.day != "trip/d2" || s.gen == gen {
		t.Errorf("opened %+v, without reading again: %v", g, s.gen == gen)
	}
	press(w, gui.KeyEscape)
	if !slices.Contains(s.screens, screen(sc)) || sc.step != stepDone {
		t.Error("the account is gone")
	}
}

// The card path is long and the plan has every kind of count: nothing leaves the window.
func TestNarrowWindowKeepsActions(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/SAME.JPG": "theirs", "d1/OLD.JPG": "old", "d2/R.JPG": "r", "x/E.JPG": "elsewhere"})
	root := filepath.Dir(filepath.Dir(filepath.Dir(fileOf(t, tg, "trip/d1/OLD.JPG"))))
	writeTree(t, root, map[string]string{"trip/d2/SHA256SUMS": ""}) // d2 has no checksum
	w, _, sc := importing(t, tg, nil)
	long := filepath.Join(t.TempDir(), strings.Repeat("a long name of a card/", 6))
	writeTree(t, long, map[string]string{"d1/SAME.JPG": "mine", "d1/OLD.JPG": "old", "d1/E.JPG": "elsewhere",
		"d1/N.JPG": "n", "d2/R.JPG": "r"})
	sc.card, sc.collection = long, "trip"
	compared(t, w, sc)
	wants(t, w, "to verify and record", "already there", "only elsewhere, not copied", "1 will NOT be copied")
	inside := func(parts ...string) {
		t.Helper()
		seen := 0
		var walk func(gui.Layout)
		walk = func(l gui.Layout) {
			if l.Shape != nil && l.Shape.TC != nil && slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(l.Shape.TC.Text, p) }) {
				seen++
				if l.Shape.X+l.Shape.Width > 900 || l.Shape.Y+l.Shape.Height > 600 {
					t.Errorf("outside the window: %q at %v,%v size %vx%v", l.Shape.TC.Text, l.Shape.X, l.Shape.Y, l.Shape.Width, l.Shape.Height)
				}
			}
			for _, c := range l.Children {
				walk(c)
			}
		}
		walk(*w.TestRender(nil))
		if seen < len(parts) {
			t.Error("not shown:", parts)
		}
	}
	w.EventFn(&gui.Event{Type: gui.EventResized, WindowWidth: 900, WindowHeight: 600})
	w.InvalidateLayout()
	inside("→  trip", "change…", "will NOT be copied", "only elsewhere, not copied", "copy 1 file")
	sc.plan.Collection = strings.Repeat("c", 180)
	w.InvalidateLayout()
	inside("change…")
	sc.plan.Collection = "trip"
	copied(t, w, sc)
	name := strings.Repeat("n", 150) + ".JPG: conflict"
	sc.lines[0].text = name
	w.InvalidateLayout()
	inside("open imported photos", "compare again", "other card…")
	var wrapped func(gui.Layout) bool
	wrapped = func(l gui.Layout) bool { // the whole line, on two lines, inside the window
		if l.Shape != nil && l.Shape.TC != nil && l.Shape.TC.Text == name && l.Shape.Height > 30 && l.Shape.X+l.Shape.Width <= 900 {
			return true
		}
		return slices.ContainsFunc(l.Children, wrapped)
	}
	if !wrapped(*w.TestRender(nil)) {
		t.Error("the selected line is not shown in full")
	}
}

// slowList answers each request for the collections when the test says so.
type slowList struct {
	app.Source
	asked chan chan []pics.CollectionInfo
}

func (l slowList) Collections(context.Context) ([]pics.CollectionInfo, error) {
	answer := make(chan []pics.CollectionInfo)
	l.asked <- answer
	return <-answer, nil
}

func TestStaleCollectionsAreDropped(t *testing.T) {
	w, s, sc := importing(t, testLibrary(t, nil), nil)
	idle(w)
	src := slowList{s.session.Source, make(chan chan []pics.CollectionInfo, 2)}
	s.session.Source = src
	ask := func() chan []pics.CollectionInfo {
		s.gen++
		w.InvalidateLayout()
		w.FrameFn()
		return <-src.asked
	}
	old, fresh := ask(), ask()
	fresh <- []pics.CollectionInfo{{Path: "fresh"}}
	until(t, w, func() bool { return len(sc.lists) == 1 })
	old <- []pics.CollectionInfo{{Path: "stale"}}
	idle(w)
	if sc.lists[0].Path != "fresh" {
		t.Error("shows", sc.lists)
	}
}

// awake is the part of the platform that keeps the computer up.
type awake struct {
	gui.NativePlatform
	on atomic.Bool
}

func (a *awake) SetKeepAwake(on bool, _, _ string) error {
	a.on.Store(on)
	return nil
}
func (*awake) SystemAppearance() (gui.Appearance, bool)         { var a gui.Appearance; return a, false }
func (*awake) SetSystemAppearanceCallback(func(gui.Appearance)) {}
func (*awake) A11yInit(func(int, int))                          {}
func (*awake) A11ySync([]gui.A11yNode, int, int)                {}
func (*awake) A11yAnnounce(string)                              {}
func (*awake) A11yDestroy()                                     {}

func TestOtherLibraryLetsTheComputerSleep(t *testing.T) {
	tg := testLibrary(t, nil)
	tg.inventory = make(chan struct{})
	w, s, _ := importing(t, tg, map[string]string{"d1/A.JPG": "a"})
	a := &awake{}
	w.SetNativePlatform(a)
	press(w, gui.KeyEnter)
	until(t, w, a.on.Load)
	s.connect(w, settings{Dir: "/other"}, func(error) {})
	w.FrameFn()
	clickID(t, w, w.ResolveID("leave-anyway")[0])
	until(t, w, func() bool { return !a.on.Load() })
}

func TestPlanAgainStartsAtTheTop(t *testing.T) {
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("day%02d/A.JPG", i)] = "a"
	}
	w, _, sc := importing(t, testLibrary(t, nil), files)
	compared(t, w, sc)
	for range 39 {
		press(w, gui.KeyDown)
	}
	clickID(t, w, "import-change")
	compared(t, w, sc)
	idle(w)
	wants(t, w, "day00  no date")
}

func TestHiddenComparison(t *testing.T) {
	tg := testLibrary(t, nil)
	tg.inventory = make(chan struct{})
	w, s, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a"})
	press(w, gui.KeyEnter)
	s.back(w)
	s.job.cancel()
	until(t, w, func() bool { return !s.running() })
	wants(t, w, "comparison stopped: i")
	press(w, gui.KeyI)
	if s.screens[len(s.screens)-1] != screen(sc) || sc.step != stepForm {
		t.Fatal("not the form that was filled in")
	}
	wants(t, w, "cancelled", "trip")
	press(w, gui.KeyEnter)
	s.back(w)
	close(tg.inventory)
	until(t, w, func() bool { return !s.running() })
	wants(t, w, "card compared, nothing copied yet: i")
}

// Work that starts while the other library opens is asked about again.
func TestOpenAnywayAsksAgainForNewWork(t *testing.T) {
	tg := testLibrary(t, nil)
	tg.inventory, tg.before = make(chan struct{}), make(chan struct{})
	w, s, sc := importing(t, tg, map[string]string{"d1/A.JPG": "a"})
	press(w, gui.KeyEnter)
	slow, open, old := make(chan struct{}), s.open, s.session
	s.open = func(ctx context.Context, set settings) (*library, error) {
		<-slow
		return open(ctx, set)
	}
	s.connect(w, settings{Dir: "/other"}, func(error) {})
	w.FrameFn()
	clickID(t, w, w.ResolveID("leave-anyway")[0]) // the comparison
	close(tg.inventory)
	until(t, w, func() bool { return sc.step == stepPlan })
	press(w, gui.KeyC)
	close(slow)
	until(t, w, func() bool { return w.DialogIsVisible() || s.session != old })
	if s.session != old || !s.running() {
		t.Fatal("the copy was dropped without asking")
	}
	close(tg.before)
	until(t, w, func() bool { return s.session != old })
}

// A copy that never connects names every file, as any other that stops.
func TestCopyWithoutConnectionNamesFiles(t *testing.T) {
	w, s, sc := importing(t, testLibrary(t, nil), map[string]string{"d1/A.JPG": "a", "d1/B.JPG": "bb"})
	compared(t, w, sc)
	s.session.dial = func() (app.Importer, func() error, error) { return nil, nil, app.ErrOffline }
	s.back(w)
	press(w, gui.KeyI)
	copied(t, w, sc)
	wants(t, w, "2 of 2 files are NOT confirmed", "d1/A.JPG: not sent", "d1/B.JPG: not sent", "The import stopped: ")
	if sc.news() != "" {
		t.Error("seen, but still told:", sc.news())
	}
}

// What a job reports after it has ended is old news.
func TestLateProgressIsDropped(t *testing.T) {
	w, s, sc := importing(t, testLibrary(t, nil), nil)
	var late func(int)
	var shown []int
	runJob(s, w, sc, "testing", func(_ *job, v int) { shown = append(shown, v) },
		func(_ context.Context, set func(int)) func() {
			late = set
			set(2)
			return func() {}
		})
	until(t, w, func() bool { return !s.running() })
	late(1)
	time.Sleep(200 * time.Millisecond)
	idle(w)
	if len(shown) == 0 || shown[len(shown)-1] != 2 {
		t.Error("shown", shown)
	}
}

// stuckClose is a verification connection that takes long to close.
type stuckClose struct {
	app.Importer
	closing, hold chan struct{}
}

func (c stuckClose) Verify(ctx context.Context, _ string, _ func(pics.Check) error) error {
	<-ctx.Done()
	return ctx.Err()
}

func (c stuckClose) Close() error {
	close(c.closing)
	<-c.hold
	return nil
}

func TestQuitDuringVerify(t *testing.T) {
	w, s, _ := importing(t, testLibrary(t, nil), nil)
	conn := stuckClose{closing: make(chan struct{}), hold: make(chan struct{})}
	s.session.dial = func() (app.Importer, func() error, error) { return conn, conn.Close, nil }
	s.screens = []screen{&fakeScreen{}}
	press(w, gui.KeyV)
	gui.DispatchCloseRequest(w)
	w.FrameFn()
	clickID(t, w, w.ResolveID("leave-anyway")[0]) // needs a place in the window
	until(t, w, w.CloseRequested)
	<-conn.closing
	done := make(chan struct{})
	go func() { s.closing.Wait(); close(done) }()
	select {
	case <-done:
		t.Error("the wait for shutdown ended with the connection still closing")
	case <-time.After(100 * time.Millisecond):
	}
	close(conn.hold)
	<-done
}
