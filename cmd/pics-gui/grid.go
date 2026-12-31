package main

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const (
	tileWidth, tileHeight = 200, 220 // tiles have one size; the window says how many fit
	shotSize              = tileWidth - 8
	badgeWidth, gap       = 30, 4
	problemHeight         = 22
	otherHeight           = 32
	pageSize              = 200
	gridAround            = around + barHeight + between // of the window height that the tiles do not get
	loadingMore           = "loading more…"
	notThere              = "the next capture is not loaded: wait, press more, or select another"
)

// grid shows the captures of a day, or those of all days that match the filter. Its
// selection and filter are shared with the photo screen.
type grid struct {
	reading
	day, listID    string // no day is find
	find           bool
	query          pics.Query // the filter
	gen            int        // of the session when loaded
	all, ids       []id       // of the day, and those shown
	at, dir        int        // the selection and the direction of its last move
	from           id         // of find: what was selected before the filter changed
	others         []pics.File
	problems       []string
	more, wantMore bool            // find has another page, and it was asked for
	past           int             // where the selection goes once that page is there, else 0
	asked          map[string]bool // days that find has read
	collections    []pics.CollectionInfo
	follow         bool // scroll to the selection in the next frame
	bare           bool // the photo is shown without the panel
	cols, page     int  // of the last view: tiles in a row and rows in sight
	height         int  // and of the window then
	clicks         clicks
	filterText     string
	tags           tagField
}

func newGrid(day string) screen { return &grid{day: day, listID: "grid " + day, dir: 1} }

func newFind() screen { return &grid{find: true, listID: "find", dir: 1} }

func (g *grid) title() string {
	if g.find {
		return "find in all days"
	}
	return path.Base(g.day)
}

func (*grid) help() string {
	return "0 1 2 x rate · t tag · / filter · Enter open · Esc back · n auto-next · f find · i import · v verify · r reload"
}

func (g *grid) verifyPath() string { return g.day }

func (g *grid) selected() (id, bool) {
	if g.at >= len(g.ids) {
		return id{}, false
	}
	return g.ids[g.at], true
}

func (g *grid) matches(c pics.Capture) bool {
	return (g.query.Rating == nil || c.Rating == *g.query.Rating) && (g.query.Tag == "" || slices.Contains(c.Tags, g.query.Tag))
}

// matching counts the shown captures that the archive would still find.
func (g *grid) matching(s *state) (n int) {
	for _, i := range g.ids {
		if g.matches(s.confirmed[i].Capture) {
			n++
		}
	}
	return n
}

// order is that of the archive.
func order(a, b id) int { return cmp.Or(cmp.Compare(a.day, b.day), cmp.Compare(a.key, b.key)) }

// show replaces the shown captures. The selection stays on its capture, else goes to the
// next one after it; the list scrolls to it only if it is another one.
func (g *grid) show(ids []id) {
	old, had := g.selected()
	if !had {
		old = g.from
	}
	g.ids = ids
	n := slices.IndexFunc(ids, func(i id) bool { return order(i, old) >= 0 })
	if n < 0 {
		n = len(ids) - 1
	}
	g.at = max(0, n)
	now, _ := g.selected()
	g.follow = g.follow || !had || now != old
}

// filter shows the captures of the day that match, and those in keep.
func (g *grid) filter(s *state, keep []id) {
	var ids []id
	for _, i := range g.all {
		if c, _ := s.capture(i); g.matches(c) || slices.Contains(keep, i) {
			ids = append(ids, i)
		}
	}
	g.show(ids)
}

// refilter filters by q; the filter that is set already drops nothing.
func (g *grid) refilter(s *state, w *gui.Window, q pics.Query) {
	w.ClearFocus()
	if reflect.DeepEqual(q, g.query) {
		return
	}
	g.query = q
	g.past, g.follow = 0, true
	if !g.find {
		g.filter(s, nil)
		return
	}
	if i, ok := g.selected(); ok {
		g.from = i
	}
	g.ids, g.at, g.more = nil, 0, false
	g.load(s, w, false)
}

// held reports, and says, that the selection is on its way to a capture that is not loaded: the
// one that is drawn as selected is not the one that is meant.
func (g *grid) held(s *state) bool {
	if g.past > 0 {
		s.say(notThere)
	}
	return g.past > 0
}

// refresh reads what the grid or the photo screen lacks.
func (g *grid) refresh(s *state, w *gui.Window) {
	// A tag draft belongs to its capture, and so does the focus of its field.
	if i, _ := g.selected(); i != g.tags.of {
		if strings.HasSuffix(w.FocusID(), fieldPrefix+"tag") {
			w.ClearFocus()
		}
		g.tags.clear()
		g.tags.of = i
	}
	if g.gen != s.gen {
		g.gen, g.asked = s.gen, map[string]bool{}
		g.load(s, w, false)
		if g.find {
			fetch(s, w, func(ctx context.Context, src app.Source) ([]pics.CollectionInfo, error) { return src.Collections(ctx) },
				func(c []pics.CollectionInfo, err error) {
					if err == nil {
						g.collections = c
					}
				})
		}
	}
	// The next page starts after what still matches in the archive, so no change may wait.
	if g.wantMore && g.since.IsZero() && len(s.edits) == 0 {
		g.load(s, w, true)
	}
	for n := max(0, g.at-1); g.find && n < min(len(g.ids), g.at+2); n++ {
		if day := g.ids[n].day; !g.asked[day] {
			g.asked[day] = true
			s.loadDay(w, day, func(_ pics.Day, err error) {
				if err != nil {
					s.say(day + ": " + err.Error())
				}
			})
		}
	}
}

// load reads the day or the hits. It adds to what is shown: only refilter drops captures.
func (g *grid) load(s *state, w *gui.Window, more bool) {
	done := g.start(w)
	g.wantMore = !more && g.past > 0 // a reload does not take back what the keys asked for
	current := func(err error) bool {
		newest := done(err)
		if newest && err != nil && len(g.ids) > 0 { // else it stands in place of the tiles
			s.say(err.Error())
		}
		return newest && err == nil
	}
	if !g.find {
		s.loadDay(w, g.day, func(d pics.Day, err error) {
			if !current(err) {
				return
			}
			g.all, g.others, g.problems = nil, d.Others, d.Problems
			for _, c := range d.Captures {
				g.all = append(g.all, id{d.Path, c.Key})
			}
			g.filter(s, g.ids)
		})
		return
	}
	q := g.query
	q.Limit = min(1000, max(pageSize, len(g.ids))+1) // a reload reads again what was shown
	if more {
		q.Limit, q.Offset = pageSize+1, g.matching(s)
	}
	s.loadHits(w, q, func(hits []pics.Hit, err error) {
		if !current(err) {
			return
		}
		if more && (len(s.edits) > 0 || q.Offset != g.matching(s)) {
			g.wantMore = true // a change saved meanwhile has moved the pages: ask again
			return
		}
		if g.more = len(hits) == q.Limit; g.more { // the last one only says that there is more
			hits = hits[:len(hits)-1]
		}
		ids := slices.Clone(g.ids)
		for _, h := range hits {
			ids = append(ids, id{h.Day, h.Capture.Key})
		}
		slices.SortFunc(ids, order)
		g.show(slices.Compact(ids))
		if more && g.past > 0 {
			g.at, g.past, g.follow = min(g.past, len(g.ids)-1), 0, true
			if s.message == notThere {
				s.message = ""
			}
		}
	})
}

// move selects the capture at "to", in rows of cols. A move up or down keeps the column, and
// one past the last capture that is loaded asks for more.
func (g *grid) move(to, cols int) {
	last, cols := len(g.ids)-1, max(1, cols)
	g.past = 0
	if g.more && to > last {
		g.past, g.wantMore = to, true
	}
	if col := g.at % cols; to < 0 {
		to = col
	} else if to > last {
		to = min(last-last%cols+col, last)
	}
	g.dir = cmp.Or(cmp.Compare(max(0, to), g.at), g.dir)
	g.at, g.follow = max(0, to), true
}

func (g *grid) rate(s *state, w *gui.Window, r pics.Rating) {
	i, ok := g.selected()
	if !ok || g.held(s) {
		return
	}
	why := s.why(i)
	s.rate(w, i, r)
	g.tags.clear()
	if why == "" && s.set.Next {
		g.move(g.at+1, 1)
	}
}

var ratingKeys = map[gui.KeyCode]pics.Rating{gui.Key0: "0", gui.KeyKP0: "0", gui.Key1: "1", gui.KeyKP1: "1",
	gui.Key2: "2", gui.KeyKP2: "2", gui.KeyX: pics.Unrated}

// common treats the keys that the grid and the photo screen share.
func (g *grid) common(s *state, w *gui.Window, e *gui.Event) bool {
	if r, ok := ratingKeys[e.KeyCode]; ok {
		g.rate(s, w, r)
		return true
	}
	switch e.KeyCode {
	case gui.KeyN:
		s.set.Next = !s.set.Next
		s.save(w)
	case gui.KeyT:
		i, ok := g.selected()
		switch why := s.why(i); {
		case !ok || g.held(s):
		case why != "":
			s.say(i.key + ": " + why)
		case g.bare: // the field is there from the next frame on
			g.bare = false
			w.QueueCommand(func(w *gui.Window) { focusLater(w, "tag") })
		default:
			focusLater(w, "tag")
		}
	case gui.KeyF:
		if !g.find {
			s.push(w, newFind())
		}
	default:
		return false
	}
	return true
}

func (g *grid) key(s *state, w *gui.Window, e *gui.Event) bool {
	if e.Modifiers&chords != 0 {
		return false
	}
	switch to, moves := step(e, 1, g.cols, g.cols*g.page, g.at, len(g.ids)); {
	case e.KeyCode == gui.KeySlash || e.TypedKey == gui.KeySlash:
		focusLater(w, "filter")
	case e.KeyCode == gui.KeyEnter || e.KeyCode == gui.KeyKPEnter:
		g.open(s, w)
	case moves:
		g.move(to, g.cols)
	default:
		return g.common(s, w, e)
	}
	return true
}

func (g *grid) open(s *state, w *gui.Window) {
	if _, ok := g.selected(); ok {
		g.follow = true
		s.push(w, &photo{grid: g})
	}
}

// click selects the capture of a tile. It takes the capture, not the place: leaving a field
// may filter the list just before.
func (g *grid) click(s *state, w *gui.Window, i id) {
	w.ClearFocus()
	if n := slices.Index(g.ids, i); n >= 0 {
		g.at, g.past = n, 0
		if g.clicks.double(w, n) {
			g.open(s, w)
		}
	}
}

func (g *grid) view(s *state, w *gui.Window) gui.View {
	g.refresh(s, w)
	width, height := w.WindowSize()
	if cols := max(1, (width-2*edge-panelWidth)/(tileWidth+gap)); cols != g.cols || height != g.height {
		g.cols, g.height, g.follow = cols, height, true
	}
	g.page = max(1, (height-gridAround+tileHeight/2)/(tileHeight+gap))

	var content []gui.View
	listed := len(g.ids)+len(g.others)+len(g.problems) > 0
	if len(g.ids) == 0 { // why, above the list or in the middle of nothing
		var why []gui.View
		switch {
		case g.err != nil:
			why = []gui.View{g.noted(""), label("press r to try again")}
		case !g.since.IsZero():
			why = []gui.View{g.noted("")}
		case !g.find && len(g.all) == 0:
			why = []gui.View{label("This day has no JPEG or RAW files")}
		default:
			why = []gui.View{label("No captures match the filter"), button("show-all", "show all", func(w *gui.Window) {
				g.filterText = ""
				g.refilter(s, w, pics.Query{})
			})}
		}
		if listed {
			content = append(content, row(why...))
		} else {
			content = append(content, centred(why...))
		}
	}
	if listed {
		content = append(content, g.list(s, w, float32(height-gridAround)))
	}
	return gui.Column(box(gui.FillFill, between, g.filterBar(s, w),
		gui.Row(box(gui.FillFill, gap, gui.Column(box(gui.FillFill, gap, content...)), g.panel(s, w)))))
}

func (g *grid) filterBar(s *state, w *gui.Window) gui.View {
	var content []gui.View
	if g.find {
		options := []gui.SelectOption{gui.NewSelectOption("any", "")}
		for _, c := range g.collections {
			name := cut(w, cmp.Or(c.Title, c.Path), gui.CurrentTheme().TextStyleDef, 100)
			options = append(options, gui.NewSelectOption(name, c.Path))
		}
		content = append(content, label("collection"), gui.Select(gui.SelectCfg{ID: fieldPrefix + "collection", Options: options,
			Selected: []string{g.query.Collection}, NoWrap: true, MinWidth: 130, MaxWidth: 130, Padding: gui.PadVH(2, 8),
			OnSelect: func(v []string, c gui.EventCtx) {
				q := g.query
				q.Collection = v[0]
				g.refilter(s, c.Window, q)
			}, OnKeyDown: onEsc(func() {})}))
	}
	content = append(content, label("rating"))
	chosen := "any"
	if r := g.query.Rating; r != nil {
		chosen = cmp.Or(string(*r), "unrated")
	}
	for _, name := range []string{"any", "unrated", "0", "1", "2"} {
		content = append(content, pick("filter-"+name, name, name == chosen, false, func(w *gui.Window) {
			q := g.query
			q.Rating = nil
			if name != "any" {
				r := pics.Rating(strings.TrimPrefix(name, "unrated"))
				q.Rating = &r
			}
			g.refilter(s, w, q)
		}))
	}
	apply := func(w *gui.Window) {
		if g.filterText != g.query.Tag {
			q := g.query
			q.Tag = g.filterText
			g.refilter(s, w, q)
		}
	}
	count := fmt.Sprintf("%d of %d", len(g.ids), len(g.all))
	if g.find {
		count = fmt.Sprintf("%d%s found", len(g.ids), map[bool]string{true: "+"}[g.more])
	}
	content = append(content, label("tag"), gui.Input(gui.InputCfg{ID: fieldPrefix + "filter", Text: g.filterText, Width: 90,
		Padding:       gui.PadVH(2, 6),
		OnTextChanged: func(t string, _ gui.EventCtx) { g.filterText = t },
		OnEnter:       func(c gui.EventCtx) { apply(c.Window); c.Window.ClearFocus(); c.Consume() },
		OnBlur:        func(c gui.EventCtx) { apply(c.Window) },
		OnKeyDown:     onEsc(func() { g.filterText = g.query.Tag })}), label(count))
	switch {
	case g.wantMore || (g.more && !g.since.IsZero()):
		content = append(content, label(loadingMore))
	case g.more:
		content = append(content, button("more", "more", func(*gui.Window) { g.wantMore = true }))
	}
	return bar(gui.Row(box(gui.FillFit, 6, content...)))
}

// list is the scrolling part: what is wrong with the day, the tiles, the other files.
// height is what it can show.
func (g *grid) list(s *state, w *gui.Window, height float32) gui.View {
	head, rows := len(g.problems), (len(g.ids)+g.cols-1)/g.cols
	size := func(n int) float32 {
		switch {
		case n < head:
			return problemHeight
		case n < head+rows:
			return tileHeight + gap
		}
		return otherHeight
	}
	if g.follow {
		g.follow = false
		if row := g.at / g.cols; row == 0 && float32(head*problemHeight+tileHeight) <= height {
			w.ScrollToIndex(g.listID, 0) // with the problems above the first row
		} else {
			w.ScrollIndexIntoView(g.listID, head+row)
		}
	}
	top := -w.ScrollVerticalOffset(g.listID)
	return gui.VirtualList(gui.VirtualListCfg{ID: g.listID, Sizing: gui.FillFill, MaxHeight: height, FocusDisabled: true,
		SizeBorder: gui.NoBorder, Padding: gui.NoPadding, ItemCount: head + rows + len(g.others),
		ItemHeight: func(n int, _ float32) float32 { return size(n) },
		ItemView: func(n int, _ float32) gui.View {
			var content []gui.View
			switch {
			case n < head:
				style := gui.CurrentTheme().TextStyleWarning
				content = []gui.View{text(cut(w, "! "+g.problems[n], style, float32(g.cols*(tileWidth+gap))), style)}
			case n < head+rows:
				y := float32(head*problemHeight + (n-head)*(tileHeight+gap))
				outside := y+tileHeight <= top || y >= top+height
				first := (n - head) * g.cols
				for i := first; i < min(first+g.cols, len(g.ids)); i++ {
					content = append(content, g.tile(s, w, i, outside))
				}
			default:
				f := g.others[n-head-rows]
				name := cut(w, "other file: "+f.Name, gui.CurrentTheme().TextStyleDef, 350)
				content = []gui.View{label(name + "   " + pics.Size(f.Size)),
					button("other "+f.Name, "save a copy", func(w *gui.Window) { saveCopy(s, w, g.day, f) })}
			}
			line := box(gui.FillFixed, gap, content...)
			line.Height = size(n)
			return gui.Row(line)
		}})
}

func (g *grid) tile(s *state, w *gui.Window, n int, outside bool) gui.View {
	theme := gui.CurrentTheme()
	i := g.ids[n]
	c, m := s.capture(i)
	shot := box(gui.FixedFixed, 0)
	shot.Width, shot.Height, shot.Color, shot.HAlign = shotSize, shotSize, gui.Black, gui.HAlignCenter
	if len(c.Files) > 0 {
		src, err := s.tile(w, i.day, c.Files[0], outside)
		switch {
		case src != "":
			shot.Content = []gui.View{fitted(src, shotSize, shotSize)}
		case err != nil:
			shot.Color = theme.ColorBackground
			shot.Content = []gui.View{label(kinds(c)), text("no preview", theme.TextStyleSecondary)}
		}
	}
	name, fill, border := theme.TextStyleDef, theme.ColorPanel, theme.ColorBorder
	if n == g.at {
		name.Color, fill, border = theme.ColorTextOnSelect, theme.ColorSelect, theme.ColorSelect
	}
	caption := box(gui.FillFill, gap, clip(text(cut(w, i.key, name, shotSize-badgeWidth-3*gap), name)))
	caption.Color, caption.Padding = fill, gui.PadVH(0, gap)
	if b := badge("badge"+strconv.Itoa(n), c, m, n == g.at); b != nil {
		caption.Content = append(caption.Content, b)
	}
	return gui.Column(gui.ContainerCfg{ID: "tile" + strconv.Itoa(n), Sizing: gui.FixedFixed, Width: tileWidth, Height: tileHeight,
		Color: fill, ColorBorder: border, SizeBorder: gui.BorderPx(2), Padding: gui.PadAll(2), Spacing: gui.NoSpacing,
		Content: []gui.View{gui.Column(shot), gui.Row(caption)},
		OnClick: func(e gui.EventCtx) { g.click(s, e.Window, i); e.Consume() }})
}

// badge is the rating at a glance: filled when saved, outlined while not. "!" says that a
// change was refused or that there is a problem, "?" that it is not confirmed; an unrated
// capture with nothing to say has none. On the selected tile the colours are turned round.
func badge(name string, c pics.Capture, m mark, selected bool) gui.View {
	theme := gui.CurrentTheme()
	sign, fill, ink := string(c.Rating), theme.ColorSelect, theme.ColorTextOnSelect
	switch {
	case m == refused:
		sign, fill = sign+"!", theme.ColorError
	case m == lost:
		sign, fill = sign+"?", theme.Cfg.ColorWarning
	case c.Problem != "":
		sign, fill = "!", theme.Cfg.ColorWarning
	case sign == "":
		return nil
	case selected:
		fill, ink = ink, fill
	}
	b := box(gui.FixedFixed, 0)
	b.ID, b.Width, b.Height, b.HAlign = name, badgeWidth, 20, gui.HAlignCenter
	b.Color, b.ColorBorder, b.SizeBorder = fill, fill, gui.BorderPx(1)
	if selected {
		b.ColorBorder = theme.ColorTextOnSelect
	}
	if m == unsaved {
		b.Color, ink = gui.ColorTransparent, b.ColorBorder
	}
	style := theme.TextStyleDef
	style.Color = ink
	b.Content = []gui.View{text(sign, style)}
	return gui.Row(b)
}
