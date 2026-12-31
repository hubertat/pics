package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const (
	newCollection = "/new"     // no collection path starts with a slash
	outside       = "/outside" // and no day name
	matched       = "already there: recorded in the archive with the same checksum; verify reads the files again"
)

const (
	stepForm = iota
	stepComparing
	stepPlan
	stepCopying
	stepDone
)

// progress is what a running comparison or copy shows.
type progress struct {
	what, file  string
	done, total int64
}

// importScreen leads through form, comparison, plan, copy and account.
type importScreen struct {
	step, sel, gen   int  // gen is that of the session when the collections were asked for
	unseen           bool // the job has ended and the screen was not drawn since
	problem, listErr string
	prog             progress

	card, collection, path, name string // of the form; name is the title of a new collection
	lists                        []pics.CollectionInfo

	dir, to      string // the card and collection that were compared
	fresh        bool   // the collection is not in the archive yet
	scan         *app.Card
	plan         *app.Plan              // nil while a job owns it
	can          map[*app.PlanFile]bool // files that a tick can copy; false: only with the option
	copyExisting bool
	off, open    map[string]bool // what the user unticked, DAY and DAY/CAPTURE; unfolded rows
	rows         []planRow

	sum            app.Summary // of the plan as if everything ticked were copied, then of the copy
	bytes          int64
	pending, extra int // files to send, and those that the option adds
	lines          []entry
	copied         string // the first day with a stored file
}

func newImport(s *state) screen {
	if sc := current(s); sc != nil {
		return sc
	}
	if j := s.job; j != nil && j.title() == "import" && j.screen.(*importScreen).step == stepPlan { // not copied yet
		return j.screen
	}
	return &importScreen{card: s.set.Card}
}

// current is the screen that i and v show in place of a new one: that of the running job,
// or of a result that was not seen.
func current(s *state) screen {
	if s.running() || s.unseen() != "" {
		return s.job.screen
	}
	return nil
}

// busy says why sc cannot start a job, "" if it can.
func busy(s *state, sc screen) string {
	switch {
	case s.running():
		return "wait for the " + s.job.title() + " to end"
	case s.unseen() != "" && s.job.screen != sc: // a new job would drop that result
		return "see first: " + s.unseen()
	}
	return ""
}

// runJob starts work as the job of the session and keeps the computer awake for it. work
// reports through set; show gets the latest report on the main thread, at most ten times a
// second while the job runs, and the final one together with what work returns.
func runJob[T any](s *state, w *gui.Window, sc screen, phase string, show func(*job, T),
	work func(ctx context.Context, set func(T)) func()) {
	ses, release := s.session, w.KeepAwake(phase)
	s.startJob(w, sc, phase, func(ctx context.Context, j *job) func() {
		defer release() // here: the end of a job of a library that was left is not run
		var mu sync.Mutex
		var latest T
		queued := false
		read := func() T {
			mu.Lock()
			defer mu.Unlock()
			queued = false
			return latest
		}
		send := func() {
			v := read()
			s.later(w, ses, func() {
				if ses.job == j && !j.ended { // a late report is an old one
					show(j, v)
				}
			})
		}
		done := work(ctx, func(v T) {
			mu.Lock()
			defer mu.Unlock()
			if latest = v; !queued {
				queued = true
				time.AfterFunc(100*time.Millisecond, send)
			}
		})
		return func() {
			show(j, read())
			done()
		}
	})
}

func (*importScreen) title() string { return "import" }

func (sc *importScreen) news() string {
	switch {
	case !sc.unseen:
		return ""
	case sc.step == stepPlan:
		return "card compared, nothing copied yet: i"
	case sc.step == stepForm:
		return "comparison stopped: i"
	case sc.problem != "":
		return "import stopped: i"
	}
	return "import finished: i"
}

func (sc *importScreen) help() string {
	const busy = "Esc back, the work goes on"
	return [...]string{"Enter compare · Esc back", busy,
		"arrows move · Space tick · a tick all · Enter unfold · c copy · Esc back", busy,
		"arrows move · Enter open imported photos · Esc back"}[sc.step]
}

func (sc *importScreen) view(s *state, w *gui.Window) gui.View {
	sc.unseen = false
	switch sc.step {
	case stepForm:
		return page(sc.form(s, w)...)
	case stepPlan:
		return page(sc.planView(s, w)...)
	case stepDone:
		return page(sc.account(s, w)...)
	}
	return page(sc.progressView(s)...)
}

func (sc *importScreen) key(s *state, w *gui.Window, e *gui.Event) bool {
	switch {
	case e.Modifiers&chords != 0:
		return false
	case e.KeyCode == gui.KeyI: // this is the import
	case e.KeyCode == gui.KeyEnter && sc.step == stepForm:
		sc.compare(s, w)
	case e.KeyCode == gui.KeyEnter && sc.step == stepDone:
		sc.openImported(s, w)
	case sc.step == stepDone:
		return move(w, "import-lines", e, &sc.sel, len(sc.lines))
	case sc.step != stepPlan:
		return false
	case move(w, "import-plan", e, &sc.sel, len(sc.rows)):
	case e.KeyCode == gui.KeyC && sc.pending > 0:
		sc.copy(s, w)
	case e.KeyCode == gui.KeyA:
		clear(sc.off)
		sc.retick()
	case e.KeyCode == gui.KeySpace && len(sc.rows) > 0:
		sc.toggle(sc.rows[sc.sel].tick)
	case e.KeyCode == gui.KeyEnter && len(sc.rows) > 0:
		sc.unfold(sc.rows[sc.sel].fold)
	default:
		return false
	}
	return true
}

func (sc *importScreen) form(s *state, w *gui.Window) []gui.View {
	if gen := s.gen; sc.gen != gen {
		sc.gen = gen
		fetch(s, w, func(ctx context.Context, src app.Source) ([]pics.CollectionInfo, error) { return src.Collections(ctx) },
			func(lists []pics.CollectionInfo, err error) {
				if gen != s.gen {
					return // a newer request is on its way
				}
				if sc.listErr = ""; err != nil {
					sc.listErr = "collections: " + err.Error()
					return
				}
				sc.lists = lists
				switch {
				case sc.collection != "":
				case slices.ContainsFunc(lists, func(c pics.CollectionInfo) bool { return c.Path == s.set.Collection }):
					sc.collection = s.set.Collection
				case len(lists) == 0:
					sc.collection = newCollection
				}
			})
	}
	var options []gui.SelectOption
	for _, c := range sc.lists {
		options = append(options, gui.NewSelectOption(cmp.Or(c.Title, c.Path)+"  ("+c.Path+")", c.Path))
	}
	options = append(options, gui.NewSelectOption("new collection…", newCollection))
	field := func(name string, content ...gui.View) gui.View {
		return tall(34, append([]gui.View{wide(110, dim(name))}, content...)...)
	}
	input := func(name, id, hint string, value *string, more ...gui.View) gui.View {
		return field(name, append([]gui.View{gui.Input(gui.InputCfg{ID: fieldPrefix + id, Width: 420, Sizing: gui.FixedFit,
			Text: *value, Placeholder: hint, OnKeyDown: onEsc(func() {}),
			OnTextChanged: func(text string, _ gui.EventCtx) { *value = text },
			OnEnter: func(c gui.EventCtx) {
				sc.compare(s, c.Window)
				c.Consume()
			}})}, more...)...)
	}
	choose := button("import-choose", "choose…", func(w *gui.Window) {
		w.NativeFolderDialog(gui.NativeFolderDialogCfg{Title: "Card folder", StartDir: sc.card,
			OnDone: func(r gui.NativeDialogResult, _ *gui.Window) {
				if r.Status == gui.DialogOK && len(r.Paths) > 0 {
					sc.card = r.Paths[0].Path
				}
			}})
	})
	views := []gui.View{
		bar(label("Copy the photos of a card into the archive")),
		input("card", "card", "/Volumes/CAMERA", &sc.card, choose),
		field("collection", gui.Select(gui.SelectCfg{ID: fieldPrefix + "collection", MinWidth: 420, MaxWidth: 420,
			Options: options, Selected: []string{sc.collection}, Placeholder: "choose a collection", OnKeyDown: onEsc(func() {}),
			OnSelect: func(v []string, c gui.EventCtx) {
				sc.collection = v[0]
				c.Window.ClearFocus()
			}})),
	}
	if sc.collection == newCollection {
		views = append(views, input("path", "path", "2025-01-kampinos", &sc.path), input("title", "title", "Kampinos", &sc.name))
	}
	return append(views, field("", pick("import-compare", "compare", true, false, func(w *gui.Window) { sc.compare(s, w) }),
		clip(colored(cmp.Or(sc.problem, sc.listErr), gui.CurrentTheme().ColorError))))
}

func (sc *importScreen) compare(s *state, w *gui.Window) {
	dir, collection, title := sc.card, sc.collection, "" // the folder name is exact
	if collection == newCollection {
		collection, title = strings.TrimSpace(sc.path), strings.TrimSpace(sc.name)
	}
	switch why := busy(s, sc); {
	case why != "":
		sc.problem = why
	case strings.TrimSpace(dir) == "":
		sc.problem = "choose the card folder"
	case collection == "":
		sc.problem = "choose a collection, or give the new one a path"
	case pics.CheckPath(collection) != nil:
		sc.problem = "not a usable path: \"" + collection + "\""
	default:
		s.set.Card, s.set.Collection = dir, collection
		s.save(w)
		w.ClearFocus()
		sc.problem, sc.step, sc.prog = "", stepComparing, progress{what: "scanning the card"}
		sc.dir, sc.to, sc.fresh = dir, collection, sc.collection == newCollection
		dial := s.dial
		runJob(s, w, sc, "comparing", sc.report, func(ctx context.Context, set func(progress)) func() {
			card, plan, err := compareCard(ctx, dir, collection, dial, set)
			cancelled := ctx.Err() != nil
			return func() {
				sc.step, sc.unseen = stepForm, true
				switch {
				case cancelled:
					sc.problem = "cancelled"
				case err != nil:
					sc.problem = err.Error()
				case len(plan.Unread) == 0 && plan.Summary().Total == 0:
					sc.problem = "No files on this card"
				default:
					plan.Title = title
					sc.present(w, card, plan)
				}
			}
		})
	}
}

func compareCard(ctx context.Context, dir, collection string, dial func() (app.Importer, func() error, error),
	set func(progress)) (*app.Card, *app.Plan, error) {
	card, err := app.ScanCard(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	t, hangUp, err := dial()
	if err != nil {
		return nil, nil, err
	}
	defer hangUp()
	set(progress{what: "reading the inventory"})
	inv, err := t.Inventory(ctx)
	if err != nil {
		return nil, nil, err
	}
	plan, err := app.Compare(ctx, card, inv, collection, func(file string, done, total int64) {
		set(progress{"comparing", file, done, total})
	})
	return card, plan, err
}

func (sc *importScreen) report(j *job, p progress) { sc.prog, j.done, j.total = p, p.done, p.total }

func (sc *importScreen) progressView(s *state) []gui.View {
	p := sc.prog
	amount, percent := "", float32(0)
	if p.total > 0 {
		amount, percent = pics.Size(p.done)+" of "+pics.Size(p.total), float32(p.done)/float32(p.total)
	}
	verb := map[int]string{stepComparing: "Comparing with ", stepCopying: "Copying into "}[sc.step]
	return []gui.View{
		bar(clip(label(verb + sc.to + ": " + sc.dir))), // a long path is cut at the end
		bar(label(strings.TrimSpace(p.what + "  " + amount))),
		gui.ProgressBar(gui.ProgressBarCfg{ID: "import-progress", Sizing: gui.FillFixed, Height: 12, Percent: percent}),
		bar(clip(dim(p.file))),
		bar(button("import-cancel", "cancel", func(*gui.Window) { s.job.cancel() }),
			dim("   Esc browses while this runs; i comes back here")),
	}
}

// copy sends the ticked files of the plan.
func (sc *importScreen) copy(s *state, w *gui.Window) {
	if sc.problem = busy(s, sc); sc.problem != "" {
		return
	}
	plan, card, dial := sc.plan, sc.scan, s.dial
	pending, warned := plan.Pending(""), len(plan.Problems)
	sizes := map[string]int64{} // of the files whose bytes are sent
	for _, f := range pending {
		if f.State != app.StateUnknown {
			sizes[f.Source] = f.Size
		}
	}
	sc.plan, sc.rows, sc.step, sc.prog = nil, nil, stepCopying, progress{what: "connecting"}
	w.ClearFocus()
	runJob(s, w, sc, "importing", sc.report, func(ctx context.Context, set func(progress)) func() {
		t, hangUp, err := dial()
		if err == nil {
			defer hangUp()
			var current string
			var start, last int64
			set(progress{what: "sending", total: plan.Bytes()})
			err = app.Transfer(ctx, card, t, plan, func(file string, done, total int64) {
				if file != current {
					current, start = file, last
				}
				last = done
				what := "sending"
				if done-start >= sizes[file] {
					what = "verifying on the server"
				}
				set(progress{what, file, done, total})
			})
		}
		cancelled := ctx.Err() != nil
		return func() {
			for _, f := range pending {
				switch {
				case f.Outcome == "":
					f.Err = "not sent"
				case cancelled && strings.HasSuffix(f.Err, context.Canceled.Error()):
					f.Err = "interrupted"
				}
			}
			if cancelled {
				err = errors.New("cancelled")
			}
			sc.finish(w, plan, err, warned)
		}
	})
}

// finish makes the account of the card. Summary names what is not in the archive; what is
// only elsewhere is named here.
func (sc *importScreen) finish(w *gui.Window, plan *app.Plan, err error, warned int) {
	sc.step, sc.unseen, sc.sel, sc.sum = stepDone, true, 0, plan.Summary()
	sc.lines, sc.copied, sc.problem = nil, "", ""
	w.ScrollToIndex("import-lines", 0)
	if err != nil {
		sc.problem = "The import stopped: " + err.Error() + ". Compare again to see what is left."
	}
	add := func(bad bool, text string) { sc.lines = append(sc.lines, entry{text, bad}) }
	for _, dir := range sc.sum.Unread {
		add(true, "could not be read: "+dir+" (its files are not counted)")
	}
	for _, l := range sc.sum.NotInArchive {
		add(true, l)
	}
	for _, pr := range plan.Problems[warned:] {
		add(false, "warning: "+pr.Path+": "+pr.Text)
	}
	elsewhere := func(files []app.PlanFile) {
		for _, f := range files {
			if (f.Outcome == "" || f.Outcome == app.OutcomeHeld) && f.State != app.StatePresent && f.State != app.StateConflict && len(f.Elsewhere) > 0 {
				add(false, "only elsewhere: "+f.Source+" is at "+strings.Join(f.Elsewhere, ", "))
			}
		}
	}
	elsewhere(plan.Outside)
	for _, d := range plan.Days {
		files := dayFiles(d)
		for _, c := range d.Captures {
			if c.Partial {
				add(false, "partly in the archive: "+d.Name+"/"+c.Key)
			}
		}
		elsewhere(files)
		if sc.copied == "" && slices.ContainsFunc(files, func(f app.PlanFile) bool { return f.Outcome == app.OutcomeStored }) {
			sc.copied = plan.Collection + "/" + d.Name
		}
	}
	if sc.copied != "" && sc.fresh { // it is there now
		sc.collection, sc.gen, sc.fresh = plan.Collection, 0, false
	}
}

// openImported reads the lists again and opens the first day with a copied file.
func (sc *importScreen) openImported(s *state, w *gui.Window) {
	if sc.copied != "" {
		s.gen++
		s.push(w, newGrid(sc.copied))
	}
}

func (sc *importScreen) account(s *state, w *gui.Window) []gui.View {
	theme, has := gui.CurrentTheme(), sc.sum
	big := theme.TextStyleDef
	big.Size, big.Color = 16, theme.ColorError
	var headline string
	switch n := len(has.NotInArchive); {
	case n == 1:
		headline = fmt.Sprintf("1 of %s is NOT confirmed in the archive:", pics.Count(has.Total, "file"))
	case n > 1:
		headline = fmt.Sprintf("%d of %d files are NOT confirmed in the archive:", n, has.Total)
	case len(has.Unread) > 0:
		headline = "NOT all of the card was read: files may be missing in the archive."
	default:
		headline, big.Color = allThere(has.Total), theme.ColorSuccess
	}
	var counts []string
	for i, n := range []int{has.Copied, has.Recorded, has.Matched, has.Elsewhere} {
		if n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n,
				[]string{"copied and verified now", "verified and recorded", "already there", "only elsewhere"}[i]))
		}
	}
	note := ""
	if has.Matched > 0 {
		note = matched
	}
	buttons := []gui.View{button("import-again", "compare again", func(w *gui.Window) { sc.compare(s, w) }),
		button("import-new", "other card…", func(*gui.Window) { sc.step, sc.problem = stepForm, "" })}
	if sc.copied != "" {
		buttons = append([]gui.View{pick("import-open", "open imported photos", true, false,
			func(w *gui.Window) { sc.openImported(s, w) })}, buttons...)
	}
	views := []gui.View{
		tall(34, clip(text(headline, big))),
		bar(clip(label(strings.Join(counts, " · ")))),
		bar(clip(dim(note))),
		bar(clip(colored(sc.problem, theme.ColorError))),
	}
	if len(sc.lines) > 0 {
		l := sc.lines[sc.sel]
		views = append(views, lineList("import-lines", sc.lines, sc.sel), full(l.text, l.bad))
	}
	return append(views, tall(34, buttons...))
}

// full shows the selected row of a list, which the list may cut, on two lines.
func full(s string, bad bool) gui.View {
	style := gui.CurrentTheme().TextStyleDef
	if bad {
		style.Color = gui.CurrentTheme().ColorError
	}
	return tall(44, gui.Text(gui.TextCfg{Text: s, TextStyle: style, Mode: gui.TextModeWrap, Sizing: gui.FillFit}))
}

// allThere is the only claim that the card is archived.
func allThere(n int) string {
	if n == 1 {
		return "The 1 file on the card is in the archive."
	}
	return "All " + pics.Count(n, "file") + " on the card are in the archive."
}
