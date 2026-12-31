package main

import (
	"fmt"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
)

// photo shows the selected capture of its grid, large.
type photo struct {
	*grid
	shown id
	since time.Time // when shown was selected
}

func (p *photo) title() string {
	i, ok := p.selected()
	if !ok {
		return ""
	}
	title := fmt.Sprintf("%s · %d of %d", i.key, p.at+1, len(p.ids))
	if p.more {
		title += "+"
	}
	return title
}

func (*photo) help() string {
	return "arrows photo · 0 1 2 x rate · t tag · p panel · n next after rating · Esc back · r reload"
}

func (p *photo) key(s *state, w *gui.Window, e *gui.Event) bool {
	if e.Modifiers&chords != 0 {
		return false
	}
	if to, ok := step(e, 1, 1, 10, p.at, len(p.ids)); ok {
		p.move(to, 1)
		return true
	}
	if e.KeyCode == gui.KeyP {
		p.bare = !p.bare
		return true
	}
	return p.common(s, w, e)
}

func (p *photo) view(s *state, w *gui.Window) gui.View {
	p.refresh(s, w)
	width, height := w.WindowSize()
	boxWidth, boxHeight := float32(width-2*edge), float32(height-around)
	if !p.bare {
		boxWidth -= panelWidth + gap
	}
	frame := box(gui.FillFill, gap)
	frame.Color, frame.HAlign, frame.Clip = gui.Black, gui.HAlignCenter, true
	if i, ok := p.selected(); ok {
		if i != p.shown {
			p.shown, p.since = i, time.Now()
			time.AfterFunc(slow, w.InvalidateLayout)
		}
		c, m := s.capture(i)
		src, err := s.photo(w, p.at, len(p.ids), p.dir, func(n int) (string, pics.File) {
			c, _ := s.capture(p.ids[n])
			return p.ids[n].day, c.Files[0]
		})
		white := gui.CurrentTheme().TextStyleDef
		white.Color = gui.White
		line := func(t string) gui.View { return text(cut(w, t, white, boxWidth-2*gap), white) }
		switch {
		case src != "":
			frame.Content = []gui.View{fitted(src, boxWidth, boxHeight)}
		case err != nil:
			frame.Content = []gui.View{line(kinds(c)), line("no preview: " + err.Error())}
		case time.Since(p.since) >= slow:
			frame.Content = []gui.View{line("loading…")}
		}
		// Without the panel the rating is shown on the photo.
		if b := badge("badge", c, m, false); b != nil && p.bare {
			corner := box(gui.FitFit, 0, b)
			corner.Float, corner.FloatAnchor, corner.FloatTieOff = true, gui.FloatTopRight, gui.FloatTopRight
			corner.FloatOffsetX, corner.FloatOffsetY = -8, 8
			frame.Content = append(frame.Content, gui.Row(corner))
		}
	}
	content := []gui.View{gui.Column(frame)}
	if !p.bare {
		content = append(content, p.panel(s, w))
	}
	return gui.Row(box(gui.FillFill, gap, content...))
}
