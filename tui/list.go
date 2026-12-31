package tui

import (
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// row is one item of a list; match is what the filter searches.
type row struct {
	key, match string
	cells      []string
}

type list struct {
	rows, shown    []row
	filter, key    string // key is that of the last selected row, also while none is shown
	cursor, offset int
}

func (l *list) set(rows []row) {
	l.rows = rows
	l.setFilter(l.filter)
}

// setFilter also keeps the cursor on its row, as long as that is shown.
func (l *list) setFilter(filter string) {
	l.filter, l.shown = filter, nil
	for _, r := range l.rows {
		if strings.Contains(strings.ToLower(r.match), strings.ToLower(filter)) {
			l.shown = append(l.shown, r)
		}
	}
	if i := slices.IndexFunc(l.shown, func(r row) bool { return r.key == l.key }); i >= 0 {
		l.cursor = i
	}
	l.move(0)
}

func (l *list) selected() (row, bool) {
	if l.cursor < len(l.shown) {
		return l.shown[l.cursor], true
	}
	return row{}, false
}

func (l *list) move(n int) {
	l.cursor = max(0, min(l.cursor+n, len(l.shown)-1))
	if r, ok := l.selected(); ok {
		l.key = r.key
	}
}

// widths are those of the columns when nothing is cut, and of a whole line then.
func (l *list) widths() (w []int, total int) {
	for _, r := range l.rows {
		w = append(w, make([]int, max(0, len(r.cells)-len(w)))...)
		for i, c := range r.cells {
			w[i] = max(w[i], ansi.StringWidth(clean(c)))
		}
	}
	for _, n := range w {
		total += n + 2 // the cursor mark, or the gap before a column
	}
	return w, total
}

// view returns exactly height lines of width cells, with the cursor among them.
func (l *list) view(width, height int) []string {
	l.offset = min(l.offset, max(0, len(l.shown)-height))
	l.offset = max(min(l.offset, l.cursor), l.cursor-height+1)
	w, total := l.widths()
	// The name in the first column gives way; the free text is last and is cut at the edge.
	if total > width && len(w) > 0 {
		w[0] = max(min(w[0], 16), w[0]-total+width)
	}
	var lines []string
	for i := l.offset; i < len(l.shown) && len(lines) < height; i++ {
		line := "  "
		if i == l.cursor {
			line = "> "
		}
		for j, c := range l.shown[i].cells {
			if j > 0 {
				line += "  "
			}
			line += fit(clean(c), w[j])
		}
		lines = append(lines, strings.TrimRight(line, " ")) // padding must not end in "…"
	}
	return box(lines, width, height)
}

// clean keeps data from breaking the layout: control characters become spaces.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// fit cuts or pads s to exactly width terminal cells.
func fit(s string, width int) string {
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

// box cuts or pads lines to exactly height lines of width cells.
func box(lines []string, width, height int) []string {
	height = max(0, height)
	out := append(slices.Clone(lines), make([]string, height)...)[:height]
	for i := range out {
		out[i] = fit(clean(out[i]), width)
	}
	return out
}
