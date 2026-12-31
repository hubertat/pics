package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

const editTimeout = 15 * time.Second // the server waits 5 s for the lock

var lockWait = 2 * time.Second // before a change is sent again; tests shorten it

// mark says how the drawn capture relates to the archive.
type mark int

const (
	saved   mark = iota
	unsaved      // dashed badge
	refused      // red !
	lost         // ?
)

// capture returns what the screens draw: the archive's capture with the waiting changes.
func (s *session) capture(i id) (pics.Capture, mark) {
	c, m := s.confirmed[i].Capture, saved
	if s.failed[i] {
		m = refused
	}
	for _, e := range s.edits {
		switch {
		case e.id != i:
			continue
		case e.lost:
			m = lost
			continue
		}
		c, m = e.apply(c), unsaved
	}
	return c, m
}

// apply returns c as the archive would have it after e: tags are added first, then removed.
func (e edit) apply(c pics.Capture) pics.Capture {
	if e.rating != nil {
		c.Rating = *e.rating
		return c
	}
	c.Tags = slices.Clone(c.Tags)
	for _, t := range e.add {
		if !slices.Contains(c.Tags, t) {
			c.Tags = append(c.Tags, t)
		}
	}
	c.Tags = slices.DeleteFunc(c.Tags, func(t string) bool { return slices.Contains(e.remove, t) })
	return c
}

// why says why the capture cannot be rated or tagged, "" if it can.
func (s *session) why(i id) string {
	readOnly, read := s.readOnly[i.day]
	c, known := s.confirmed[i]
	switch {
	case !read || !known:
		return "loading the day…"
	case readOnly:
		return "the day is read-only"
	}
	return c.Problem
}

func (s *session) status() string {
	n := len(s.edits)
	switch {
	case errors.Is(s.paused, pics.ErrLocked):
		return fmt.Sprintf("archive is busy, %d changes not saved", n)
	case errors.Is(s.paused, app.ErrOffline):
		return fmt.Sprintf("no connection, %d changes not saved", n)
	case s.paused != nil:
		return fmt.Sprintf("paused, %d changes not saved", n)
	case n > 0:
		return fmt.Sprintf("%d unsaved", n)
	}
	return "all saved"
}

// keep stores a capture of a read that began at "at", unless a later read or a save brought one.
func (s *session) keep(i id, c pics.Capture, at time.Time) {
	if !s.confirmed[i].at.After(at) {
		s.confirmed[i] = confirmed{c, at}
	}
}

func (s *session) keepDay(d pics.Day, at time.Time) {
	if !s.dayAt[d.Path].After(at) {
		s.dayAt[d.Path], s.readOnly[d.Path] = at, d.ReadOnly
	}
	for _, c := range d.Captures {
		s.keep(id{d.Path, c.Key}, c, at)
	}
}

// loadDay reads a day into s.confirmed and s.readOnly, then calls done.
func (s *state) loadDay(w *gui.Window, path string, done func(pics.Day, error)) {
	ses, at := s.session, time.Now()
	fetch(s, w, func(ctx context.Context, src app.Source) (pics.Day, error) { return src.Day(ctx, path) },
		func(d pics.Day, err error) {
			if err == nil {
				ses.keepDay(d, at)
			}
			done(d, err)
		})
}

// loadHits reads found captures into s.confirmed, then calls done.
func (s *state) loadHits(w *gui.Window, q pics.Query, done func([]pics.Hit, error)) {
	ses, at := s.session, time.Now()
	fetch(s, w, func(ctx context.Context, src app.Source) ([]pics.Hit, error) { return src.Captures(ctx, q) },
		func(hits []pics.Hit, err error) {
			for _, h := range hits {
				ses.keep(id{h.Day, h.Capture.Key}, h.Capture, at)
			}
			done(hits, err)
		})
}

// rate changes a rating: at once on screen, then in the archive.
func (s *state) rate(w *gui.Window, i id, r pics.Rating) { s.queue(w, edit{id: i, rating: &r}) }

func (s *state) tag(w *gui.Window, i id, add, remove []string) {
	s.queue(w, edit{id: i, add: add, remove: remove})
}

// A rating replaces the last edit of its capture if that is a rating that is not on its way.
func (s *state) queue(w *gui.Window, e edit) {
	if why := s.why(e.id); why != "" {
		s.say(e.key + ": " + why)
		return
	}
	delete(s.failed, e.id)
	s.queued++
	n := len(s.edits) - 1
	for n >= 0 && s.edits[n].id != e.id {
		n--
	}
	if e.rating != nil && n >= 0 && s.edits[n].rating != nil && !s.edits[n].sent {
		s.edits[n].rating = e.rating
	} else {
		s.edits = append(s.edits, e)
	}
	s.act(w)
	s.send(w)
}

// send starts the first waiting change; of a lost one it only reads the day.
func (s *state) send(w *gui.Window) {
	ses := s.session
	if ses.busy || ses.paused != nil || len(ses.edits) == 0 || ses.ctx.Err() != nil {
		return
	}
	ses.busy, ses.edits[0].sent = true, true
	e, since := ses.edits[0], time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(ses.ctx, editTimeout)
		defer cancel()
		var c pics.Capture
		var d pics.Day
		var err error
		switch {
		case e.lost:
			d, err = ses.Day(ctx, e.day)
		case e.rating != nil:
			c, err = ses.SetRating(ctx, e.day, e.key, *e.rating)
		default:
			c, err = ses.EditTags(ctx, e.day, e.key, e.add, e.remove)
		}
		s.later(w, ses, func() {
			ses.busy = false
			if e.lost {
				s.readBack(e, d, since, err)
			} else {
				s.answered(w, e, c, err)
			}
			s.send(w)
			s.finishLeave(w)
		})
	}()
}

func (s *state) answered(w *gui.Window, e edit, c pics.Capture, err error) {
	ses := s.session
	switch {
	case err == nil || errors.Is(err, app.ErrIndex): // saved
		reread := c.Key == "" // but not read back: take what was wanted until the day is read
		if reread {
			c = e.apply(s.confirmed[e.id].Capture)
		}
		s.saves++
		s.confirmed[e.id] = confirmed{c, time.Now()}
		delete(s.failed, e.id)
		if err != nil {
			s.say(err.Error())
		}
		s.edits = s.edits[1:]
		if reread {
			s.loadDay(w, e.day, func(pics.Day, error) {})
		}
	case errors.Is(err, pics.ErrLocked): // definitely not saved
		s.edits[0].sent = false // a newer rating may take its place
		if s.edits[0].tries == 3 {
			s.pause(err)
			return
		}
		s.edits[0].tries++
		s.busy = true
		time.AfterFunc(lockWait, func() {
			s.later(w, ses, func() {
				ses.busy = false
				s.send(w)
			})
		})
	case errors.Is(err, pics.ErrInvalid), errors.Is(err, pics.ErrNotFound), errors.Is(err, pics.ErrConflict):
		s.failed[e.id] = true
		s.say("Not saved: " + e.key + ": " + err.Error())
		s.edits = s.edits[1:]
	default: // it may have been saved
		s.edits[0].lost = true
		if errors.Is(err, app.ErrOffline) {
			s.pause(err)
		}
	}
}

// readBack ends a lost edit with what the archive has now; unread, it stays and pauses.
func (s *state) readBack(e edit, d pics.Day, since time.Time, err error) {
	if err != nil && !errors.Is(err, pics.ErrNotFound) {
		s.pause(err)
		return
	}
	what := "tags"
	if e.rating != nil {
		what = "rating " + cmp.Or(string(*e.rating), "cleared")
	}
	text := "Not confirmed: " + what + " for " + e.key + "."
	if err != nil {
		text += " " + err.Error()
	} else if c, ok := find(d, e.key); !ok {
		s.keepDay(d, since)
		text += " The archive has no such capture."
	} else {
		s.keepDay(d, since)
		s.saves++
		has := cmp.Or(string(c.Rating), "no rating")
		if e.rating == nil {
			has = cmp.Or(strings.Join(c.Tags, ", "), "no tags")
		}
		text += " The archive has " + has + "."
	}
	s.say(text)
	s.edits = s.edits[1:]
}

func find(d pics.Day, key string) (pics.Capture, bool) {
	n := slices.IndexFunc(d.Captures, func(c pics.Capture) bool { return c.Key == key })
	if n < 0 {
		return pics.Capture{}, false
	}
	return d.Captures[n], true
}
