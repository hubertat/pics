package main

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// The plan step of the import: what will be copied, what not and why, and the ticks.

// planRow is one row of the plan.
type planRow struct {
	box, tick, fold   string // the check box, the name that it ticks, and that Enter unfolds
	name, types, note string
	bad, warn         bool
	indent            float32
	day               *app.PlanDay // of the row of a new day, which has a description field
}

// present makes the plan the current step, with everything ticked.
func (sc *importScreen) present(w *gui.Window, card *app.Card, plan *app.Plan) {
	sc.step, sc.sel, sc.scan, sc.plan, sc.copyExisting = stepPlan, 0, card, plan, false
	sc.off, sc.open, sc.can = map[string]bool{}, map[string]bool{outside: len(plan.Outside) <= 8}, map[*app.PlanFile]bool{}
	for _, existing := range []bool{true, false} {
		plan.Select(nil, existing) // cannot fail without names
		for _, f := range plan.Pending("") {
			sc.can[f] = !existing
		}
	}
	sc.extra = len(sc.can) - len(plan.Pending(""))
	sc.retick()
	w.ScrollToIndex("import-plan", 0)
}

// sendable reports whether a tick can copy one of the files, with the option or without.
func (sc *importScreen) sendable(files []app.PlanFile, existing bool) bool {
	for i := range files {
		if plain, ok := sc.can[&files[i]]; ok && (plain || existing) {
			return true
		}
	}
	return false
}

// unticked counts the captures of d that the user has unticked.
func (sc *importScreen) unticked(d *app.PlanDay) (n int) {
	for _, c := range d.Captures {
		if sc.off[d.Name+"/"+c.Key] {
			n++
		}
	}
	return n
}

// whole reports whether d is copied with its other files.
func (sc *importScreen) whole(d *app.PlanDay) bool { return !sc.off[d.Name] && sc.unticked(d) == 0 }

// retick applies the ticks to the plan, and counts and lists it again.
func (sc *importScreen) retick() {
	only := []string{}
	for _, d := range sc.plan.Days {
		if sc.whole(&d) {
			only = append(only, d.Name)
			continue
		}
		for _, c := range d.Captures {
			if name := d.Name + "/" + c.Key; !sc.off[name] {
				only = append(only, name)
			}
		}
	}
	sc.plan.Select(only, sc.copyExisting) // the names are those of the plan
	sc.sum, sc.bytes, sc.pending = sc.plan.Preview(), sc.plan.Bytes(), len(sc.plan.Pending(""))
	sc.list()
}

// toggle ticks or unticks a capture, or a day: one that is ticked as a whole is unticked,
// any other one is ticked.
func (sc *importScreen) toggle(name string) {
	day, _, capture := strings.Cut(name, "/")
	i := slices.IndexFunc(sc.plan.Days, func(d app.PlanDay) bool { return d.Name == day })
	switch {
	case i < 0: // the row has no box
		return
	case capture:
		sc.off[name], sc.off[day] = !sc.off[name], false
	default:
		d := &sc.plan.Days[i]
		untick := sc.whole(d)
		sc.off[day] = untick
		for _, c := range d.Captures {
			sc.off[day+"/"+c.Key] = untick && !c.Held && sc.sendable(c.Files, true)
		}
	}
	sc.retick()
}

func (sc *importScreen) unfold(name string) {
	sc.open[name] = !sc.open[name]
	sc.list()
}

// list builds the rows of the plan: what is wrong first, then the days.
func (sc *importScreen) list() {
	p := sc.plan
	sc.rows = nil
	warn := func(s, fold string) {
		sc.rows = append(sc.rows, planRow{box: " ! ", name: s, fold: fold, bad: true})
	}
	for _, dir := range p.Unread {
		warn("could not be read: "+dir+" (its files are not counted)", "")
	}
	for _, pr := range p.Problems {
		warn("problem in the archive: "+pr.Path+": "+pr.Text, "")
	}
	if n := len(p.Outside); n > 0 {
		first := p.Outside[0].Source
		if n > 1 {
			first += ", …"
		}
		warn(pics.Count(n, "file")+" outside day directories will NOT be copied: "+first, outside)
		for _, f := range p.Outside {
			if sc.open[outside] {
				r := planRow{indent: 24, box: "   ", name: f.Source + "  " + pics.Size(f.Size)}
				if f.Err != "" || len(f.Elsewhere) > 0 {
					r.note = reason(f)
				}
				sc.rows = append(sc.rows, r)
			}
		}
	}
	for i := range p.Days {
		sc.listDay(&p.Days[i])
	}
	sc.sel = min(sc.sel, max(len(sc.rows)-1, 0))
}

// listDay adds the row of a day and those below it. A folded day still shows what a person
// should look at before copying.
func (sc *importScreen) listDay(d *app.PlanDay) {
	var inside []planRow
	held, tickable := false, sc.sendable(d.Others, sc.copyExisting)
	for _, c := range d.Captures {
		name := d.Name + "/" + c.Key
		var kinds, states []string
		for _, f := range c.Files {
			kinds = append(kinds, kind(f.Name))
			if r := reason(f); !slices.Contains(states, r) {
				states = append(states, r)
			}
		}
		r := planRow{indent: 24, box: "   ", name: c.Key, types: strings.Join(kinds, "+"), note: strings.Join(states, ", ")}
		switch {
		case c.Held:
			held, r.box, r.bad, r.note = true, " ! ", true, whyHeld(c)
		case sc.off[name]:
			tickable, r.box, r.tick = true, "[ ]", name
		case sc.sendable(c.Files, sc.copyExisting):
			tickable, r.box, r.tick = true, "[x]", name
		}
		if c.Joins && !c.Held {
			r.warn, r.note = true, "joins a capture in the archive: check it is the same shot"
		}
		if sc.open[d.Name] || c.Held || c.Joins {
			inside = append(inside, r)
		}
	}
	for _, f := range d.Others {
		bad := f.Err != "" || f.State == app.StateConflict
		held = held || bad
		if sc.open[d.Name] || bad {
			inside = append(inside, planRow{indent: 24, box: "   ", name: f.Name, bad: bad, note: reason(f)})
		}
	}

	row := planRow{box: "[x]", tick: d.Name, fold: d.Name}
	switch whole := sc.whole(d); {
	case !tickable && whole && held:
		row.box, row.tick = " ! ", ""
	case !tickable && whole:
		row.box, row.tick = "   ", ""
	case len(sc.plan.Pending(d.Name)) == 0:
		row.box = "[ ]"
	case held || !whole:
		row.box = "[-]"
	}
	date := cmp.Or(d.Date, "no date")
	if d.New {
		date, row.day = date+"  new day", d
	}
	row.name = d.Name + "  " + date + "  " + tally(dayFiles(*d))
	var left []string
	if n := sc.unticked(d); n > 0 {
		left = append(left, pics.Count(n, "capture")+" unticked")
	}
	if !sc.whole(d) && len(d.Others) > 0 {
		left = append(left, "other files are left out")
	}
	row.warn, row.note = len(left) > 0, strings.Join(left, ", ")
	sc.rows = append(append(sc.rows, row), inside...)
}

func dayFiles(d app.PlanDay) []app.PlanFile {
	files := slices.Clone(d.Others)
	for _, c := range d.Captures {
		files = append(files, c.Files...)
	}
	return files
}

// reason says what a card file is, or why it stays on the card.
func reason(f app.PlanFile) string {
	switch {
	case f.Err != "":
		return f.Err
	case f.State == app.StateConflict:
		return "conflict"
	case f.State != app.StatePresent && len(f.Elsewhere) > 0:
		return "only elsewhere: at " + path.Dir(f.Elsewhere[0])
	}
	return f.Status()
}

// whyHeld says why none of the files of the capture is copied.
func whyHeld(c app.PlanCapture) string {
	whole := "; whole capture stays on card"
	if len(c.Files) == 1 {
		whole = "; stays on card"
	}
	for _, f := range c.Files {
		switch {
		case c.Problem != "":
			return "problem: " + c.Problem + whole
		case f.State == app.StateConflict:
			return "conflict: archive has another " + f.Name + whole
		case f.Err != "":
			return f.Name + ": " + f.Err + whole
		}
	}
	return "held back" + whole
}

// tally counts the files of a day by their state, in the order of the command line.
func tally(files []app.PlanFile) string {
	n := map[string]int{}
	for _, f := range files {
		if f.Err != "" {
			n["unusable"]++
		} else {
			n[f.Status()]++
		}
	}
	var parts []string
	for _, s := range []string{"new", "already there", "only elsewhere", "missing there", "unknown", "conflict", "unusable"} {
		if n[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[s], s))
		}
	}
	return pics.Count(len(files), "file") + ": " + strings.Join(parts, ", ")
}

func (sc *importScreen) planView(s *state, w *gui.Window) []gui.View {
	theme, sum := gui.CurrentTheme(), sc.sum
	to := "→  " + sc.plan.Collection
	if sc.fresh {
		to += " (new collection)"
	}
	width, _ := w.WindowSize() // a long name takes half at most, and the card path what is left
	to = cut(w, to, theme.TextStyleDef, float32(width)/2)
	head := label(pics.Count(sum.Total, "file") + " on the card:")
	complete := sc.pending == 0 && len(sum.NotInArchive)+len(sum.Unread) == 0
	if complete {
		head = colored(allThere(sum.Total), theme.ColorSuccess)
	}
	// Two lines, so that no warning is pushed out of a narrow window.
	counts := [2][]gui.View{{head}}
	add := func(line, n int, text string, c gui.Color) {
		if n > 0 {
			counts[line] = append(counts[line], colored(fmt.Sprintf("%d %s", n, text), c))
		}
	}
	add(0, sum.Copied, "to copy, "+pics.Size(sc.bytes), theme.ColorSuccess)
	add(0, sum.Recorded, "to verify and record", theme.ColorSuccess)
	add(0, sum.Matched, "already there", theme.TextStyleDef.Color)
	add(1, sum.Elsewhere, "only elsewhere, not copied", theme.ColorWarning)
	add(1, len(sum.NotInArchive), "will NOT be copied", theme.ColorError)

	text := "nothing to copy"
	switch {
	case sum.Copied > 0:
		text = "copy " + pics.Count(sum.Copied, "file") + ", " + pics.Size(sc.bytes)
	case sum.Recorded > 0:
		text = "verify and record " + pics.Count(sum.Recorded, "file")
	}
	var option []gui.View
	if sc.extra > 0 {
		option = append(option, gui.Checkbox(gui.CheckboxCfg{ID: "import-existing", FocusDisabled: true, Selected: sc.copyExisting,
			Label: "also copy what is only elsewhere (" + pics.Count(sc.extra, "file") + ")",
			OnClick: func(c gui.EventCtx) {
				sc.copyExisting = !sc.copyExisting
				sc.retick()
				c.Consume()
			}}))
	}
	sel := sc.rows[sc.sel] // a plan has at least one row
	views := []gui.View{
		bar(clip(label(sc.dir)), label(to), button("import-change", "change…", func(*gui.Window) { sc.step = stepForm })),
		list("import-plan", len(sc.rows), func(i int) gui.View { return sc.planRow(i) }),
		full(strings.Join(strings.Fields(sel.name+"  "+sel.types+"  "+sel.note), " "), sel.bad),
		bar(clip(counts[0]...)),
		bar(clip(counts[1]...)),
	}
	if complete && sum.Matched > 0 {
		views = append(views, bar(clip(dim(matched))))
	}
	return append(views, tall(34, clip(append(option, colored(sc.problem, theme.ColorError))...),
		pick("import-copy", text, true, sc.pending == 0, func(w *gui.Window) { sc.copy(s, w) })))
}

func (sc *importScreen) planRow(i int) gui.View {
	theme, r := gui.CurrentTheme(), sc.rows[i]
	color, note, box := theme.TextStyleDef.Color, theme.Cfg.ColorTextSecondary, theme.TextStyleDef.Color
	switch {
	case r.bad:
		box, note = theme.ColorError, theme.ColorError
		if r.note == "" {
			color = theme.ColorError
		}
	case r.warn:
		note = theme.ColorWarning
	}
	cell := func(id, text string, c gui.Color, click func()) gui.View {
		return gui.Row(gui.ContainerCfg{ID: fmt.Sprintf("%s-%d", id, i), Sizing: gui.FitFit, Padding: gui.NoPadding,
			SizeBorder: gui.NoBorder, Content: []gui.View{colored(text, c)}, OnClick: func(ctx gui.EventCtx) {
				sc.sel = i
				click()
				ctx.Consume()
			}})
	}
	content := []gui.View{cell("tick", r.box, box, func() { sc.toggle(r.tick) })}
	if r.fold != "" {
		mark := "▸"
		if sc.open[r.fold] {
			mark = "▾"
		}
		content = append(content, cell("fold", mark, color, func() { sc.unfold(r.fold) }))
	}
	text := []gui.View{colored(r.name, color)}
	if r.types != "" {
		text = []gui.View{wide(96, text[0]), wide(60, colored(r.types, color))}
	}
	if r.note != "" {
		text = append(text, colored(r.note, note))
	}
	content = append(content, clip(text...))
	if d := r.day; d != nil {
		content = append(content, gui.Input(gui.InputCfg{ID: fieldPrefix + "day-" + d.Name, Width: 200, Sizing: gui.FixedFit,
			Padding: gui.PadVH(2, 6), Text: d.Description, Placeholder: "description",
			OnTextChanged: func(text string, _ gui.EventCtx) { d.Description = text },
			OnKeyDown:     onEsc(func() {}), OnEnter: func(c gui.EventCtx) {
				c.Window.ClearFocus()
				c.Consume()
			}}))
	}
	return listRow(i == sc.sel, r.indent, func(c gui.EventCtx) {
		sc.sel = i
		c.Window.ClearFocus()
		c.Consume()
	}, content...)
}
