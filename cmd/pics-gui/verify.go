package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
)

// checked is what a verification has reported; findings are all results but "ok".
type checked struct {
	total    int
	file     string
	findings []pics.Check
}

// verifyScreen verifies one path of the library, "" for all of it.
type verifyScreen struct {
	path, incomplete         string // incomplete says why not everything was checked
	started, running, unseen bool
	got                      checked
	sel                      int
}

func newVerify(s *state) screen {
	if sc := current(s); sc != nil {
		return sc
	}
	sc := &verifyScreen{}
	if below, ok := s.screens[len(s.screens)-1].(interface{ verifyPath() string }); ok {
		sc.path = below.verifyPath()
	}
	return sc
}

func (*verifyScreen) title() string { return "verification" }

func (*verifyScreen) help() string {
	return "arrows move · v verify again · Esc back, the work goes on"
}

func (sc *verifyScreen) news() string {
	if sc.unseen {
		return "verification finished: v"
	}
	return ""
}

func (sc *verifyScreen) start(s *state, w *gui.Window) {
	if why := busy(s, sc); why != "" {
		s.say(why)
		return
	}
	*sc = verifyScreen{path: sc.path, started: true, running: true}
	w.ScrollToIndex("verify-lines", 0)
	dial, path := s.dial, sc.path
	runJob(s, w, sc, "verifying", func(_ *job, got checked) { sc.got = got }, func(ctx context.Context, set func(checked)) func() {
		var got checked
		t, hangUp, err := dial()
		if err == nil {
			defer hangUp()
			err = t.Verify(ctx, path, func(c pics.Check) error {
				got.total, got.file = got.total+1, c.Path
				if c.Status != "ok" {
					got.findings = append(got.findings, c)
				}
				set(got)
				return nil
			})
		}
		cancelled := ctx.Err() != nil
		return func() {
			sc.running, sc.unseen = false, true
			if err != nil {
				sc.incomplete = err.Error()
				if cancelled {
					sc.incomplete = "cancelled"
				}
			}
		}
	})
}

func (sc *verifyScreen) view(s *state, w *gui.Window) gui.View {
	if !sc.started {
		sc.start(s, w)
	}
	theme, found := gui.CurrentTheme(), sc.got.findings
	short := func(p string) string { return strings.TrimPrefix(p, sc.path+"/") }
	n := map[string]int{}
	for _, c := range found {
		n[c.Status]++
	}
	counts := fmt.Sprintf("%d checked · %d ok", sc.got.total, sc.got.total-len(found))
	for _, status := range slices.Sorted(maps.Keys(n)) {
		counts += fmt.Sprintf(" · %d %s", n[status], status)
	}
	line, action := dim(short(sc.got.file)), button("verify-cancel", "cancel", func(*gui.Window) { s.job.cancel() })
	if !sc.running {
		sc.unseen = false
		verdict, color := "complete: all files match", theme.ColorError
		switch {
		case sc.incomplete != "":
			verdict = "INCOMPLETE, not everything was checked: " + sc.incomplete
		case sc.got.total == 0:
			verdict = "No files found; is the archive mounted?"
		case len(found) > 0:
			verdict = "complete: " + pics.Count(len(found), "finding")
		default:
			color = theme.ColorSuccess
		}
		style := theme.TextStyleDef
		style.Size, style.Color = 16, color
		line = text(verdict, style)
		action = button("verify-again", "verify again", func(w *gui.Window) { sc.start(s, w) })
	}
	return page(
		bar(clip(label("verify "+cmp.Or(sc.path, "the whole library"))), action),
		bar(clip(label(counts))),
		tall(34, clip(line)),
		list("verify-lines", len(found), func(i int) gui.View {
			c := found[i]
			finding := fmt.Sprintf("%-10s  %s", c.Status, short(c.Path))
			if c.Text != "" {
				finding += ": " + c.Text
			}
			return listRow(i == sc.sel, 0, nil, colored(finding, theme.ColorError))
		}),
	)
}

func (sc *verifyScreen) key(s *state, w *gui.Window, e *gui.Event) bool {
	switch {
	case e.Modifiers&chords != 0:
		return false
	case e.KeyCode == gui.KeyV:
		sc.start(s, w)
		return true
	}
	return move(w, "verify-lines", e, &sc.sel, len(sc.got.findings))
}
