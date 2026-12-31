package main

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"unicode/utf8"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// startScreen is the first screen: a server or a library folder to open.
type startScreen struct {
	server  string // kept when a try fails
	loading string // what a try under way shows
	err     error  // of the last try
	shown   bool   // the field has the server of last time and the focus
}

func (*startScreen) title() string { return "" }

func (*startScreen) help() string { return "Enter connect · Esc stop" }

// key takes Esc, which gives up a connect under way; the other keys are for the frame.
func (st *startScreen) key(s *state, _ *gui.Window, e *gui.Event) bool {
	if e.KeyCode != gui.KeyEscape {
		return false
	}
	s.abort()
	return true
}

func (st *startScreen) view(s *state, w *gui.Window) gui.View {
	if !st.shown {
		st.shown, st.server = true, cmp.Or(st.server, s.set.Server)
		focusLater(w, "server")
		cursorToEnd(w)
	}
	connect := func(w *gui.Window) { st.try(s, w, settings{Server: st.server}) }
	input := gui.Input(gui.InputCfg{ID: fieldPrefix + "server", Text: st.server, Placeholder: "server", Width: 280,
		OnTextChanged: func(text string, _ gui.EventCtx) { st.server = text },
		OnEnter:       func(c gui.EventCtx) { connect(c.Window); c.Consume() },
		OnKeyDown:     func(c gui.EventCtx) { c.Event.IsHandled = st.key(s, c.Window, c.Event) }})
	folder := func(w *gui.Window) {
		w.NativeFolderDialog(gui.NativeFolderDialogCfg{Title: "Open a library folder", OnDone: func(r gui.NativeDialogResult, w *gui.Window) {
			if p := r.PathStrings(); len(p) > 0 {
				st.try(s, w, settings{Dir: p[0]})
			}
		}})
	}
	theme := gui.CurrentTheme()
	big, style, said := theme.TextStyleDef, theme.TextStyleDef, ""
	big.Size = 2 * style.Size
	if s.opening != nil {
		said = st.loading
	}
	if st.err != nil {
		style, said = theme.TextStyleError, st.err.Error()
	}
	return centred(
		text("pics", big),
		dim("Browse an archive on a server, over ssh:"),
		gui.Row(box(gui.FitFit, 10, input, button("connect", "connect", connect))),
		dim("Or open a folder with a library on this Mac:"),
		button("folder", "open a library folder…", folder),
		paragraph(said, style))
}

// try opens from; success shows the collections, failure the error with the input kept.
func (st *startScreen) try(s *state, w *gui.Window, from settings) {
	if from == (settings{}) {
		return
	}
	st.err, st.loading = nil, "connecting to "+from.Server+"…"
	if from.Dir != "" {
		st.loading = "building the index…"
	}
	s.connect(w, from, func(err error) {
		st.loading, st.err = "", err
		if err == nil {
			st.shown = false
			s.push(w, newCollections())
		}
	})
}

// rowList is a screen with one row per collection or day. The screen owns the selection,
// which stays on the same path when the rows are read again.
type rowList[T any] struct {
	reading
	heading, empty, id string
	scope              string // what v verifies: "" is the library
	read               func(context.Context, app.Source) ([]T, error)
	pathOf             func(T) string
	cells              func(T) []string
	counts             [2]int // the first cell that is a count, and the one after the last
	enter              func(T) screen

	items      []T
	sel        int // index of the selected row
	gen, saves int // of the session at the last read
	clicks     clicks
}

func newCollections() screen {
	return &rowList[pics.CollectionInfo]{heading: "pics", id: "collections", counts: [2]int{2, 5},
		empty:  "No collections yet. Press i to import a card.",
		read:   func(ctx context.Context, src app.Source) ([]pics.CollectionInfo, error) { return src.Collections(ctx) },
		pathOf: func(c pics.CollectionInfo) string { return c.Path },
		cells: func(c pics.CollectionInfo) []string {
			dates := c.First
			if dates != "" && c.Last != c.First {
				dates += " – " + c.Last
			}
			return []string{cmp.Or(c.Title, c.Path), dates, pics.Count(c.Days, "day"),
				pics.Count(c.Captures, "capture"), fmt.Sprintf("%d unrated", c.Unrated)}
		},
		enter: func(c pics.CollectionInfo) screen { return newDays(c) }}
}

func newDays(c pics.CollectionInfo) screen {
	return &rowList[pics.DayInfo]{heading: cmp.Or(c.Title, c.Path), id: "days", scope: c.Path, counts: [2]int{3, 5},
		empty:  "No days yet. Press i to import a card.",
		read:   func(ctx context.Context, src app.Source) ([]pics.DayInfo, error) { return src.Days(ctx, c.Path) },
		pathOf: func(d pics.DayInfo) string { return d.Path },
		cells: func(d pics.DayInfo) []string {
			problems := ""
			if n := len(d.Problems); n > 0 {
				problems = "! " + pics.Count(n, "problem")
			}
			return []string{d.Date, path.Base(d.Path), d.Title, pics.Count(d.Captures, "capture"),
				fmt.Sprintf("%d unrated", d.Unrated), problems}
		},
		enter: func(d pics.DayInfo) screen { return newGrid(d.Path) }}
}

func (l *rowList[T]) title() string { return l.heading }

func (l *rowList[T]) verifyPath() string { return l.scope }

func (*rowList[T]) help() string {
	return "arrows move · Enter open · Esc back · f find · i import · v verify · r reload"
}

func (l *rowList[T]) view(s *state, w *gui.Window) gui.View {
	// Saved ratings change the counts: read again once no change waits.
	if l.gen != s.gen || l.saves != s.saves && len(s.edits) == 0 {
		l.load(s, w)
	}
	if l.err != nil || len(l.items) == 0 {
		return centred(l.noted(l.empty))
	}
	cells := make([][]string, len(l.items))
	for i, it := range l.items {
		cells[i] = l.cells(it)
	}
	align(cells, l.counts)
	return list(l.id, len(l.items), func(i int) gui.View {
		content := []gui.View{label(cells[i][0])}
		for _, c := range cells[i][1:] {
			content = append(content, dim(c))
		}
		return listRow(i == l.sel, 0, func(c gui.EventCtx) {
			double := l.clicks.double(c.Window, i)
			l.sel = i
			if double {
				l.open(s, c.Window)
			}
			c.Consume()
		}, content...)
	})
}

// load reads the rows again; the old ones stay until the answer.
func (l *rowList[T]) load(s *state, w *gui.Window) {
	l.gen, l.saves = s.gen, s.saves
	done := l.start(w)
	fetch(s, w, l.read, func(items []T, err error) {
		if done(err) && err == nil {
			l.set(items)
		}
	})
}

// set puts items in place of the rows; the selection stays on its path if that is still there.
func (l *rowList[T]) set(items []T) {
	i := -1
	if l.sel < len(l.items) {
		path := l.pathOf(l.items[l.sel])
		i = slices.IndexFunc(items, func(it T) bool { return l.pathOf(it) == path })
	}
	if i < 0 {
		i = l.sel
	}
	l.items, l.sel = items, max(min(i, len(items)-1), 0)
}

func (l *rowList[T]) open(s *state, w *gui.Window) {
	if l.sel < len(l.items) {
		s.push(w, l.enter(l.items[l.sel]))
	}
}

func (l *rowList[T]) key(s *state, w *gui.Window, e *gui.Event) bool {
	if e.Modifiers&chords != 0 {
		return false
	}
	if move(w, l.id, e, &l.sel, len(l.items)) {
		return true
	}
	switch e.KeyCode {
	case gui.KeyRight, gui.KeyL, gui.KeyEnter, gui.KeyKPEnter:
		l.open(s, w)
	case gui.KeyF:
		s.push(w, newFind())
	default:
		return false
	}
	return true
}

// align pads every cell to the widest cell of its column, the counts on the left side.
func align(rows [][]string, counts [2]int) {
	for i := range rows[0] {
		width := 0
		for _, cells := range rows {
			width = max(width, utf8.RuneCountInString(cells[i]))
		}
		format := "%-*s"
		if i >= counts[0] && i < counts[1] {
			format = "%*s"
		}
		for _, cells := range rows {
			cells[i] = fmt.Sprintf(format, width+1, cells[i])
		}
	}
}
