package main

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const (
	panelWidth = 250
	panelText  = panelWidth - 24 // room for one line, beside the scrollbar
)

// copyDir is where "save a copy" writes.
var copyDir = func() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads")
}()

// tagField is the state of the "add tag" field.
type tagField struct {
	of    id // the capture that is selected, to which the draft belongs
	typed string
	pick  int // the chosen suggestion, counted from 1; 0 is none
	names []string
	gen   int // of the session when names were read
}

func (t *tagField) clear() { t.typed, t.pick = "", 0 }

// panel shows the selected capture and changes it.
func (g *grid) panel(s *state, w *gui.Window) gui.View {
	theme := gui.CurrentTheme()
	line := func(t string, style gui.TextStyle) gui.View { return text(cut(w, t, style, panelText), style) }
	var content []gui.View
	if i, ok := g.selected(); ok {
		c, m := s.capture(i)
		why := s.why(i)
		var rates []gui.View
		for _, r := range []pics.Rating{"0", "1", "2", pics.Unrated} {
			on := r != pics.Unrated && c.Rating == r // as in the web: × is never pressed
			rates = append(rates, pick("rate"+string(r), cmp.Or(string(r), "×"), on, why != "", func(w *gui.Window) {
				w.ClearFocus()
				g.rate(s, w, r)
			}))
		}
		status, style := why, theme.TextStyleSecondary
		switch {
		case c.Problem != "":
			status = "" // said in full below
		case m == refused:
			status, style = "! not saved", theme.TextStyleError
		case m == lost:
			status, style = "? not confirmed", theme.TextStyleWarning
		case m == unsaved && s.paused != nil:
			status, style = "not saved yet", theme.TextStyleWarning
		case m == unsaved:
			status = "saving…"
		case why == "" && c.Rating == pics.Unrated:
			status = "unrated"
		}
		content = append(content, line(i.key, theme.TextStyleDef))
		if g.find {
			content = append(content, line(i.day, theme.TextStyleSecondary))
		}
		content = append(content, line(kinds(c), theme.TextStyleSecondary), row(rates...), line(cmp.Or(status, " "), style))
		if c.Problem != "" {
			content = append(content, wrapped("Cannot be rated or tagged: "+c.Problem, theme.TextStyleWarning))
		}

		var chips []gui.View
		for _, t := range c.Tags {
			chips = append(chips, pick("untag "+t, cut(w, t, theme.TextStyleDef, panelText-40)+" ×", false, why != "",
				func(w *gui.Window) {
					w.ClearFocus()
					if !g.held(s) {
						s.tag(w, i, nil, []string{t})
					}
				}))
		}
		if len(chips) > 0 {
			content = append(content, gui.Wrap(box(gui.FillFit, gap, chips...)))
		}
		content = append(content, g.tagInput(s, w, i, why != "")...)

		var exif pics.Exif
		for _, f := range c.Files {
			about := pics.Size(f.Size)
			if len(f.Digest) > 4 {
				about += "  " + string(f.Digest[:4]) + "…"
			}
			content = append(content, line(f.Name, theme.TextStyleDef), gui.Row(box(gui.FillFit, 6, line(about, theme.TextStyleSecondary),
				button("copy "+f.Name, "save a copy", func(w *gui.Window) { saveCopy(s, w, i.day, f) }))))
			exif = cmp.Or(exif, f.Exif)
		}
		if !exif.Taken.IsZero() {
			content = append(content, line(exif.Taken.Format("2006-01-02 15:04:05"), theme.TextStyleSecondary))
		}
		if camera := strings.TrimSpace(exif.Make + " " + exif.Model); camera != "" {
			content = append(content, wrapped(camera, theme.TextStyleSecondary))
		}
	}
	next := map[bool]string{false: "off", true: "on"}[s.set.Next]
	content = append(content, line("n  next after rating: "+next, theme.TextStyleSecondary))
	return gui.Column(gui.ContainerCfg{ID: "panel", Sizing: gui.FixedFill, Width: panelWidth, Scrollable: true, ScrollMode: gui.ScrollVerticalOnly,
		ScrollbarCfgX: &gui.ScrollbarCfg{Overflow: gui.ScrollbarHidden}, // else it shows an empty bar
		Color:         theme.ColorPanel, Padding: gui.NewPadding(8, 12, 8, 8), SizeBorder: gui.NoBorder, Spacing: gui.SpacingPx(6),
		Content: content})
}

// suggestions are the tags that the typed text may mean: with "-" those to remove.
func (g *grid) suggestions(s *state, i id) (found []string) {
	c, _ := s.capture(i)
	part, remove := strings.CutPrefix(strings.TrimSpace(g.tags.typed), "-")
	known := slices.Clone(c.Tags)
	if !remove {
		known = slices.Concat(known, g.tags.names)
		for _, other := range g.ids {
			o, _ := s.capture(other)
			known = append(known, o.Tags...)
		}
	}
	slices.Sort(known)
	for _, t := range slices.Compact(known) {
		switch {
		case !strings.Contains(strings.ToLower(t), strings.ToLower(part)):
		case remove:
			found = append(found, "-"+t)
		case !slices.Contains(c.Tags, t):
			found = append(found, t)
		}
	}
	return found[:min(6, len(found))]
}

// tagInput is the field and, while it has the focus, what it suggests.
func (g *grid) tagInput(s *state, w *gui.Window, i id, off bool) []gui.View {
	var found []string
	if strings.HasSuffix(w.FocusID(), fieldPrefix+"tag") {
		if g.tags.gen != s.gen {
			g.tags.gen = s.gen
			fetch(s, w, func(ctx context.Context, src app.Source) ([]pics.TagCount, error) { return src.Tags(ctx) },
				func(all []pics.TagCount, err error) {
					g.tags.names = nil
					for _, t := range all {
						g.tags.names = append(g.tags.names, t.Tag)
					}
				})
		}
		found = g.suggestions(s, i)
	}
	add := func(w *gui.Window, text string) {
		switch name, remove := strings.CutPrefix(strings.TrimSpace(text), "-"); {
		case g.held(s):
			return
		case name == "":
		case remove:
			s.tag(w, i, nil, []string{name})
		default:
			s.tag(w, i, []string{name}, nil)
		}
		g.tags.clear()
	}
	views := []gui.View{gui.Input(gui.InputCfg{ID: fieldPrefix + "tag", Text: g.tags.typed, Placeholder: "add tag (t)",
		Sizing: gui.FillFit, Padding: gui.PadVH(3, 6), Disabled: off,
		OnTextChanged: func(t string, _ gui.EventCtx) { g.tags.typed, g.tags.pick = t, 0 },
		OnEnter: func(c gui.EventCtx) {
			text := g.tags.typed
			if n := g.tags.pick; n > 0 && n <= len(found) {
				text = found[n-1]
			}
			add(c.Window, text)
			c.Consume()
		},
		OnKeyDown: func(c gui.EventCtx) {
			switch key, n := c.Event.KeyCode, len(found); {
			case key == gui.KeyEscape:
				onEsc(g.tags.clear)(c)
			case n == 0:
				return
			case key == gui.KeyDown:
				g.tags.pick = g.tags.pick%n + 1
			case key == gui.KeyUp:
				g.tags.pick = (max(g.tags.pick, 1)+n-2)%n + 1
			case key == gui.KeyTab:
				g.tags.typed, g.tags.pick = found[max(g.tags.pick, 1)-1], 0
				cursorToEnd(c.Window)
			default:
				return
			}
			c.Consume()
		}})}
	for n, t := range found {
		views = append(views, pick("suggest "+t, cut(w, t, gui.CurrentTheme().TextStyleDef, panelText-20),
			g.tags.pick == n+1, false, func(w *gui.Window) { add(w, t) }))
	}
	return views
}

// cursorToEnd presses End in the focused field once the new text is in it: go-gui keeps
// the cursor where it was and has no call that moves it.
func cursorToEnd(w *gui.Window) {
	w.QueueCommand(func(w *gui.Window) { // runs before the field is rebuilt
		w.QueueCommand(func(w *gui.Window) {
			if strings.Contains(w.FocusID(), fieldPrefix) {
				w.EventFn(&gui.Event{Type: gui.EventKeyDown, KeyCode: gui.KeyEnd})
			}
		})
	})
}

// saveCopy copies an original into copyDir and names the new file.
func saveCopy(s *state, w *gui.Window, day string, f pics.File) {
	dir := copyDir
	s.say("saving a copy of " + f.Name + "…")
	fetch(s, w, func(ctx context.Context, src app.Source) (string, error) { return app.SaveCopy(ctx, src, day, f, dir) },
		func(name string, err error) {
			if err != nil {
				s.say("not copied: " + f.Name + ": " + err.Error())
				return
			}
			if home, err := os.UserHomeDir(); err == nil {
				name = strings.Replace(name, home+"/", "~/", 1)
			}
			s.say("saved a copy: " + name)
		})
}
