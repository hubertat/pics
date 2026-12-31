package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
)

const (
	dayMeta = "version = 1\nrole = \"day\"\ndate = 2025-01-21\n"
	// A TIFF with one entry, Make = "Cam".
	tiff = "II*\x00\x08\x00\x00\x00\x01\x00\x0f\x01\x02\x00\x04\x00\x00\x00Cam\x00\x00\x00\x00\x00"
)

var digest = strings.Repeat("0123456789abcdef", 4)

type library struct {
	dir string
	lib *archive.Library
	ix  *index.Index
	app *app.App
}

// newLibrary makes a collection with day 101 (a: JPEG and RAW, b: JPEG, c: two
// JPEGs, so a problem) and day 102 (a: JPEG). files adds to it or replaces.
func newLibrary(t *testing.T, files map[string]string) library {
	t.Helper()
	all := map[string]string{
		".pics":               "version = 1\nrole = \"library\"\n",
		"trip/.pics":          "version = 1\nrole = \"collection\"\ntitle = \"Trip\"\n",
		"trip/101/.pics":      dayMeta + "[ratings]\nc = 1\n",
		"trip/101/a.JPG":      "jpeg a",
		"trip/101/a.ARW":      tiff,
		"trip/101/b.JPG":      "jpeg b",
		"trip/101/c.JPG":      "jpeg c1",
		"trip/101/c.jpeg":     "jpeg c2",
		"trip/101/SHA256SUMS": digest + "  a.JPG\n",
		"trip/102/.pics":      "version = 1\nrole = \"day\"\ndate = 2025-01-22\n",
		"trip/102/a.JPG":      "jpeg of another day",
	}
	maps.Copy(all, files)
	l := library{dir: t.TempDir()}
	tree := fstest.MapFS{}
	for name, data := range all {
		tree[name] = &fstest.MapFile{Data: []byte(data), Mode: 0o644}
	}
	err := os.CopyFS(l.dir, tree)
	if err != nil {
		t.Fatal(err)
	}
	if l.lib, err = archive.Open(l.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.lib.Close() })
	if l.ix, err = index.Open(filepath.Join(t.TempDir(), "index")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.ix.Close() })
	l.app = app.New(l.lib, l.ix)
	if err := l.app.EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l library) meta(t *testing.T, day string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(l.dir, day, ".pics"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var named = map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown}

// send gives one key to the model and returns the command, so that its answer can be held back.
func send(m *model, key string) tea.Cmd {
	msg := tea.KeyPressMsg{Code: named[key]}
	if msg.Code == 0 {
		msg = tea.KeyPressMsg{Code: []rune(key)[0], Text: key}
	}
	_, cmd := m.Update(msg)
	return cmd
}

func deliver(m *model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	run(m, cmd)
}

func run(m *model, cmd tea.Cmd) {
	if cmd != nil {
		deliver(m, cmd())
	}
}

// press sends named keys, or types text, and delivers every answer.
func press(m *model, keys ...string) {
	for _, k := range keys {
		if named[k] != 0 {
			run(m, send(m, k))
			continue
		}
		for _, r := range k {
			run(m, send(m, string(r)))
		}
	}
}

func start(a *app.App, width, height int, keys ...string) *model {
	m := newModel(context.Background(), a)
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	run(m, m.Init())
	press(m, keys...)
	return m
}

func text(m *model) string { return ansi.Strip(m.View().Content) }

func last(m *model) string {
	lines := strings.Split(text(m), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// expect checks that the screen has a line containing each of want, with runs of spaces as one.
func expect(t *testing.T, m *model, want ...string) {
	t.Helper()
	var lines []string
	for line := range strings.SplitSeq(text(m), "\n") {
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	for _, w := range want {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, w) }) {
			t.Errorf("no %q on the screen:\n%s", w, text(m))
		}
	}
}

func absent(t *testing.T, m *model, not ...string) {
	t.Helper()
	for _, s := range not {
		if strings.Contains(text(m), s) {
			t.Errorf("%q is on the screen:\n%s", s, text(m))
		}
	}
}

func TestNavigation(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24)
	expect(t, m, "Collections", "> trip 2025-01-21…2025-01-22 2 days 4 captures 3 unrated Trip")
	press(m, "enter", "j")
	expect(t, m, "> 2025-01-22 102 1 captures 1 unrated", "2025-01-21 101 3 captures 2 unrated")
	press(m, "enter")
	expect(t, m, "trip / 102", "> a JPG -")
	press(m, "esc")
	expect(t, m, "> 2025-01-22") // the cursor is on the day that was open
	press(m, "k", "enter", "esc", "esc")
	expect(t, m, "Collections", "> trip")
	for _, key := range []string{"esc", "q"} {
		if cmd := send(m, key); cmd == nil || cmd() != (tea.QuitMsg{}) {
			t.Errorf("%s did not quit", key)
		}
	}
	for _, typing := range []string{"/", "t"} {
		m = start(l.app, 80, 24, "enter", "enter", typing)
		_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if cmd == nil || cmd() != (tea.QuitMsg{}) {
			t.Errorf("ctrl+c after %s did not quit", typing)
		}
	}
}

func TestRateAndTag(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24, "enter", "enter")
	for _, step := range []struct {
		keys      []string
		meta, row string
	}{
		{[]string{"2"}, "a = 2", "> a JPG+RAW 2"},
		{[]string{"x"}, "c = 1", "> a JPG+RAW -"},
		{[]string{"t", "forest", "enter"}, `"forest"`, "> a JPG+RAW - forest"},
		{[]string{"t", "-forest", "enter"}, "c = 1", "> a JPG+RAW -"},
	} {
		press(m, step.keys...)
		meta := l.meta(t, "trip/101")
		if !strings.Contains(meta, step.meta) || strings.Contains(meta, "a = 2") != (step.meta == "a = 2") ||
			strings.Contains(meta, "forest") != (step.meta == `"forest"`) {
			t.Errorf("after %q: .pics = %q", step.keys, meta)
		}
		expect(t, m, step.row)
		if last(m) != "saved" {
			t.Errorf("after %q: last line %q", step.keys, last(m))
		}
	}
}

func TestFilter(t *testing.T) {
	l := newLibrary(t, map[string]string{"trip/101/.pics": dayMeta + "[tags]\nb = [\"Żółw\"]\n"})
	m := start(l.app, 80, 24, "enter", "enter", "/", "1")
	if last(m) != "/1" || strings.Contains(l.meta(t, "trip/101"), "[ratings]") {
		t.Errorf("a digit in the filter: last line %q, .pics %q", last(m), l.meta(t, "trip/101"))
	}
	press(m, "esc", "/", "żÓł", "enter")
	expect(t, m, "trip / 101 /żÓł", "> b JPG - Żółw")
	absent(t, m, "JPG+RAW")
	press(m, "esc")
	expect(t, m, "trip / 101", "a JPG+RAW", "> b JPG")
	press(m, "/", "no such", "esc")
	expect(t, m, "> b JPG")
	press(m, "esc")
	expect(t, m, "> 2025-01-21")
}

func TestCursorStays(t *testing.T) {
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("trip/101/K%03d.JPG", i)] = "x"
	}
	l := newLibrary(t, files)
	m := start(l.app, 80, 10, "enter", "enter", "/", "K0", "enter", "pgdown", "pgdown")
	expect(t, m, "> K016")
	press(m, "2")
	expect(t, m, "> K016 JPG 2")
	// A reload that brings a capture above the cursor.
	if err := os.WriteFile(filepath.Join(l.dir, "trip/101/K000a.JPG"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	press(m, "r")
	expect(t, m, "> K016 JPG 2")
	press(m, "esc")
	expect(t, m, "> K016 JPG 2")
	press(m, "pgup", "k", "j", "j")
	expect(t, m, "> K009")
	press(m, "G")
	expect(t, m, "> c")
	press(m, "g")
	expect(t, m, "> K000")
}

func TestFailedSave(t *testing.T) {
	l := newLibrary(t, map[string]string{"trip/101/.pics": dayMeta + "[ratings]\na = 1\n"})
	m := start(l.app, 80, 24, "enter", "enter")
	day := filepath.Join(l.dir, "trip/101")
	if err := os.Chmod(day, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(day, 0o755) })
	press(m, "2")
	expect(t, m, "> a JPG+RAW 1")
	if s := last(m); !strings.HasPrefix(s, "a rating 2: ") || !strings.HasSuffix(s, "permission denied") {
		t.Errorf("last line %q", s)
	}
}

// failingIndex is a real index whose writes fail.
type failingIndex struct{ app.Index }

func (failingIndex) PutDay(context.Context, pics.Collection, pics.Day) error {
	return errors.New("index is broken")
}

func TestIndexFailure(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(app.New(l.lib, failingIndex{l.ix}), 80, 24, "enter", "enter", "2")
	warning := "a rating 2 saved, index not updated: index is broken"
	expect(t, m, "> a JPG+RAW 2", warning)
	// Saved, but not read back: the answer has no capture.
	msg := send(m, "x")().(savedMsg)
	msg.capture = pics.Capture{}
	deliver(m, msg)
	expect(t, m, "> a JPG+RAW -", "a rating - saved, index not updated")
}

func TestAnswerOfAnotherDay(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24, "enter", "enter")
	save := send(m, "2")
	press(m, "esc", "j")
	enter := send(m, "enter")
	msg := save().(savedMsg)
	_, reload := m.Update(msg) // while the other day is loading
	absent(t, m, "JPG+RAW", "saved")
	run(m, enter)
	run(m, reload)
	deliver(m, msg) // and once it is loaded
	expect(t, m, "trip / 102", "> a JPG -")
	absent(t, m, "saved")
	msg.seq, msg.err = msg.seq+1, errors.New("two\nlines")
	deliver(m, msg)
	if last(m) != "trip/101/a rating 2: two lines" || strings.Count(text(m), "\n") != 23 {
		t.Errorf("screen:\n%s", text(m))
	}
}

func TestSavesKeepTheirOrder(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24, "enter", "enter")
	first, second := send(m, "2"), send(m, "0")
	answer := make(chan tea.Msg)
	go func() { answer <- second() }()
	select {
	case <-answer:
		t.Fatal("the second change did not wait for the first")
	case <-time.After(100 * time.Millisecond):
	}
	older := first()
	deliver(m, <-answer)
	deliver(m, older) // the answers arrive the other way round
	expect(t, m, "> a JPG+RAW 0")
	if meta := l.meta(t, "trip/101"); !strings.Contains(meta, "a = 0") {
		t.Errorf(".pics = %q", meta)
	}
}

func TestStaleLoads(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24, "enter", "enter")
	old := send(m, "r")().(dayMsg)
	if _, err := l.app.SetRating(context.Background(), "trip/101", "a", "2"); err != nil {
		t.Fatal(err)
	}
	newer := send(m, "r")
	old.err = errors.New("late failure")
	deliver(m, old)
	if last(m) != "loading…" {
		t.Errorf("a late error: last line %q", last(m))
	}
	run(m, newer)
	old.err = nil
	deliver(m, old)
	expect(t, m, "> a JPG+RAW 2")

	// A save answers while a load that read the old rating is under way.
	before := send(m, "r")()
	press(m, "0")
	deliver(m, before)
	expect(t, m, "> a JPG+RAW 0")

	// Answers for a day and a list that have been left.
	press(m, "esc")
	day101 := send(m, "enter")
	press(m, "esc", "j", "enter")
	run(m, day101)
	expect(t, m, "trip / 102", "> a JPG -")
	absent(t, m, "JPG+RAW")
	press(m, "esc", "esc")
	daysList := send(m, "enter")
	press(m, "esc")
	run(m, daysList)
	expect(t, m, "Collections", "> trip")
	absent(t, m, "2025-01-21 101")
}

func TestFailedLoad(t *testing.T) {
	l := newLibrary(t, nil)
	m := start(l.app, 80, 24, "enter", "enter", "esc")
	if err := os.RemoveAll(filepath.Join(l.dir, "trip/101")); err != nil {
		t.Fatal(err)
	}
	press(m, "enter")
	expect(t, m, "trip / 101", "not found")
	absent(t, m, "captures", "JPG")
	l.ix.Close()
	press(m, "esc")
	expect(t, m, "> 2025-01-21", "database is closed")
	absent(t, m, "JPG")
}

func TestTagCompletion(t *testing.T) {
	l := newLibrary(t, map[string]string{
		"trip/101/.pics": dayMeta + "[tags]\nb = [\"kot\"]\n",
		"trip/102/.pics": "version = 1\nrole = \"day\"\n[tags]\na = [\"żółw\"]\n",
	})
	m := start(l.app, 80, 24, "enter", "enter", "t", "Ż", "tab")
	if last(m) != "tag: żółw" {
		t.Errorf("completed: %q", last(m))
	}
	press(m, "enter")
	expect(t, m, "> a JPG+RAW - żółw")
	press(m, "t", "ż")
	deliver(m, tea.PasteMsg{Content: "aba"})
	press(m, "tab")
	if last(m) != "tag: żaba" {
		t.Errorf("completed a paste: %q", last(m))
	}
	press(m, "esc")
	press(m, "t", "-k", "tab") // b's tag is not offered for removal from a
	if got := strings.TrimSpace(last(m)); got != "tag: -k" {
		t.Errorf("completed: %q", got)
	}
	press(m, "esc", "t", "-", "tab", "enter")
	if meta := l.meta(t, "trip/101"); strings.Contains(meta, "żółw") || !strings.Contains(meta, "kot") {
		t.Errorf(".pics = %q", meta)
	}
	// Tags that arrive after the input was left do not complete the filter.
	old := send(m, "t")().(tagsMsg)
	tags := send(m, "esc")
	run(m, tags)
	tags = send(m, "t")
	old.err = errors.New("late failure")
	deliver(m, old)
	press(m, "esc", "/", "ko")
	run(m, tags)
	if last(m) != "/ko" {
		t.Errorf("filter line %q", last(m))
	}
	press(m, "esc")
	absent(t, m, "late failure")
}

func TestDetails(t *testing.T) {
	l := newLibrary(t, map[string]string{"trip/101/.pics": dayMeta + "[ratings]\nzz = 1\n"})
	m := start(l.app, 140, 40, "enter", "enter")
	expect(t, m, "> a JPG+RAW - a", "day problem: rating for \"zz\": no such capture",
		"a.JPG 6 B", digest, "a.ARW 26 B", "no digest", "Cam")
	press(m, "G")
	expect(t, m, "problem: more than one JPEG")
	m = start(l.app, 80, 24, "enter", "enter")
	expect(t, m, "a.JPG", "0123456789abcdef01234567…")
	absent(t, m, digest)
	press(m, "tab")
	expect(t, m, digest)

	// Narrow: the list has the whole height, the details come with Tab.
	m = start(l.app, 60, 20, "enter", "enter")
	absent(t, m, "a.JPG", "0123")
	press(m, "tab")
	expect(t, m, "a.JPG 6 B", "a.ARW", "0123456789abcdef", "day problem")
	absent(t, m, "JPG+RAW")
	press(m, "tab")
	expect(t, m, "> a JPG+RAW")
}

func TestSize(t *testing.T) {
	long := "K" + strings.Repeat("long", 30)
	files := map[string]string{
		"trip/.pics": "version = 1\nrole = \"collection\"\ntitle = \"\"\"Wyprawa\nnad\tŁebę " + strings.Repeat("風景", 40) + "\"\"\"\n",
		"trip/101/.pics": dayMeta + "title = \"\"\"a\nb\"\"\"\n[ratings]\n\"KŻółć\" = 2\n\"K風景\" = 2\n" +
			"[tags]\n\"KŻółć\" = [\"łąka\"]\n\"K風景\" = [\"las\"]\n" + long + " = [\"tag1\", \"" + strings.Repeat("ź", 50) + "\"]\n",
		"trip/101/KŻółć.JPG":        "x",
		"trip/101/K風景.JPG":          "x",
		"trip/101/" + long + ".JPG": "x",
	}
	for i := range 297 {
		files[fmt.Sprintf("trip/101/K%03d.JPG", i)] = "x"
	}
	l := newLibrary(t, files)
	screens := map[string][]string{
		"collections": nil,
		"days":        {"enter"},
		"captures":    {"enter", "enter", "G", "k", "k", "k"},
		"details":     {"enter", "enter", "tab"},
		"filter":      {"enter", "enter", "/", strings.Repeat("長", 80)},
		"tag":         {"enter", "enter", "t", strings.Repeat("長", 80)},
		"error":       {"enter", "enter", "t", strings.Repeat("長,", 80), "enter"},
	}
	for _, size := range [][2]int{{40, 10}, {60, 20}, {71, 12}, {72, 12}, {80, 24}, {140, 40}} {
		for name, keys := range screens {
			m := start(l.app, size[0], size[1], keys...)
			lines := strings.Split(text(m), "\n")
			if len(lines) != size[1] {
				t.Errorf("%s %v: %d lines", name, size, len(lines))
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size[0] || strings.ContainsAny(line, "\t\r") {
					t.Errorf("%s %v: line %q", name, size, line)
				}
			}
			if name == "captures" {
				expect(t, m, "> K風景")
			}
		}
	}

	// Wide characters align, and a long key gives way to the rating and the tags.
	m := start(l.app, 60, 310, "enter", "enter")
	column := map[int]bool{}
	for line := range strings.SplitSeq(text(m), "\n") {
		if before, _, ok := strings.Cut(line, "JPG"); ok {
			column[ansi.StringWidth(before)] = true
		}
	}
	if len(column) != 1 {
		t.Errorf("the kind column is at cells %v", column)
	}
	expect(t, m, "KŻółć JPG 2 łąka", "K風景 JPG 2 las", "… JPG - tag1,źź")
}
