// Package tui is the terminal user interface of pics.
package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// wide is the width from which the details stand beside the list.
const wide = 72

type screen int

const (
	collections screen = iota
	days
	captures
)

// mode is what the last line is taking from the keyboard.
type mode int

const (
	browsing mode = iota
	filtering
	tagging
)

// answer is the result of a load; req tells which request it answers.
type answer[T any] struct {
	req int
	v   T
	err error
}

type (
	rowsMsg  = answer[[]row] // of collections or days
	dayMsg   = answer[pics.Day]
	tagsMsg  = answer[[]pics.TagCount]
	savedMsg struct {
		seq            int
		day, key, what string
		capture        pics.Capture
		err            error
	}
)

func fetch[T any](req int, get func() (T, error)) tea.Cmd {
	return func() tea.Msg {
		v, err := get()
		return answer[T]{req, v, err}
	}
}

type model struct {
	ctx                context.Context
	app                *app.App
	width, height      int
	screen             screen
	lists              [3]list // by screen
	collection         string  // the open collection
	dayPath            string  // the open day
	day                pics.Day
	showDetails        bool // details over the whole width instead of the list
	req, tagReq, saves int  // numbers of the newest load, tag load and change
	loading            bool
	status, tagKey     string
	mode               mode
	input              textinput.Model
	applied            map[[2]string]int // by day and key: the newest change that is shown
	saving             chan struct{}     // closed when the newest change has been written
}

// Run starts the TUI on the app and blocks until it quits.
func Run(ctx context.Context, a *app.App) error {
	m := newModel(ctx, a)
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	if err == nil {
		<-m.saving // the caller closes the archive: finish what was started before quitting
	}
	return err
}

func newModel(ctx context.Context, a *app.App) *model {
	in := textinput.New()
	in.ShowSuggestions = true
	styles := in.Styles()
	styles.Cursor.Blink = false
	in.SetStyles(styles)
	in.Focus()
	m := &model{ctx: ctx, app: a, input: in, applied: map[[2]string]int{}, saving: make(chan struct{})}
	close(m.saving)
	return m
}

func (m *model) Init() tea.Cmd { return m.load() }

// load asks for the current screen; answers to earlier requests are dropped from now on.
func (m *model) load() tea.Cmd {
	m.req++
	m.loading = true
	collection, day := m.collection, m.dayPath
	switch m.screen {
	case days:
		return fetch(m.req, func() ([]row, error) { return dayRows(m.app.Days(m.ctx, collection)) })
	case captures:
		return fetch(m.req, func() (pics.Day, error) { return m.app.Day(m.ctx, day) })
	}
	return fetch(m.req, func() ([]row, error) { return collectionRows(m.app.Collections(m.ctx)) })
}

func (m *model) loaded(req int, err error) bool {
	if req != m.req {
		return false
	}
	m.loading = false
	if err != nil {
		m.status = err.Error()
	}
	return err == nil
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(1, msg.Width-6)) // room for the prompt and the cursor
	case tea.KeyPressMsg:
		cmd = m.press(msg)
	case rowsMsg:
		if m.loaded(msg.req, msg.err) {
			m.lists[m.screen].set(msg.v)
		}
	case dayMsg:
		if m.loaded(msg.req, msg.err) {
			m.day = msg.v
			m.lists[captures].set(captureRows(m.day.Captures))
		}
	case tagsMsg:
		switch {
		case msg.req != m.tagReq:
		case msg.err != nil:
			m.status = msg.err.Error()
		case m.mode == tagging:
			m.suggest(msg.v)
		}
	case savedMsg:
		cmd = m.saved(msg)
	default: // a paste
		if m.mode != browsing {
			cmd = m.edit(msg)
		}
	}
	return m, cmd
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch {
	case key == "ctrl+c":
		return tea.Quit
	case m.mode != browsing:
		return m.typing(msg)
	}
	l, page := &m.lists[m.screen], max(1, m.height-2)
	l.move(map[string]int{"up": -1, "k": -1, "down": 1, "j": 1,
		"pgup": -page, "pgdown": page, "g": -len(l.shown), "G": len(l.shown)}[key])
	switch {
	case key == "q", key == "esc" && l.filter == "" && m.screen == collections:
		return tea.Quit
	case key == "esc" && l.filter != "":
		l.setFilter("")
	case key == "esc":
		return m.open(m.screen - 1)
	case key == "enter":
		return m.enter()
	case key == "/":
		m.showDetails = false // the filter works on the list
		m.ask(filtering, "/", l.filter)
		m.input.SetSuggestions(nil)
	case m.screen != captures:
	case key == "t":
		return m.tag()
	case key == "r":
		m.status = ""
		return m.load()
	case key == "tab":
		m.showDetails = !m.showDetails
	case len(key) == 1 && strings.Contains("012x", key):
		return m.rate(pics.Rating(strings.TrimPrefix(key, "x")))
	}
	return nil
}

func (m *model) open(s screen) tea.Cmd {
	m.screen, m.status, m.showDetails = s, "", false
	return m.load()
}

func (m *model) enter() tea.Cmd {
	r, ok := m.lists[m.screen].selected()
	if !ok || m.screen == captures {
		return nil
	}
	if m.screen == collections {
		m.collection, m.lists[days] = r.key, list{}
	} else {
		m.dayPath, m.day, m.lists[captures] = r.key, pics.Day{}, list{}
	}
	return m.open(m.screen + 1)
}

func (m *model) ask(mode mode, prompt, value string) {
	m.mode, m.input.Prompt = mode, prompt
	m.input.SetValue(value)
	m.input.CursorEnd()
}

func (m *model) typing(msg tea.KeyPressMsg) (cmd tea.Cmd) {
	switch msg.String() {
	case "tab":
		// The whole tag, not only its rest: tags differ by case.
		// After a paste the suggestion is still that of the text before.
		s := m.input.CurrentSuggestion()
		if s != "" && strings.HasPrefix(strings.ToLower(s), strings.ToLower(m.input.Value())) {
			m.input.SetValue(s)
			m.input.CursorEnd()
		}
		return nil
	default:
		return m.edit(msg)
	case "esc":
		if m.mode == filtering {
			m.lists[m.screen].setFilter("")
		}
	case "enter":
		value := strings.TrimSpace(m.input.Value())
		if m.mode == tagging && value != "" {
			add, remove := []string{value}, []string(nil)
			if name, ok := strings.CutPrefix(value, "-"); ok {
				add, remove = nil, []string{name}
			}
			day, key := m.dayPath, m.tagKey
			cmd = m.save(key, "tag "+value, func() (pics.Capture, error) {
				return m.app.EditTags(m.ctx, day, key, add, remove)
			})
		}
	}
	m.mode = browsing
	return cmd
}

func (m *model) edit(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.mode == filtering {
		m.lists[m.screen].setFilter(m.input.Value())
	}
	return cmd
}

func (m *model) capture(key string) *pics.Capture {
	i := slices.IndexFunc(m.day.Captures, func(c pics.Capture) bool { return c.Key == key })
	if i < 0 {
		return nil
	}
	return &m.day.Captures[i]
}

func (m *model) rate(r pics.Rating) tea.Cmd {
	sel, ok := m.lists[captures].selected()
	if !ok {
		return nil
	}
	day := m.dayPath
	return m.save(sel.key, "rating "+cmp.Or(string(r), "-"), func() (pics.Capture, error) {
		return m.app.SetRating(m.ctx, day, sel.key, r)
	})
}

func (m *model) tag() tea.Cmd {
	sel, ok := m.lists[captures].selected()
	if !ok {
		return nil
	}
	m.tagKey = sel.key
	m.ask(tagging, "tag: ", "")
	m.suggest(nil)
	m.tagReq++
	return fetch(m.tagReq, func() ([]pics.TagCount, error) { return m.app.Tags(m.ctx) })
}

// suggest offers all tags, and after "-" those of the capture being tagged.
func (m *model) suggest(all []pics.TagCount) {
	var s []string
	for _, t := range all {
		s = append(s, t.Tag)
	}
	if c := m.capture(m.tagKey); c != nil {
		for _, t := range c.Tags {
			s = append(s, "-"+t)
		}
	}
	m.input.SetSuggestions(s)
}

// save writes one change after the earlier ones, so that the last key pressed is what stays.
func (m *model) save(key, what string, change func() (pics.Capture, error)) tea.Cmd {
	m.status = ""
	m.saves++
	msg := savedMsg{seq: m.saves, day: m.dayPath, key: key, what: what}
	before, done := m.saving, make(chan struct{})
	m.saving = done
	return func() tea.Msg {
		<-before
		defer close(done)
		msg.capture, msg.err = change()
		return msg
	}
}

func (m *model) saved(msg savedMsg) tea.Cmd {
	id := [2]string{msg.day, msg.key}
	if msg.seq < m.applied[id] {
		return nil // a later change of this capture is already shown
	}
	target := msg.key + " " + msg.what
	if msg.day != m.dayPath {
		target = msg.day + "/" + target
	}
	if msg.err != nil && !errors.Is(msg.err, app.ErrIndex) {
		m.status = target + ": " + msg.err.Error()
		return nil
	}
	m.applied[id] = msg.seq
	switch {
	case msg.err != nil:
		m.status = target + " " + msg.err.Error()
	case msg.day == m.dayPath:
		m.status = "saved"
	}
	// A zero Key means saved, but not read back.
	readBack := msg.capture.Key != ""
	if c := m.capture(msg.key); c != nil && readBack && msg.day == m.day.Path {
		*c = msg.capture
		m.lists[captures].set(captureRows(m.day.Captures))
	}
	// A load under way may bring the old value, and the other screens count ratings.
	if !readBack || m.loading || m.screen != captures {
		return m.load()
	}
	return nil
}

func (m *model) View() tea.View {
	l := &m.lists[m.screen]
	title := [...]string{"Collections", m.collection, m.collection + " / " + path.Base(m.dayPath)}[m.screen]
	if l.filter != "" {
		title += "  /" + l.filter
	}
	height := max(0, m.height-2) // the title and the last line
	var body []string
	switch {
	case m.screen == captures && m.showDetails:
		body = box(m.details(m.width), m.width, height)
	case m.screen == captures && m.width >= wide:
		_, natural := l.widths()
		w := min(natural, m.width/2)
		body = l.view(w, height)
		for i, s := range box(m.details(m.width-w-2), m.width-w-2, height) {
			body[i] += "  " + s
		}
	default:
		body = l.view(m.width, height)
	}

	// The last line: the input while typing, else the status, the load or the keys.
	last := clean(m.status)
	switch {
	case m.mode != browsing:
		last = m.input.View()
	case last != "":
		// An error ends with its cause: a long one loses its middle.
		if over := ansi.StringWidth(last) - m.width; over > 0 {
			last = ansi.Truncate(last, m.width/3, "…") + ansi.TruncateLeft(last, over+m.width/3, "")
		}
	case m.loading:
		last = "loading…"
	case m.screen == collections:
		last = "enter open  / filter  q quit"
	case m.screen == days:
		last = "enter open  / filter  esc back  q quit"
	case m.width < wide:
		last = "0-2 x rate  t tag  tab details  q quit"
	default:
		last = "0-2 x rate  t tag  tab details  / filter  r reload  esc back  q quit"
	}

	lines := append(box([]string{title}, m.width, 1), body...)
	v := tea.NewView(strings.Join(append(lines, fit(last, m.width)), "\n"))
	v.AltScreen = true
	return v
}

func (m *model) details(width int) (lines []string) {
	sel, ok := m.lists[captures].selected()
	c := m.capture(sel.key)
	if !ok || c == nil {
		return nil
	}
	add := func(s string) {
		lines = append(lines, strings.Split(ansi.Wrap(clean(s), width, ""), "\n")...)
	}
	add(c.Key)
	if c.Problem != "" {
		add("problem: " + c.Problem)
	}
	add("rating: " + cmp.Or(string(c.Rating), "-"))
	add("tags: " + strings.Join(c.Tags, ", "))
	if m.day.ReadOnly {
		add("read-only day")
	}
	for _, p := range m.day.Problems {
		add("day problem: " + p)
	}
	for _, f := range c.Files {
		add(f.Name + "  " + pics.Size(f.Size))
		if digest := "  " + cmp.Or(string(f.Digest), "no digest"); m.showDetails {
			add(digest)
		} else {
			lines = append(lines, digest) // cut where it does not fit; Tab shows all of it
		}
		if !f.Exif.Taken.IsZero() {
			add("  taken " + f.Exif.Taken.Format("2006-01-02 15:04:05"))
		}
		if camera := strings.TrimSpace(f.Exif.Make + " " + f.Exif.Model); camera != "" {
			add("  " + camera)
		}
	}
	if n := len(m.day.Others); n > 0 {
		add(fmt.Sprintf("other files in the day: %d", n))
	}
	return lines
}

func collectionRows(infos []pics.CollectionInfo, err error) (rows []row, _ error) {
	for _, c := range infos {
		dates := c.First
		if c.Last != c.First {
			dates += "…" + c.Last
		}
		rows = append(rows, row{c.Path, c.Path + " " + c.Title, []string{c.Path, dates, fmt.Sprintf("%d days", c.Days),
			fmt.Sprintf("%d captures", c.Captures), fmt.Sprintf("%d unrated", c.Unrated), c.Title}})
	}
	return rows, err
}

func dayRows(infos []pics.DayInfo, err error) (rows []row, _ error) {
	for _, d := range infos {
		name := path.Base(d.Path)
		match := d.Date + " " + name + " " + d.Title
		if len(d.Problems) > 0 {
			name += " !"
		}
		rows = append(rows, row{d.Path, match, []string{d.Date, name,
			fmt.Sprintf("%d captures", d.Captures), fmt.Sprintf("%d unrated", d.Unrated), d.Title}})
	}
	return rows, err
}

func captureRows(cs []pics.Capture) []row {
	rows := make([]row, len(cs))
	for i, c := range cs {
		var kinds []string
		for _, f := range c.Files {
			kinds = append(kinds, map[pics.Kind]string{pics.JPEG: "JPG", pics.RAW: "RAW"}[pics.KindOf(f.Name)])
		}
		kind := strings.Join(kinds, "+")
		if c.Problem != "" {
			kind += " !"
		}
		tags := strings.Join(c.Tags, ",")
		rows[i] = row{c.Key, c.Key + " " + tags, []string{c.Key, kind, cmp.Or(string(c.Rating), "-"), tags}}
	}
	return rows
}
