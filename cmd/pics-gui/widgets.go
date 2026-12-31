package main

import (
	"path"
	"sort"
	"strings"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
)

// The building blocks that the screens share.

const (
	rowHeight   = 28 // of a list
	doubleClick = 400 * time.Millisecond
	slow        = 200 * time.Millisecond                  // before "loading…" shows
	chords      = gui.ModCtrl | gui.ModAlt | gui.ModSuper // keys with these are not commands
)

func text(s string, style gui.TextStyle) gui.View {
	return gui.Text(gui.TextCfg{Text: s, TextStyle: style})
}

func label(s string) gui.View { return text(s, gui.CurrentTheme().TextStyleDef) }

func colored(s string, c gui.Color) gui.View {
	style := gui.CurrentTheme().TextStyleDef
	style.Color = c
	return text(s, style)
}

func dim(s string) gui.View { return colored(s, gui.CurrentTheme().Cfg.ColorTextSecondary) }

// wrapped is a text that takes as many lines as it needs.
func wrapped(s string, style gui.TextStyle) gui.View {
	return gui.Text(gui.TextCfg{Text: s, TextStyle: style, Mode: gui.TextModeWrap})
}

// box is a container without decoration, with its content in the vertical middle.
func box(sizing gui.Sizing, gap float32, content ...gui.View) gui.ContainerCfg {
	return gui.ContainerCfg{Sizing: sizing, VAlign: gui.VAlignMiddle, Padding: gui.NoPadding,
		SizeBorder: gui.NoBorder, Spacing: gui.SpacingPx(gap), Content: content}
}

func row(content ...gui.View) gui.View { return gui.Row(box(gui.FillFit, 10, content...)) }

// tall is a row of a fixed height, so that nothing moves when its content changes.
func tall(height float32, content ...gui.View) gui.View {
	c := box(gui.FillFixed, 10, content...)
	c.Height = height
	return gui.Row(c)
}

func bar(content ...gui.View) gui.View { return tall(barHeight, content...) }

// clip takes the width that is left and cuts off what does not fit, so that a long path
// never pushes a button out of the window.
func clip(content ...gui.View) gui.View {
	c := box(gui.FillFit, 16, content...)
	c.Clip = true
	return gui.Row(c)
}

// wide is a column of a fixed width.
func wide(width float32, content ...gui.View) gui.View {
	c := box(gui.FixedFit, 0, content...)
	c.Width, c.Clip = width, true
	return gui.Row(c)
}

// page is the content of a screen.
func page(content ...gui.View) gui.View {
	c := box(gui.FillFill, 4, content...)
	c.VAlign, c.Padding = gui.VAlignTop, gui.PadVH(4, 12)
	return gui.Column(c)
}

func centred(content ...gui.View) gui.View {
	c := box(gui.FillFill, 10, content...)
	c.HAlign = gui.HAlignCenter
	return gui.Column(c)
}

// button never takes the focus: the next Enter belongs to the screen.
func button(id, s string, click func(*gui.Window)) gui.View { return pick(id, s, false, false, click) }

// pick is a button that stands out when on, as the main action or the current value.
func pick(id, s string, on, off bool, click func(*gui.Window)) gui.View {
	variant := gui.ButtonSecondary
	if on {
		variant = gui.ButtonPrimary
	}
	return gui.Button(gui.ButtonCfg{ID: id, Label: s, Variant: variant, Disabled: off, FocusDisabled: true,
		Padding: gui.PadVH(3, 9), OnClick: func(c gui.EventCtx) {
			click(c.Window)
			c.Consume()
		}})
}

// list is a virtual list of rows of one height; the screen owns its selection.
func list(id string, n int, view func(i int) gui.View) gui.View {
	return gui.VirtualList(gui.VirtualListCfg{ID: id, Sizing: gui.FillFill, ItemCount: n, FocusDisabled: true,
		ItemHeight: func(int, float32) float32 { return rowHeight },
		ItemView:   func(i int, _ float32) gui.View { return view(i) }})
}

func listRow(selected bool, indent float32, click func(gui.EventCtx), content ...gui.View) gui.View {
	theme := gui.CurrentTheme()
	c := box(gui.FillFixed, 10, append([]gui.View{wide(indent)}, content...)...)
	c.Height, c.Clip, c.Padding, c.SizeBorder, c.OnClick = rowHeight, true, gui.PadVH(0, 4), gui.BorderPx(1), click
	c.Color, c.ColorBorder = gui.ColorTransparent, gui.ColorTransparent
	if selected {
		c.Color, c.ColorBorder = theme.ColorPanel, theme.ColorSelect
	}
	return gui.Row(c)
}

// onEsc is the key handler of a field: Esc undoes and leaves it, and goes no further.
func onEsc(undo func()) func(gui.EventCtx) {
	return func(c gui.EventCtx) {
		if c.Event.KeyCode == gui.KeyEscape {
			undo()
			c.Window.ClearFocus()
			c.Consume()
		}
	}
}

// reading is the state of what a screen reads. Only the newest request may answer.
type reading struct {
	request int
	since   time.Time // of the request under way, else zero
	err     error
}

// start begins a request; done takes its error and reports whether it is still the newest.
func (r *reading) start(w *gui.Window) (done func(error) bool) {
	r.request++
	n := r.request
	r.since, r.err = time.Now(), nil
	time.AfterFunc(slow, w.InvalidateLayout)
	return func(err error) bool {
		if n != r.request {
			return false
		}
		r.since, r.err = time.Time{}, err
		return true
	}
}

// note stands in place of what is read: its error, nothing at first, then "loading…",
// and once it is read, empty.
func (r *reading) note(empty string) string {
	switch {
	case r.err != nil:
		return r.err.Error()
	case r.since.IsZero():
		return empty
	case time.Since(r.since) >= slow:
		return "loading…"
	}
	return ""
}

// noted is the note as a view, an error in red.
func (r *reading) noted(empty string) gui.View {
	style := gui.CurrentTheme().TextStyleDef
	if r.err != nil {
		style = gui.CurrentTheme().TextStyleError
	}
	return paragraph(r.note(empty), style)
}

// paragraph is a text of at most a comfortable width, wrapped; a short one can be centred.
func paragraph(s string, style gui.TextStyle) gui.View {
	c := box(gui.FitFit, 0, wrapped(s, style))
	c.MaxWidth = 560
	return gui.Column(c)
}

// entry is a line of a list of text.
type entry struct {
	text string
	bad  bool
}

func lineList(id string, lines []entry, sel int) gui.View {
	return list(id, len(lines), func(i int) gui.View {
		color := gui.CurrentTheme().TextStyleDef.Color
		if lines[i].bad {
			color = gui.CurrentTheme().ColorError
		}
		return listRow(i == sel, 0, nil, colored(lines[i].text, color))
	})
}

// move changes the selection of a list of n rows by a key, and reports whether it was one.
func move(w *gui.Window, list string, e *gui.Event, sel *int, n int) bool {
	to, ok := step(e, 0, 1, 15, *sel, n)
	if ok {
		*sel = max(min(to, n-1), 0)
		w.ScrollIndexIntoView(list, *sel)
	}
	return ok
}

// step reads a movement key and returns the wanted index, which may lie outside 0 to n-1.
// across, down and page are the distances of Right, Down and PgDn; 0 leaves the key alone.
func step(e *gui.Event, across, down, page, at, n int) (int, bool) {
	d := map[gui.KeyCode]int{gui.KeyLeft: -across, gui.KeyH: -across, gui.KeyRight: across, gui.KeyL: across,
		gui.KeyUp: -down, gui.KeyK: -down, gui.KeyDown: down, gui.KeyJ: down, gui.KeyPageUp: -page, gui.KeyPageDown: page}[e.KeyCode]
	switch {
	case e.KeyCode == gui.KeyEnd || e.KeyCode == gui.KeyG && e.Modifiers&gui.ModShift != 0:
		return n - 1, true
	case e.KeyCode == gui.KeyHome || e.KeyCode == gui.KeyG:
		return 0, true
	}
	return at + d, d != 0
}

// clicks finds the second click on the same item.
type clicks struct {
	n    int
	last time.Time
}

func (c *clicks) double(w *gui.Window, n int) bool {
	double := n == c.n && w.Now().Sub(c.last) < doubleClick
	c.n, c.last = n, w.Now()
	if double {
		c.last = time.Time{}
	}
	return double
}

// focusLater focuses a field in the next frame: the character of the key that asked for
// it arrives before that, and would else be typed into the field.
func focusLater(w *gui.Window, name string) {
	w.QueueCommand(func(w *gui.Window) {
		if ids := w.ResolveID(fieldPrefix + name); len(ids) == 1 {
			w.SetFocus(ids[0])
			w.InvalidateLayout()
		}
	})
}

// fitted draws a loaded image as large as the box allows, without changing its shape.
func fitted(src string, width, height float32) gui.View {
	img, ok := gui.LookupImage(src)
	if !ok {
		return nil
	}
	scale := min(width/float32(img.W), height/float32(img.H))
	return gui.Image(gui.ImageCfg{Src: src, Width: float32(img.W) * scale, Height: float32(img.H) * scale})
}

// cut shortens the first line of s with "…" to the width; go-gui has no public way to ask for that.
func cut(w *gui.Window, s string, style gui.TextStyle, width float32) string {
	line, _, more := strings.Cut(s, "\n")
	if !more && w.TextWidth(line, style) <= width {
		return line
	}
	r := []rune(line)
	tooLong := sort.Search(len(r)+1, func(n int) bool { return w.TextWidth(string(r[:n])+"…", style) > width })
	return string(r[:max(0, tooLong-1)]) + "…"
}

// kind is the type of a file, as in "ARW".
func kind(name string) string { return strings.ToUpper(strings.TrimPrefix(path.Ext(name), ".")) }

// kinds names the files of a capture, as in "JPG+ARW".
func kinds(c pics.Capture) string {
	var k []string
	for _, f := range c.Files {
		k = append(k, kind(f.Name))
	}
	return strings.Join(k, "+")
}
