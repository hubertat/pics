package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// album is a fake with what the grid and the photo screen show besides the captures.
type album struct {
	*fake
	readOnly bool
	others   []pics.File
	problems []string
	tags     []pics.TagCount
	sizes    map[string]image.Point // of the previews, by file name
	dayErr   error
	gate     chan gated // if set, a page of captures waits for its release before it is read
}

type gated struct {
	q       pics.Query
	release chan struct{}
}

func newAlbum(n int) *album {
	a := &album{fake: newFake()}
	a.captures = nil
	for i := range n {
		key := fmt.Sprintf("DSC_%04d", i+1)
		a.captures = append(a.captures, pics.Capture{Key: key, Files: []pics.File{{Name: key + ".JPG", Size: 3}}})
	}
	return a
}

func (a *album) Day(ctx context.Context, path string) (pics.Day, error) {
	d, _ := a.fake.Day(ctx, path)
	d.ReadOnly, d.Others, d.Problems = a.readOnly, a.others, a.problems
	return d, a.dayErr
}

func (a *album) Captures(ctx context.Context, q pics.Query) (hits []pics.Hit, err error) {
	a.note(fmt.Sprintf("captures %d %s", q.Offset, q.Collection))
	if gate := a.gate; gate != nil { // the archive reads after the wait
		release := make(chan struct{})
		gate <- gated{q, release}
		<-release
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.captures {
		if (q.Rating == nil || c.Rating == *q.Rating) && (q.Tag == "" || slices.Contains(c.Tags, q.Tag)) {
			hits = append(hits, pics.Hit{Day: testDay, Capture: c})
		}
	}
	hits = hits[min(q.Offset, len(hits)):]
	return hits[:min(q.Limit, len(hits))], a.dayErr
}

func (a *album) Collections(context.Context) ([]pics.CollectionInfo, error) {
	return []pics.CollectionInfo{{Collection: pics.Collection{Path: "trip", Title: "Trip"}}}, nil
}

func (a *album) Tags(context.Context) ([]pics.TagCount, error) { return a.tags, nil }

func (a *album) EditTags(_ context.Context, _, key string, add, remove []string) (pics.Capture, error) {
	return a.change("tag "+key+" +"+strings.Join(add, ",")+" -"+strings.Join(remove, ","), key, func(c *pics.Capture) {
		c.Tags = append(slices.DeleteFunc(slices.Clone(c.Tags), func(t string) bool { return slices.Contains(remove, t) }), add...)
	})
}

func (a *album) Preview(ctx context.Context, path string, max int) ([]byte, error) {
	size, ok := a.sizes[strings.TrimPrefix(path, testDay+"/")]
	if !ok {
		return a.fake.Preview(ctx, path, max)
	}
	var b bytes.Buffer
	err := jpeg.Encode(&b, image.NewGray(image.Rectangle{Max: size}), nil)
	return b.Bytes(), err
}

func (a *album) Original(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("raw")), nil
}

// open4 opens a window on src, which shows the album a, with sc on top.
func open4(t *testing.T, a *album, src app.Source, sc screen, width, height int) (*gui.Window, *state) {
	t.Helper()
	if len(a.captures) == 0 { // start waits for a capture
		a.captures = []pics.Capture{{Key: "gone"}}
		w, s := start(t, a.fake, &fakeScreen{}, width, height)
		a.captures = nil
		s.confirmed = map[id]confirmed{}
		s.Source = src
		s.push(w, sc)
		w.InvalidateLayout()
		return w, s
	}
	w, s := start(t, a.fake, &fakeScreen{}, width, height)
	delete(s.readOnly, testDay) // as if the screen were the first to read the day
	s.Source = src
	s.push(w, sc)
	w.InvalidateLayout()
	return w, s
}

// loaded opens a screen of a and waits until it shows its captures.
func loaded(t *testing.T, a *album, sc screen) (*gui.Window, *state, *grid) {
	t.Helper()
	w, s := open4(t, a, a, sc, 900, 600)
	g := sc.(*grid)
	until(t, w, func() bool {
		_, ok := g.selected()
		return ok && g.since.IsZero() && s.why(g.ids[g.at]) != "loading the day…"
	})
	return w, s, g
}

// shown is the text in the window.
func shown(w *gui.Window) string {
	var b strings.Builder
	for _, s := range shapes(w, func(s *gui.Shape) bool { return s.TC != nil }) {
		b.WriteString(s.TC.Text + "\n")
	}
	return b.String()
}

func click(t *testing.T, w *gui.Window, name string) {
	t.Helper()
	w.FrameFn()
	ids := w.ResolveID(name)
	if len(ids) != 1 {
		t.Fatal("no", name, ids)
	}
	if err := w.TestClick(ids[0]); err != nil {
		t.Fatal(err)
	}
}

// shapes returns the shapes of the layout that match.
func shapes(w *gui.Window, match func(*gui.Shape) bool) (found []gui.Shape) {
	var walk func(*gui.Layout)
	walk = func(l *gui.Layout) {
		if l.Shape != nil && match(l.Shape) {
			found = append(found, *l.Shape)
		}
		for i := range l.Children {
			walk(&l.Children[i])
		}
	}
	walk(w.TestRender(nil))
	return found
}

// clickText presses the mouse on the first text that reads s, as the user would.
func clickText(t *testing.T, w *gui.Window, s string) {
	t.Helper()
	w.FrameFn()
	found := shapes(w, func(sh *gui.Shape) bool { return sh.TC != nil && strings.TrimSpace(sh.TC.Text) == s })
	if len(found) == 0 {
		t.Fatal("no text", s)
	}
	x, y := found[0].X+1, found[0].Y+1
	w.EventFn(&gui.Event{Type: gui.EventMouseDown, MouseX: x, MouseY: y})
	w.EventFn(&gui.Event{Type: gui.EventMouseUp, MouseX: x, MouseY: y})
	w.FrameFn()
}

func typeKeys(w *gui.Window, keys ...gui.KeyCode) {
	for _, k := range keys {
		press(w, k)
	}
}

func TestGridEnterAndEscKeepPosition(t *testing.T) {
	for _, sc := range []func() screen{func() screen { return newGrid(testDay) }, newFind} {
		w, s, g := loaded(t, newAlbum(200), sc())
		for range 37 {
			press(w, gui.KeyL)
		}
		press(w, gui.KeyEnter)
		if s.screens[len(s.screens)-1].title() != "DSC_0038 · 38 of 200" {
			t.Fatal("Enter opens the selected photo", s.screens[len(s.screens)-1].title())
		}
		typeKeys(w, gui.KeyL, gui.KeyL, gui.KeyEscape)
		w.FrameFn()
		if len(s.screens) != 2 || g.at != 39 {
			t.Fatal("not back on the tile of the last photo", len(s.screens), g.at)
		}
		row := shapes(w, func(s *gui.Shape) bool { return s.ID == "tile39" || s.ID == "tile40" })
		if len(row) == 2 && row[0].Y == row[1].Y && row[1].X-row[0].X != tileWidth+gap {
			t.Fatal("the columns are counted with another gap than they are drawn with", row[1].X-row[0].X)
		}
		if !inSight(w, g, 39) {
			t.Fatal("the selected tile is not in sight")
		}
		click(t, w, "tile39")
		click(t, w, "tile39")
		if len(s.screens) != 3 {
			t.Fatal("a double click does not open")
		}
	}
}

func TestKeysOfSection3(t *testing.T) {
	w, s, g := loaded(t, newAlbum(99), newGrid(testDay))
	// 900×600 has 3 columns and 2 rows of tiles.
	for _, k := range []struct {
		key  gui.KeyCode
		mods gui.Modifier
		want int
	}{
		{gui.KeyRight, 0, 1}, {gui.KeyL, 0, 2}, {gui.KeyLeft, 0, 1}, {gui.KeyH, 0, 0},
		{gui.KeyDown, 0, 3}, {gui.KeyJ, 0, 6}, {gui.KeyUp, 0, 3}, {gui.KeyK, 0, 0},
		{gui.KeyPageDown, 0, 6}, {gui.KeyPageUp, 0, 0}, {gui.KeyEnd, 0, 98}, {gui.KeyHome, 0, 0},
		{gui.KeyG, gui.ModShift, 98}, {gui.KeyG, 0, 0}, {gui.KeyL, gui.ModSuper, 0},
		// No row that way: stay. Pages keep the column.
		{gui.KeyL, 0, 1}, {gui.KeyK, 0, 1}, {gui.KeyPageUp, 0, 1}, {gui.KeyPageDown, 0, 7}, {gui.KeyPageUp, 0, 1},
		{gui.KeyEnd, 0, 98}, {gui.KeyDown, 0, 98}, {gui.KeyPageDown, 0, 98}, {gui.KeyUp, 0, 95},
		{gui.KeyH, 0, 94}, {gui.KeyPageDown, 0, 97}, {gui.KeyHome, 0, 0},
	} {
		w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: k.key, Modifiers: k.mods})
		w.FrameFn()
		idle(w)
		if g.at != k.want || !inSight(w, g, g.at) {
			t.Fatal("key", k.key, k.mods, "selects", g.at, "not", k.want, "or does not show it")
		}
	}
	rating := func() pics.Rating { c, _ := s.capture(g.ids[0]); return c.Rating }
	for _, k := range []struct {
		key  gui.KeyCode
		want pics.Rating
	}{{gui.Key1, "1"}, {gui.KeyKP2, "2"}, {gui.Key0, "0"}, {gui.KeyX, ""}, {gui.KeyKP1, "1"}} {
		press(w, k.key)
		if rating() != k.want {
			t.Fatal("key", k.key, "rates", rating())
		}
	}
	press(w, gui.KeyN)
	press(w, gui.Key2)
	if !s.set.Next || g.at != 1 || !strings.Contains(shown(w), "next after rating: on") {
		t.Fatal("n: next after rating", s.set.Next, g.at)
	}
	press(w, gui.KeyN)

	// The key that goes to a field is not typed into it; keys there are no commands.
	for key, field := range map[gui.KeyCode]string{gui.KeySlash: "filter", gui.KeyT: "tag"} {
		w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: key})
		w.EventFn(&gui.Event{Type: gui.EventChar, CharCode: 'q'})
		w.FrameFn()
		typeKeys(w, gui.Key2, gui.KeyL)
		if !strings.HasSuffix(w.FocusID(), fieldPrefix+field) || g.filterText+g.tags.typed != "" || g.at != 1 {
			t.Fatal(field, "focus", w.FocusID(), g.filterText, g.tags.typed, g.at)
		}
		press(w, gui.KeyEscape)
		if w.FocusID() != "" || len(s.screens) != 2 {
			t.Fatal("Esc does not leave the field", field, w.FocusID(), len(s.screens))
		}
	}
	press(w, gui.KeyF)
	if s.screens[len(s.screens)-1].title() != "find in all days" {
		t.Fatal("f does not find")
	}
}

func TestFilterKeepsRatedCapture(t *testing.T) {
	a := newAlbum(5)
	a.captures[3].Rating, a.captures[3].Tags = "2", []string{"forest"}
	w, s, g := loaded(t, a, newGrid(testDay))
	click(t, w, "filter-unrated")
	typeKeys(w, gui.KeyL, gui.Key2)
	until(t, w, func() bool { return len(s.edits) == 0 })
	if len(g.ids) != 4 || g.at != 1 || !strings.Contains(shown(w), "4 of 5") {
		t.Fatal("the rated capture leaves the list", len(g.ids), g.at)
	}
	s.reload(w)
	idle(w)
	if len(g.ids) != 4 || g.at != 1 {
		t.Fatal("a reload drops it", len(g.ids), g.at)
	}
	click(t, w, "filter-unrated") // the filter that is set
	if len(g.ids) != 4 {
		t.Fatal("the same filter drops what was rated", len(g.ids))
	}
	click(t, w, "filter-2")
	if !slices.Equal(g.ids, []id{{testDay, "DSC_0002"}, {testDay, "DSC_0004"}}) {
		t.Fatal(g.ids)
	}
	press(w, gui.KeySlash)
	if err := w.TestType(w.FocusID(), "forest"); err != nil {
		t.Fatal(err)
	}
	press(w, gui.KeyEnter)
	if len(g.ids) != 1 || w.FocusID() != "" {
		t.Fatal("tag filter", g.ids, w.FocusID())
	}
}

func TestFindPagesAfterRating(t *testing.T) {
	a := newAlbum(450)
	w, s, g := loaded(t, a, newFind())
	click(t, w, "filter-unrated")
	until(t, w, func() bool { return len(g.ids) == 200 && g.since.IsZero() && s.why(g.ids[0]) == "" })
	a.hold = make(chan struct{})
	press(w, gui.KeyN)
	for range 30 {
		press(w, gui.Key2)
	}
	press(w, gui.KeyEnd)
	asked := len(a.calls("captures"))
	press(w, gui.KeyL)
	idle(w)
	if len(a.calls("captures")) != asked || !strings.Contains(shown(w), "loading more…") {
		t.Fatal("asks for more while changes wait", a.calls("captures"))
	}
	close(a.hold)
	until(t, w, func() bool { return len(g.ids) > 200 })
	if got := a.calls("captures"); got[len(got)-1] != "captures 170 " {
		t.Fatal("offset counts the loaded captures that still match", got)
	}
	if g.at != 200 {
		t.Fatal("the selection does not go on past the end", g.at)
	}
	press(w, gui.KeyEnd)
	press(w, gui.KeyL)
	until(t, w, func() bool { return !g.more })
	seen := map[id]bool{}
	for _, i := range g.ids {
		seen[i] = true
	}
	if len(g.ids) != 450 || len(seen) != 450 {
		t.Fatal("skipped or twice", len(g.ids), len(seen))
	}
}

func TestFindInCollection(t *testing.T) {
	a := newAlbum(3)
	w, _, g := loaded(t, a, newFind())
	until(t, w, func() bool { return len(g.collections) > 0 })
	click(t, w, fieldPrefix+"collection")
	clickText(t, w, "Trip")
	until(t, w, func() bool { return slices.Contains(a.calls("captures"), "captures 0 trip") })
}

func TestFindLoadsDayBeforeChange(t *testing.T) {
	a := newAlbum(3)
	w, s := open4(t, a, a, newFind(), 900, 600)
	a.dayHold = make(chan struct{}) // no frame was drawn yet, so no day was asked for
	until(t, w, func() bool { return strings.Contains(shown(w), "DSC_0001") })
	press(w, gui.Key2)
	idle(w)
	if len(a.calls("rate")) != 0 || !strings.Contains(shown(w), "loading the day…") {
		t.Fatal("rated before the day says that it can be", a.calls("rate"))
	}
	close(a.dayHold)
	until(t, w, func() bool { return s.why(idAlbum(1)) == "" })
	press(w, gui.Key2)
	until(t, w, func() bool { return len(a.calls("rate DSC_0001 2")) == 1 })
}

func idAlbum(n int) id { return id{testDay, fmt.Sprintf("DSC_%04d", n)} }

func TestReadOnlyRefusesKeys(t *testing.T) {
	for _, c := range []struct {
		name, why string
		spoil     func(*album)
	}{
		{"read-only day", "the day is read-only", func(a *album) { a.readOnly = true }},
		{"problem capture", "listed twice", func(a *album) { a.captures[0].Problem = "listed twice" }},
	} {
		a := newAlbum(1)
		c.spoil(a)
		w, s, _ := loaded(t, a, newGrid(testDay))
		for _, open := range []bool{false, true} {
			if open {
				press(w, gui.KeyEnter)
			}
			s.message = ""
			typeKeys(w, gui.Key0, gui.Key1, gui.Key2, gui.KeyX, gui.KeyT)
			idle(w)
			if len(s.edits) != 0 || len(a.calls("rate")) != 0 || w.FocusID() != "" || !strings.Contains(s.message, c.why) {
				t.Fatal(c.name, len(s.edits), w.FocusID(), s.message)
			}
			if ids := w.ResolveID("rate2"); w.TestClick(ids[0]) == nil || !strings.Contains(shown(w), c.why) {
				t.Fatal(c.name, "button or reason")
			}
		}
	}
}

func TestTagSuggestions(t *testing.T) {
	a := newAlbum(2)
	a.tags = []pics.TagCount{{Tag: "family"}, {Tag: "forest"}, {Tag: "sea"}}
	a.captures[1].Tags = []string{"fog"}
	w, s, g := loaded(t, a, newGrid(testDay))
	field := func(text string, keys ...gui.KeyCode) {
		t.Helper()
		press(w, gui.KeyT)
		until(t, w, func() bool { return strings.Contains(shown(w), "family") })
		if err := w.TestType(w.FocusID(), text); err != nil {
			t.Fatal(err)
		}
		typeKeys(w, keys...)
	}
	field("F")
	if got := g.suggestions(s, g.ids[0]); !slices.Equal(got, []string{"family", "fog", "forest"}) {
		t.Fatal(got)
	}
	typeKeys(w, gui.KeyDown, gui.KeyDown, gui.KeyDown, gui.KeyUp, gui.KeyDown, gui.KeyEnter, gui.KeyEscape)
	field("fa", gui.KeyTab)
	idle(w)
	if err := w.TestType(w.FocusID(), "x"); err != nil || g.tags.typed != "familyx" {
		t.Fatal("Tab does not complete, or the cursor stays behind", g.tags.typed, err)
	}
	press(w, gui.KeyBackspace)
	typeKeys(w, gui.KeyEnter, gui.KeyEscape)
	field("new one", gui.KeyEnter, gui.KeyEscape)
	field("-for", gui.KeyDown, gui.KeyEnter, gui.KeyEscape)
	until(t, w, func() bool { return len(s.edits) == 0 })
	want := []string{"tag DSC_0001 +forest -", "tag DSC_0001 +family -", "tag DSC_0001 +new one -", "tag DSC_0001 + -forest"}
	if got := a.calls("tag DSC"); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	click(t, w, "untag family")
	if c, _ := s.capture(g.ids[0]); !slices.Equal(c.Tags, []string{"new one"}) {
		t.Fatal(c.Tags)
	}
}

func TestProblemsAndOthersVisible(t *testing.T) {
	old := copyDir
	copyDir = t.TempDir()
	defer func() { copyDir = old }()
	a := newAlbum(2)
	a.problems = []string{`rating for "DSC_0999": no such capture`}
	a.others = []pics.File{{Name: "C0001.MP4", Size: 3}}
	a.captures[0].Files = append(a.captures[0].Files, pics.File{Name: "DSC_0001.ARW", Size: 999_960,
		Exif: pics.Exif{Taken: time.Date(2025, 1, 21, 10, 4, 5, 0, time.UTC), Make: "NIKON", Model: "Z 6"}})
	w, s, _ := loaded(t, a, newGrid(testDay))
	for _, want := range []string{`! rating for "DSC_0999": no such capture`, "other file: C0001.MP4", "3 B",
		"1.0 MB", "2025-01-21 10:04:05", "NIKON Z 6"} {
		if !strings.Contains(shown(w), want) {
			t.Error("not shown:", want)
		}
	}
	for button, name := range map[string]string{"other C0001.MP4": "C0001.MP4", "copy DSC_0001.JPG": "DSC_0001.JPG"} {
		click(t, w, button)
		want := filepath.Join(copyDir, name)
		until(t, w, func() bool { return s.message == "saved a copy: "+want })
		if data, err := os.ReadFile(want); err != nil || string(data) != "raw" {
			t.Fatal(string(data), err)
		}
	}
}

func TestGridEmptyLoadingError(t *testing.T) {
	for _, c := range []struct {
		name   string
		album  func() *album
		screen func() screen
		want   string
	}{
		{"empty day", func() *album { return newAlbum(0) }, func() screen { return newGrid(testDay) }, "no JPEG or RAW files"},
		{"nothing found", func() *album { return newAlbum(0) }, newFind, "No captures match the filter"},
		{"day error", func() *album { a := newAlbum(1); a.dayErr = pics.ErrNotFound; return a },
			func() screen { return newGrid(testDay) }, "not found"},
		{"find error", func() *album { a := newAlbum(1); a.dayErr = pics.ErrNotFound; return a }, newFind, "not found"},
	} {
		a := c.album()
		w, _ := open4(t, a, a, c.screen(), 900, 600)
		until(t, w, func() bool { return strings.Contains(shown(w), c.want) })
	}

	// A filter that leaves nothing offers the way out.
	w, _, g := loaded(t, newAlbum(2), newGrid(testDay))
	click(t, w, "filter-2")
	if !strings.Contains(shown(w), "No captures match the filter") {
		t.Fatal("no word about the filter")
	}
	click(t, w, "show-all")
	if len(g.ids) != 2 {
		t.Fatal("show all", g.ids)
	}

	a := newAlbum(1)
	w, _ = open4(t, a, a, newGrid(testDay), 900, 600)
	a.dayHold = make(chan struct{})
	since := time.Now()
	if strings.Contains(shown(w), "loading…") {
		t.Fatal("loading is said at once")
	}
	until(t, w, func() bool { return strings.Contains(shown(w), "loading…") })
	if time.Since(since) < slow/2 {
		t.Fatal("too early", time.Since(since))
	}
	close(a.dayHold)
	until(t, w, func() bool { return strings.Contains(shown(w), "DSC_0001") })
}

// inSight reports whether the tile of capture n is wholly in the list.
func inSight(w *gui.Window, g *grid, n int) bool {
	at := func(name string) []gui.Shape {
		return shapes(w, func(s *gui.Shape) bool { return s.ID == name })
	}
	list, tile := at(g.listID), at("tile"+strconv.Itoa(n))
	return len(list) == 1 && len(tile) == 1 && tile[0].Y >= list[0].Y-1 && tile[0].Y+tile[0].Height <= list[0].Y+list[0].Height+1
}

// badgeOf is the text of a badge, and whether it is filled.
func badgeOf(w *gui.Window, name string) (sign string, filled bool) {
	for _, b := range shapes(w, func(s *gui.Shape) bool { return s.ID == name }) {
		inside := func(s *gui.Shape) bool {
			return s.TC != nil && s.X >= b.X && s.Y >= b.Y && s.X < b.X+b.Width && s.Y < b.Y+b.Height
		}
		sign, filled = shapes(w, inside)[0].TC.Text, b.Color != gui.ColorTransparent
	}
	return sign, filled
}

// heldPage draws frames until a page of captures waits at the gate.
func heldPage(t *testing.T, w *gui.Window, gate chan gated) (got gated) {
	t.Helper()
	until(t, w, func() bool {
		select {
		case got = <-gate:
			return true
		default:
			return false
		}
	})
	return got
}

// findAll is a find with n captures, filtered by the button, with its first page.
func findAll(t *testing.T, n int, filter string) (*album, *gui.Window, *state, *grid) {
	t.Helper()
	a := newAlbum(n)
	w, s, g := loaded(t, a, newFind())
	if filter != "" {
		click(t, w, "filter-"+filter)
		until(t, w, func() bool { return g.since.IsZero() && len(g.ids) > 0 && s.why(g.ids[0]) == "" })
	}
	return a, w, s, g
}

func TestReloadKeepsWhatWasRated(t *testing.T) {
	_, w, s, g := findAll(t, 5, "unrated")
	typeKeys(w, gui.KeyN, gui.Key2, gui.Key2, gui.Key2, gui.Key2, gui.Key2, gui.KeyEnter)
	until(t, w, func() bool { return len(s.edits) == 0 })
	press(w, gui.KeyR)
	idle(w)
	if i, _ := g.selected(); len(g.ids) != 5 || i != idAlbum(5) {
		t.Fatal("a reload drops what was rated", len(g.ids), i)
	}

	_, w, _, g = findAll(t, 1200, "")
	for n := len(g.ids); g.more; n = len(g.ids) {
		click(t, w, "more")
		until(t, w, func() bool { return len(g.ids) > n && g.since.IsZero() })
	}
	press(w, gui.KeyR)
	until(t, w, func() bool { return g.since.IsZero() })
	idle(w)
	if len(g.ids) != 1200 || g.ids[1199] != idAlbum(1200) {
		t.Fatal("a reload cuts the list", len(g.ids))
	}
}

func TestSavedWhilePageIsRead(t *testing.T) {
	a, w, s, g := findAll(t, 450, "unrated")
	a.gate = make(chan gated)
	typeKeys(w, gui.KeyEnd, gui.KeyL)
	held := heldPage(t, w, a.gate)
	typeKeys(w, gui.KeyHome, gui.Key2, gui.KeyL, gui.Key2, gui.KeyL, gui.Key2)
	until(t, w, func() bool { return len(s.edits) == 0 })
	a.gate = nil
	close(held.release)
	until(t, w, func() bool { return len(g.ids) > 200 })
	for n := 201; n <= 203; n++ {
		if !slices.Contains(g.ids, idAlbum(n)) {
			t.Fatal("skipped", n)
		}
	}
}

func TestNextWaitsForThePage(t *testing.T) {
	a, w, s, g := findAll(t, 250, "")
	typeKeys(w, gui.KeyN, gui.KeyEnd)
	a.gate = make(chan gated)
	press(w, gui.Key2)
	held := heldPage(t, w, a.gate)
	press(w, gui.Key0) // meant for the next one, which is not there yet
	idle(w)
	if got := a.calls("rate"); !slices.Equal(got, []string{"rate DSC_0200 2"}) || s.message != notThere {
		t.Fatal(got, s.message)
	}
	a.gate = nil
	close(held.release)
	until(t, w, func() bool { return g.at == 200 })
	if s.message != "" {
		t.Fatal("still says", s.message)
	}

	// A reload in between does not forget the page.
	_, w, s, g = findAll(t, 250, "")
	typeKeys(w, gui.KeyN, gui.KeyEnd)
	a = s.Source.(*album)
	a.hold = make(chan struct{})
	typeKeys(w, gui.Key2, gui.KeyR)
	until(t, w, func() bool { return g.since.IsZero() })
	close(a.hold)
	until(t, w, func() bool { return g.at == 200 })
}

// While the selection is on its way past the last loaded capture, the one that is drawn as
// selected is not the one that is meant: no key or button changes it, also after a failure.
func TestNothingIsEditedWhileNextIsAway(t *testing.T) {
	a := newAlbum(250)
	a.captures[199].Tags = []string{"fog"}
	w, s, g := loaded(t, a, newFind())
	typeKeys(w, gui.KeyN, gui.KeyEnd)
	a.gate = make(chan gated)
	press(w, gui.Key2)
	held := heldPage(t, w, a.gate)
	untouched := func() {
		t.Helper()
		for _, try := range []func(){
			func() { press(w, gui.Key0) },
			func() { press(w, gui.KeyT) },
			func() { click(t, w, "rate1") },
			func() { click(t, w, "untag fog") },
			func() {
				w.SetFocus(w.ResolveID(fieldPrefix + "tag")[0])
				if err := w.TestType(w.FocusID(), "x"); err != nil {
					t.Fatal(err)
				}
				press(w, gui.KeyEnter)
				w.ClearFocus()
			},
		} {
			s.message = ""
			try()
			idle(w)
			if s.message != notThere || w.FocusID() != "" {
				t.Fatal("not said, or the field is entered:", s.message, w.FocusID())
			}
		}
		if got := append(a.calls("rate"), a.calls("tag DSC")...); !slices.Equal(got, []string{"rate DSC_0200 2"}) {
			t.Fatal("changed", got)
		}
	}
	untouched()

	a.gate, a.dayErr = nil, errors.New("no page")
	close(held.release)
	until(t, w, func() bool { return s.message == "no page" })
	untouched()

	a.dayErr = nil
	click(t, w, "more")
	until(t, w, func() bool { return g.at == 200 })
	if s.message != "" {
		t.Fatal("still says", s.message)
	}

	// After a failure the user may also pick a loaded capture, and change that one.
	a, w, s, g = findAll(t, 250, "")
	typeKeys(w, gui.KeyEnd)
	a.dayErr = errors.New("no page")
	press(w, gui.KeyL)
	until(t, w, func() bool { return s.message == "no page" })
	typeKeys(w, gui.KeyH, gui.Key1)
	until(t, w, func() bool { return slices.Equal(a.calls("rate"), []string{"rate DSC_0199 1"}) })
}

func TestDraftBelongsToItsCapture(t *testing.T) {
	a := newAlbum(3)
	w, s, g := loaded(t, a, newGrid(testDay))
	press(w, gui.KeyT)
	if err := w.TestType(w.FocusID(), "fog"); err != nil {
		t.Fatal(err)
	}
	reload := func() {
		s.gen++
		w.InvalidateLayout()
		idle(w)
		until(t, w, func() bool { return g.since.IsZero() })
		idle(w)
	}
	reload()
	if g.tags.typed != "fog" || !strings.HasSuffix(w.FocusID(), fieldPrefix+"tag") {
		t.Fatal("a reload that keeps the capture drops the draft", g.tags.typed, w.FocusID())
	}
	a.captures = a.captures[1:]
	reload()
	if i, _ := g.selected(); i != idAlbum(2) || g.tags.typed != "" || w.FocusID() != "" {
		t.Fatal("the draft goes to another capture", i, g.tags.typed, w.FocusID())
	}
}

func TestHeaderNamesTheCaptureInFront(t *testing.T) {
	w, s, _ := loaded(t, newAlbum(3), newGrid(testDay))
	typeKeys(w, gui.KeyL, gui.KeyEnter, gui.KeyF)
	found := s.screens[len(s.screens)-1].(*grid)
	until(t, w, func() bool { _, ok := found.selected(); return ok && found.since.IsZero() })
	press(w, gui.KeyEnter)
	s0 := "fake / "
	header := func() gui.Shape {
		t.Helper()
		w.FrameFn()
		found := shapes(w, func(s *gui.Shape) bool { return s.TC != nil && strings.HasPrefix(s.TC.Text, s0) })
		if len(found) != 1 {
			t.Fatal("no header that begins with", s0)
		}
		return found[0]
	}
	if got := header().TC.Text; !strings.HasSuffix(got, " / DSC_0001 · 1 of 3") || strings.Contains(got, "DSC_0002") {
		t.Fatal(got)
	}
	s.screens[0] = titled{s.screens[0], strings.Repeat("a long name ", 20)}
	w.InvalidateLayout()
	s0 = "a long name"
	if got := header(); !strings.HasSuffix(got.TC.Text, "… / DSC_0001 · 1 of 3") || got.X+got.Width > 900 {
		t.Fatal("the capture in front has no room", got.TC.Text, got.Width)
	}
}

func TestMoreAndReloadDoNotJump(t *testing.T) {
	_, w, _, g := findAll(t, 250, "")
	press(w, gui.KeyEnd)
	click(t, w, "more")
	until(t, w, func() bool { return len(g.ids) == 250 })
	if g.at != 199 {
		t.Fatal("the button moves the selection", g.at)
	}

	_, w, _, g = findAll(t, 250, "")
	offset := func() float32 { idle(w); return w.ScrollVerticalOffset(g.listID) }
	if err := w.TestScroll(w.ResolveID(g.listID)[0], 0, -100); err != nil {
		t.Fatal(err)
	}
	at := offset()
	click(t, w, "more")
	until(t, w, func() bool { return len(g.ids) == 250 })
	if got := offset(); at == 0 || got != at {
		t.Fatal("more scrolls", at, got)
	}
	press(w, gui.KeyR)
	if got := offset(); got != at {
		t.Fatal("r scrolls", at, got)
	}
}

func TestSelectionStaysInSight(t *testing.T) {
	_, w, _, g := findAll(t, 200, "")
	for range 180 {
		press(w, gui.KeyL)
	}
	w.EventFn(&gui.Event{Type: gui.EventResized, WindowWidth: 1600, WindowHeight: 600})
	w.InvalidateLayout()
	idle(w)
	if !inSight(w, g, 180) {
		t.Fatal("resizing loses the selection")
	}

	_, w, _, g = findAll(t, 200, "")
	height := func(h int) {
		w.EventFn(&gui.Event{Type: gui.EventResized, WindowWidth: 900, WindowHeight: h})
		w.InvalidateLayout()
		idle(w)
	}
	height(1000)
	typeKeys(w, gui.KeyDown, gui.KeyDown, gui.KeyDown)
	idle(w)
	if !inSight(w, g, g.at) { // its layout also uses up what the key asked of the list
		t.Fatal("not in sight before", g.at)
	}
	height(490)
	if !inSight(w, g, g.at) {
		t.Fatal("a lower window hides the selection", g.at)
	}

	a := newAlbum(6)
	for n := range 25 {
		a.problems = append(a.problems, fmt.Sprint("problem ", n))
	}
	w, _, g = loaded(t, a, newGrid(testDay))
	for n, key := range []gui.KeyCode{gui.KeyHome, gui.KeyL} {
		press(w, key)
		idle(w)
		if !inSight(w, g, n) {
			t.Fatal("the problems push the tiles out of the window", n)
		}
	}
}

// A field filters when it is left, which can be just before the click on a tile arrives:
// the tile that was pressed counts, not its old place in the list.
func TestClickOnAFilteredList(t *testing.T) {
	a := newAlbum(6)
	for _, n := range []int{1, 3, 5} {
		a.captures[n].Tags = []string{"x"}
	}
	w, s, g := loaded(t, a, newGrid(testDay))
	idle(w)
	tile := shapes(w, func(s *gui.Shape) bool { return s.ID == "tile1" })[0]
	g.query.Tag = "x"
	g.filter(s, nil) // no frame: the old tiles are still there
	w.EventFn(&gui.Event{Type: gui.EventMouseDown, MouseX: tile.X + 9, MouseY: tile.Y + 9})
	if i, _ := g.selected(); len(g.ids) != 3 || i != idAlbum(2) {
		t.Fatal("the click selects", i, len(g.ids))
	}
}

func TestCollectionMenuKeepsKeys(t *testing.T) {
	_, w, s, g := findAll(t, 5, "")
	until(t, w, func() bool { return len(g.collections) > 0 })
	click(t, w, fieldPrefix+"collection")
	typeKeys(w, gui.KeyDown, gui.KeyRight, gui.KeyEscape)
	if len(s.screens) != 2 || g.at != 0 {
		t.Fatal("the menu lets keys through", len(s.screens), g.at)
	}
	typeKeys(w, gui.KeyEscape, gui.KeyRight)
	if w.FocusID() != "" || len(s.screens) != 2 || g.at != 1 {
		t.Fatal("Esc does not leave the menu", w.FocusID(), len(s.screens), g.at)
	}
}

func TestFilterGoesToTheNextMatch(t *testing.T) {
	for _, sc := range []func() screen{func() screen { return newGrid(testDay) }, newFind} {
		a := newAlbum(10)
		for _, n := range []int{2, 5, 8} {
			a.captures[n].Rating = "1"
		}
		w, _, g := loaded(t, a, sc())
		typeKeys(w, gui.KeyL, gui.KeyL, gui.KeyL, gui.KeyL)
		click(t, w, "filter-1")
		until(t, w, func() bool { return len(g.ids) == 3 })
		if i, _ := g.selected(); i != idAlbum(6) {
			t.Fatal("after DSC_0005 comes", i)
		}
	}
}

func TestStaleFindIsDropped(t *testing.T) {
	a, w, s, g := findAll(t, 5, "")
	a.captures[1].Rating, a.captures[2].Rating = "1", "2"
	a.gate = make(chan gated)
	click(t, w, "filter-1")
	old := heldPage(t, w, a.gate)
	click(t, w, "filter-2")
	newest := heldPage(t, w, a.gate)
	close(newest.release)
	until(t, w, func() bool { return len(g.ids) == 1 })
	a.captures[2].Rating = "1" // what the old request saw
	close(old.release)
	idle(w)
	if c, _ := s.capture(idAlbum(3)); !slices.Equal(g.ids, []id{idAlbum(3)}) || c.Rating != "2" {
		t.Fatal("an old answer counts", g.ids, c.Rating)
	}
}

// heldDays lets the test answer each read of a day.
type heldDays struct {
	*fake
	reads chan chan pics.Day
}

func (h heldDays) Day(context.Context, string) (pics.Day, error) {
	answer := make(chan pics.Day)
	h.reads <- answer
	return <-answer, nil
}

func TestOlderDayReadChangesNothing(t *testing.T) {
	f := newFake()
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	h := heldDays{f, make(chan chan pics.Day)}
	s.Source = h
	done := 0
	load := func() chan pics.Day {
		s.loadDay(w, testDay, func(pics.Day, error) { done++ })
		return <-h.reads
	}
	older, newer := load(), load()
	newer <- pics.Day{Path: testDay, ReadOnly: true, Captures: []pics.Capture{{Key: "A", Rating: "2"}}}
	until(t, w, func() bool { return done == 1 })
	older <- pics.Day{Path: testDay, Captures: []pics.Capture{{Key: "A", Rating: "1"}}}
	until(t, w, func() bool { return done == 2 })
	if c, _ := s.capture(idA); c.Rating != "2" || s.why(idA) != "the day is read-only" {
		t.Fatal("the older read counts", c.Rating, s.why(idA))
	}
}

func TestRatingBadges(t *testing.T) {
	a := newAlbum(6)
	a.captures[1].Rating, a.captures[2].Problem = "2", "listed twice"
	w, s, _ := loaded(t, a, newGrid(testDay))
	check := func(n int, sign string, filled bool) {
		t.Helper()
		if got, full := badgeOf(w, "badge"+strconv.Itoa(n)); got != sign || full != filled {
			t.Fatal(n, got, full)
		}
	}
	check(0, "", false) // unrated: nothing
	check(1, "2", true)
	check(2, "!", true)
	if !strings.Contains(shown(w), "unrated\n×") && !strings.Contains(shown(w), "×\nunrated") {
		t.Fatal("an unrated capture has × and says so", shown(w))
	}

	a.hold, a.answers = make(chan struct{}), []error{pics.ErrConflict}
	press(w, gui.Key1)
	check(0, "1", false) // outlined while unsaved
	close(a.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	check(0, "!", true)
	if !strings.Contains(shown(w), "! not saved") {
		t.Fatal("refused is not said")
	}

	a.hold, a.answers = make(chan struct{}), []error{errors.New("broken")}
	press(w, gui.KeyL)
	press(w, gui.Key0)
	a.dayErr = errors.New("unread") // the lost change cannot be read back
	close(a.hold)
	until(t, w, func() bool { return s.paused != nil })
	check(1, "2?", true)
	if !strings.Contains(shown(w), "? not confirmed") {
		t.Fatal("lost is not said")
	}
}

func TestTypedTagDoesNotStay(t *testing.T) {
	w, _, g := loaded(t, newAlbum(3), newGrid(testDay))
	for _, key := range []gui.KeyCode{gui.KeyL, gui.Key2} {
		press(w, gui.KeyT)
		if err := w.TestType(w.FocusID(), "fores"); err != nil {
			t.Fatal(err)
		}
		w.ClearFocus()
		press(w, key)
		if g.tags.typed != "" {
			t.Fatal("typed for another capture or before rating", key, g.tags.typed)
		}
	}
}

func TestLongErrorWraps(t *testing.T) {
	a := newAlbum(1)
	a.dayErr = errors.New(strings.Repeat("ssh failed for a long reason; ", 20))
	w, _ := open4(t, a, a, newGrid(testDay), 900, 600)
	until(t, w, func() bool { return strings.Contains(shown(w), "ssh failed") })
	found := shapes(w, func(s *gui.Shape) bool { return s.TC != nil && strings.HasPrefix(s.TC.Text, "ssh failed") })
	if len(found) != 1 || found[0].Width > 560 || found[0].Height < 40 || found[0].X < 0 {
		t.Fatal("the error is not wrapped", found)
	}
}

func TestCut(t *testing.T) {
	w, _, _ := loaded(t, newAlbum(1), newGrid(testDay))
	style := gui.CurrentTheme().TextStyleDef
	long := strings.Repeat("x", 4000)
	for in, want := range map[string]string{"short": "short", "first\nsecond": "first…"} {
		if got := cut(w, in, style, 500); got != want {
			t.Error(in, got)
		}
	}
	got := cut(w, long, style, 100)
	if w.TextWidth(got, style) > 100 || w.TextWidth("x"+got, style) <= 100 {
		t.Error("not as long as fits", got)
	}
}
