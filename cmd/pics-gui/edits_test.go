package main

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

func shows(t *testing.T, s *state, i id, rating pics.Rating, m mark) {
	t.Helper()
	if c, got := s.capture(i); c.Rating != rating || got != m {
		t.Errorf("%s shows %q mark %d, want %q mark %d", i.key, c.Rating, got, rating, m)
	}
}

func TestRatingShowsUnsavedThenSaved(t *testing.T) {
	f := newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "2")
	shows(t, s, idA, "2", unsaved)
	if got := s.status(); got != "1 unsaved" {
		t.Error(got)
	}
	s.tag(w, idB, []string{"forest"}, []string{"forest"}) // the archive adds, then removes
	if c, _ := s.capture(idB); len(c.Tags) != 0 {
		t.Error("tags", c.Tags)
	}
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	shows(t, s, idA, "2", saved)
	if got := s.status(); got != "all saved" {
		t.Error(got)
	}
}

func TestRefusedRatingShowsOldValue(t *testing.T) {
	for _, refusal := range []error{pics.ErrInvalid, pics.ErrNotFound, pics.ErrConflict} {
		f := newFake()
		f.answers = []error{refusal}
		w, s := start(t, f, &fakeScreen{}, 800, 600)
		s.rate(w, idA, "2")
		until(t, w, func() bool { return len(s.edits) == 0 })
		shows(t, s, idA, "0", refused)
		if want := "Not saved: A: " + refusal.Error(); s.message != want {
			t.Errorf("message %q, want %q", s.message, want)
		}
		if err := w.TestClick("dismiss"); err != nil || s.message != "" {
			t.Fatal(err, s.message)
		}
		shows(t, s, idA, "0", saved)
	}

	f := newFake()
	f.hold, f.answers = make(chan struct{}), []error{pics.ErrConflict}
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "1")
	s.rate(w, idA, "2")
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	shows(t, s, idA, "2", saved) // no red ! over the newer value
}

func TestLostAnswerIsReadNotRepeated(t *testing.T) {
	for _, c := range []struct{ loss, unread error }{
		{app.ErrOffline, nil}, {context.DeadlineExceeded, nil}, {context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		f := newFake()
		f.hold, f.answers = make(chan struct{}), []error{c.loss}
		w, s := start(t, f, &fakeScreen{}, 800, 600)
		s.rate(w, idA, "2")
		until(t, w, func() bool { return len(f.calls("rate")) == 1 })
		f.mu.Lock()
		f.captures[0].Rating, f.dayErr = "1", c.unread // another client, after our change
		f.mu.Unlock()
		close(f.hold)
		if c.loss == app.ErrOffline || c.unread != nil {
			until(t, w, func() bool { return s.paused != nil })
			idle(w)
			shows(t, s, idA, "0", lost) // still to be read
			f.mu.Lock()
			f.dayErr = nil
			f.mu.Unlock()
			press(w, gui.KeyR)
		}
		until(t, w, func() bool { return len(s.edits) == 0 })
		shows(t, s, idA, "1", saved)
		if want := "Not confirmed: rating 2 for A. The archive has 1."; s.message != want {
			t.Errorf("%v: message %q", c, s.message)
		}
		if got := f.calls("rate"); len(got) != 1 {
			t.Errorf("%v: sent %q", c, got)
		}
	}
}

func TestLockedThreeTimesThenPaused(t *testing.T) {
	defer func(d time.Duration) { lockWait = d }(lockWait)
	lockWait = time.Millisecond
	f := newFake()
	f.answers = []error{pics.ErrLocked, pics.ErrLocked, pics.ErrLocked, pics.ErrLocked}
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "2")
	until(t, w, func() bool { return s.paused != nil })
	idle(w)
	if got := f.calls("rate"); len(got) != 4 {
		t.Errorf("sent %d times, want once and three repeats", len(got))
	}
	shows(t, s, idA, "2", unsaved)
	if got := s.status(); got != "archive is busy, 1 changes not saved" {
		t.Error(got)
	}
	if err := w.TestClick("retry"); err != nil {
		t.Fatal(err)
	}
	until(t, w, func() bool { return len(s.edits) == 0 })
	shows(t, s, idA, "2", saved)
}

func TestIndexWarningIsSaved(t *testing.T) {
	for _, c := range []struct {
		noCapture bool
		dayErr    error
	}{{}, {noCapture: true}, {true, app.ErrOffline}} {
		f := newFake()
		f.answers = []error{app.ErrIndex}
		w, s := start(t, f, &fakeScreen{}, 800, 600)
		if c.noCapture {
			s.library.Source = noCapture{f}
		}
		f.dayErr = c.dayErr
		s.rate(w, idA, "2")
		until(t, w, func() bool { return len(s.edits) == 0 })
		idle(w)
		shows(t, s, idA, "2", saved)
		if s.message != app.ErrIndex.Error() {
			t.Errorf("message %q", s.message)
		}
		if reads := len(f.calls("day")) - 1; c.noCapture != (reads == 1) {
			t.Errorf("%v: read %d times", c, reads)
		}
	}
}

type noCapture struct{ *fake }

func (n noCapture) SetRating(ctx context.Context, day, key string, r pics.Rating) (pics.Capture, error) {
	_, err := n.fake.SetRating(ctx, day, key, r)
	return pics.Capture{}, err
}

func TestOfflineKeepsUnsentInOrder(t *testing.T) {
	f := newFake()
	f.hold, f.answers, f.tagsErr = make(chan struct{}), []error{app.ErrOffline}, app.ErrOffline
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "1")
	s.rate(w, idB, "2")
	s.tag(w, idA, []string{"forest"}, nil)
	close(f.hold)
	until(t, w, func() bool { return s.paused != nil })
	s.rate(w, idB, "1")
	idle(w)
	if got := f.calls("rate"); len(got) != 1 || len(s.edits) != 3 {
		t.Fatalf("sent %q with %d waiting while offline", got, len(s.edits))
	}
	before := len(f.calls(""))
	f.mu.Lock()
	f.tagsErr = nil
	f.mu.Unlock()
	press(w, gui.KeyR)
	until(t, w, func() bool { return len(s.edits) == 0 })
	want := []string{"tags", "day", "rate B 1", "tag A forest"}
	if got := f.calls("")[before:]; !slices.Equal(got, want) {
		t.Errorf("after reconnecting %q, want %q", got, want)
	}
}

func TestOneAutomaticTry(t *testing.T) {
	f := newFake()
	f.answers, f.tagsErr = []error{app.ErrOffline}, app.ErrOffline
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "2")
	until(t, w, func() bool { return s.paused != nil })
	idle(w)
	if got := f.calls("tags"); len(got) != 0 {
		t.Fatal("tried without the user")
	}
	for range 3 {
		press(w, gui.KeyJ)
		idle(w)
	}
	if got := f.calls("tags"); len(got) != 1 {
		t.Fatalf("%d automatic tries, want 1", len(got))
	}
	var answer error
	s.loadDay(w, testDay, func(_ pics.Day, err error) { answer = err })
	until(t, w, func() bool { return answer != nil })
	if got := f.calls("day"); len(got) != 1 || answer != app.ErrOffline {
		t.Fatal("asked while offline", got, answer)
	}
	f.mu.Lock()
	f.tagsErr = context.DeadlineExceeded
	f.mu.Unlock()
	press(w, gui.KeyR)
	idle(w)
	if s.paused != app.ErrOffline {
		t.Error("paused:", s.paused)
	}
	if got := f.calls("tags"); len(got) != 2 {
		t.Fatalf("%d tries after r, want 2", len(got))
	}
}

func TestMergesOnlyLastUnsentRating(t *testing.T) {
	f := newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "1") // on its way at once
	s.rate(w, idA, "2")
	s.rate(w, idA, "0") // takes the place of 2
	s.tag(w, idA, []string{"x"}, nil)
	s.rate(w, idA, "1") // the last edit of A is not a rating
	s.rate(w, idB, "1")
	s.rate(w, idB, "2") // takes the place of 1
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	want := []string{"rate A 1", "rate A 0", "tag A x", "rate A 1", "rate B 2"}
	if got := slices.DeleteFunc(f.log, func(c string) bool { return c == "day" }); !slices.Equal(got, want) {
		t.Errorf("sent %q, want %q", got, want)
	}
}

func TestOldAnswerKeepsNewerKey(t *testing.T) {
	f := newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)

	// The answer to the first key arrives while the second is on its way.
	s.rate(w, idA, "1")
	s.rate(w, idA, "2")
	f.hold <- struct{}{}
	until(t, w, func() bool { return len(s.edits) == 1 })
	shows(t, s, idA, "2", unsaved)

	// A day read before a save arrives after it.
	f.dayHold = make(chan struct{})
	read := false
	s.loadDay(w, testDay, func(pics.Day, error) { read = true })
	until(t, w, func() bool { return len(f.calls("day")) == 2 })
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	s.keep(idA, s.confirmed[idA].Capture, time.Now()) // a fresh read, before the old one arrives
	close(f.dayHold)
	until(t, w, func() bool { return read })
	shows(t, s, idA, "2", saved)
}

func TestAnswerAfterEsc(t *testing.T) {
	f := newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.push(w, &fakeScreen{})
	press(w, gui.Key2)
	press(w, gui.KeyEscape)
	if len(s.screens) != 1 {
		t.Fatalf("%d screens", len(s.screens))
	}
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
	shows(t, s, idA, "2", saved)
}

func TestDigitsInTextFieldDoNotRate(t *testing.T) {
	f := newFake()
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	w.FrameFn()
	if err := w.TestKey(fieldPrefix+"tag", gui.Key2, 0); err != nil {
		t.Fatal(err)
	}
	if len(s.edits) != 0 {
		t.Fatal("rated from a text field")
	}
	w.ClearFocus()
	press(w, gui.Key2)
	shows(t, s, idA, "2", unsaved)
}

func TestReadOnlyAndProblemsAreNotChanged(t *testing.T) {
	f := newFake()
	f.captures[1].Problem = "more than one JPEG"
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idB, "2")
	if len(s.edits) != 0 || s.message != "B: more than one JPEG" {
		t.Error(s.edits, s.message)
	}
	s.readOnly[testDay] = true
	s.tag(w, idA, []string{"x"}, nil)
	if len(s.edits) != 0 || s.message != "A: the day is read-only" {
		t.Error(s.edits, s.message)
	}
}

// What was read back counts from when its read began, not from when it arrived.
func TestReadBackIsAsOldAsItsRead(t *testing.T) {
	w, s := start(t, newFake(), &fakeScreen{}, 800, 600)
	day := func(r pics.Rating) pics.Day {
		return pics.Day{Path: testDay, Captures: []pics.Capture{{Key: "A", Rating: r}}}
	}
	for _, later := range []bool{false, true} {
		since := time.Now() // the read-back begins
		if later {
			s.keepDay(day("0"), time.Now()) // began after it, answered first
		}
		s.edits = []edit{{id: idA, lost: true}}
		s.readBack(s.edits[0], day("1"), since, nil)
		c, _ := s.capture(idA)
		if at := s.confirmed[idA].at; !later && (c.Rating != "1" || !at.Equal(since)) || later && (c.Rating != "0" || !at.After(since)) {
			t.Fatal(later, c.Rating, at.Sub(since))
		}
	}
	w.FrameFn()
}
