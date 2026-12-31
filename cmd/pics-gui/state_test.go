package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
)

func TestCloseWaitsForEditsAndJob(t *testing.T) {
	for _, button := range []string{"", "leave-stop", "leave-anyway"} {
		f := newFake()
		f.hold = make(chan struct{})
		sc := &fakeScreen{}
		w, s := start(t, f, sc, 800, 600)
		s.rate(w, idA, "2")
		s.rate(w, idB, "2")
		release, ended := make(chan struct{}), false
		run := func(ctx context.Context, _ *job) func() {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return func() { ended = true }
		}
		if !s.startJob(w, sc, "importing", run) || s.startJob(w, sc, "verifying", run) {
			t.Fatal("want one job at a time")
		}

		gui.DispatchCloseRequest(w)
		w.FrameFn()
		press(w, gui.Key2) // keys wait while the dialog is open
		if w.CloseRequested() || !w.DialogIsVisible() || len(s.edits) != 2 {
			t.Fatal("closed, no dialog, or a key got through", len(s.edits))
		}
		press(w, gui.KeyEscape) // stays open
		if w.DialogIsVisible() || w.CloseRequested() || s.leaving != nil {
			t.Fatal("Esc does not cancel the close")
		}
		gui.DispatchCloseRequest(w)
		w.FrameFn()
		if button != "" {
			ids := w.ResolveID(button)
			if len(ids) != 1 {
				t.Fatal(button, ids)
			}
			if err := w.TestClick(ids[0]); err != nil {
				t.Fatal(err)
			}
		}
		switch button {
		case "":
			close(f.hold)
			until(t, w, func() bool { return len(s.edits) == 0 })
			idle(w)
			if w.CloseRequested() {
				t.Fatal("closed with a job running")
			}
			close(release)
		case "leave-stop":
			until(t, w, func() bool { return ended })
			if w.CloseRequested() {
				t.Fatal("closed with a change waiting")
			}
			close(f.hold)
		}
		until(t, w, w.CloseRequested)
		s.closing.Wait()
		if f.closed != 1 {
			t.Errorf("%q: library closed %d times", button, f.closed)
		}
		if button == "leave-anyway" {
			close(f.hold)
			idle(w)
			if got := f.calls("rate"); len(got) != 1 {
				t.Errorf("sent after quitting: %q", got)
			}
		}
	}
}

func TestOtherLibraryWaitsForEdits(t *testing.T) {
	f, other := newFake(), newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	s.rate(w, idA, "2")
	s.open = open(other)
	opened := false
	s.connect(w, settings{Server: "photos"}, func(error) { opened = true })
	idle(w)
	if opened || !w.DialogIsVisible() {
		t.Fatal("opened with a change waiting")
	}
	close(f.hold)
	until(t, w, func() bool { return opened })
	s.closing.Wait()
	if s.Source != other || f.closed != 1 || w.DialogIsVisible() {
		t.Error("the old library stays", f.closed)
	}
	var kept settings
	if err := gui.LoadSettings(w, &kept); err != nil || kept != (settings{Server: "photos"}) {
		t.Error(kept, err)
	}
}

func TestNewWorkAsksAgainBeforeHandOver(t *testing.T) {
	for _, keep := range []bool{false, true} {
		f, other := newFake(), newFake()
		f.hold = make(chan struct{})
		w, s := start(t, f, &fakeScreen{}, 800, 600)
		slow := make(chan struct{})
		s.open = func(ctx context.Context, set settings) (*library, error) {
			<-slow
			return open(other)(ctx, set)
		}
		var results []error
		s.connect(w, settings{}, func(err error) { results = append(results, err) })
		s.rate(w, idA, "2") // while the other one opens
		close(slow)
		until(t, w, w.DialogIsVisible)
		if s.Source != f || len(results) != 0 {
			t.Fatal("handed over with a change waiting")
		}
		if keep {
			press(w, gui.KeyEscape)
			s.closing.Wait()
			if s.Source != f || other.closed != 1 || len(results) != 1 || results[0] == nil {
				t.Error("kept:", s.Source != f, other.closed, results)
			}
		}
		close(f.hold)
		until(t, w, func() bool { return len(results) == 1 && !s.waiting() })
		if !keep && (s.Source != other || results[0] != nil) {
			t.Error("not handed over", results)
		}
	}
}

// Consent to drop one change does not cover the next one, though there is again only one.
func TestConsentDoesNotCoverLaterWork(t *testing.T) {
	f, other := newFake(), newFake()
	f.hold = make(chan struct{})
	w, s := start(t, f, &fakeScreen{}, 800, 600)
	release := make(chan struct{})
	s.open = func(ctx context.Context, set settings) (*library, error) {
		<-release
		return open(other)(ctx, set)
	}
	s.rate(w, idA, "2")
	s.connect(w, settings{}, func(error) {})
	w.FrameFn()
	click(t, w, "leave-anyway")
	f.hold <- struct{}{} // the first is saved
	until(t, w, func() bool { return len(s.edits) == 0 })
	s.rate(w, idB, "2")
	close(release)
	until(t, w, func() bool { return w.DialogIsVisible() || s.Source == other })
	if s.Source != f {
		t.Fatal("the new change is dropped unasked")
	}
	press(w, gui.KeyEscape)
	close(f.hold)
	until(t, w, func() bool { return len(s.edits) == 0 })
}

// An opening that is given up is cancelled, and what it brings all the same is closed.
func TestDroppedOpeningIsClosed(t *testing.T) {
	for _, how := range []string{"again", "esc", "esc outside the field", "quit"} {
		t.Run(how, func(t *testing.T) {
			b := newBrowse()
			st := &startScreen{}
			w, s := window(t, b, st)
			started, release, closed := make(chan context.Context, 1), make(chan struct{}), 0
			s.open = func(ctx context.Context, set settings) (*library, error) {
				if set.Server != "slow" {
					return &library{Source: b, close: func() error { return nil }}, nil
				}
				started <- ctx
				<-release // and does not heed ctx
				return &library{Source: b, close: func() error { closed++; return nil }}, nil
			}
			until(t, w, func() bool { return w.FocusID() != "" })
			st.try(s, w, settings{Server: "slow"})
			ctx := <-started
			switch how {
			case "again":
				st.try(s, w, settings{Server: "photos"})
				until(t, w, func() bool { return s.session != nil })
			case "esc outside the field":
				w.ClearFocus()
				fallthrough
			case "esc":
				press(w, gui.KeyEscape)
				if strings.Contains(shown(w), "connecting to") {
					t.Fatal("still says that it connects")
				}
			case "quit":
				w.WindowCleanup() // as the backend does when its loop ends
			}
			if ctx.Err() == nil {
				t.Fatal("the opening goes on")
			}
			close(release)
			s.closing.Wait() // what main waits for
			if how != "quit" {
				idle(w)
			}
			if closed != 1 || (s.session != nil) != (how == "again") {
				t.Error("closed", closed, "session", s.session != nil)
			}
		})
	}
}

// After "Open anyway" the start screen says that it connects. A quit gives that opening up,
// also a quit that is cancelled afterwards.
func TestQuitDropsTheOpening(t *testing.T) {
	for _, stay := range []bool{false, true} {
		f, other := newFake(), newFake()
		f.hold = make(chan struct{})
		w, s := start(t, f, &fakeScreen{}, 800, 600)
		st := &startScreen{}
		s.screens = []screen{st}
		release := make(chan struct{})
		s.open = func(ctx context.Context, set settings) (*library, error) {
			<-release
			lib, err := open(other)(ctx, set)
			lib.Source = &browse{fake: other} // has the collections that would be shown
			return lib, err
		}
		s.rate(w, idA, "2")
		st.try(s, w, settings{Server: "photos"})
		w.FrameFn()
		click(t, w, "leave-anyway")
		if !strings.Contains(shown(w), "connecting to photos…") {
			t.Fatal("says nothing while it connects")
		}
		gui.DispatchCloseRequest(w)
		w.FrameFn()
		close(release)
		idle(w)
		if s.Source != f || !w.DialogIsVisible() {
			t.Fatal("the quit is forgotten")
		}
		if stay {
			press(w, gui.KeyEscape)
			if strings.Contains(shown(w), "connecting to") {
				t.Fatal("still says that it connects")
			}
		}
		close(f.hold)
		until(t, w, func() bool { return len(s.edits) == 0 && w.CloseRequested() == !stay })
		s.closing.Wait()
		if other.closed != 1 || (f.closed == 1) == stay {
			t.Error(stay, "closed", f.closed, other.closed)
		}
	}
}

func TestRetiredSessionEndsItsCalls(t *testing.T) {
	f, other := newFake(), newFake()
	p := newPhotos()
	w, s := start(t, f, &p.fakeScreen, 800, 600)
	f.hold, f.dayHold, f.imgHold, f.closing = make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	f.ctxs, p.tiles = nil, 1
	s.rate(w, idA, "2")
	s.loadDay(w, testDay, func(pics.Day, error) {})
	jobCtx := make(chan context.Context, 1)
	s.startJob(w, &p.fakeScreen, "importing", func(ctx context.Context, _ *job) func() {
		jobCtx <- ctx
		<-ctx.Done()
		return func() {}
	})
	calls := func() []context.Context {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(f.ctxs)
	}
	w.InvalidateLayout() // shows the tile
	until(t, w, func() bool { return len(calls()) == 3 })
	all := append(calls(), <-jobCtx)
	for _, ctx := range all {
		if ctx.Err() != nil {
			t.Fatal("ended too early")
		}
	}

	s.open = open(other)
	s.connect(w, settings{}, func(error) {})
	w.FrameFn()
	if err := w.TestClick(w.ResolveID("leave-anyway")[0]); err != nil {
		t.Fatal(err)
	}
	until(t, w, func() bool { return s.Source == other }) // while the old close is stuck
	for i, ctx := range all {
		if ctx.Err() == nil {
			t.Errorf("call %d goes on", i)
		}
	}
	close(f.closing)
	s.closing.Wait()
	if f.closed != 1 {
		t.Error("closed", f.closed)
	}
	close(f.hold)
	close(f.dayHold)
	close(f.imgHold)
}

func TestLongLinesStayInNarrowWindow(t *testing.T) {
	w, s := start(t, newFake(), &fakeScreen{}, 900, 600)
	s.say(strings.Repeat("a long reason ", 20))
	w.InvalidateLayout()
	found := 0
	var walk func(*gui.Layout)
	walk = func(l *gui.Layout) {
		if tc := l.Shape.TC; tc != nil && (strings.HasPrefix(tc.Text, "arrows") || strings.HasPrefix(tc.Text, "a long")) {
			found++
			if right := l.Shape.X + l.Shape.Width; right > 900 {
				t.Error("cut off at", right, tc.Text)
			}
		}
		for i := range l.Children {
			walk(&l.Children[i])
		}
	}
	walk(w.TestRender(nil))
	// The message takes the line of the key help.
	if ids := w.ResolveID("dismiss"); found != 1 || w.TestClick(ids[0]) != nil || s.message != "" {
		t.Fatal("the message cannot be dismissed", found, s.message)
	}
	if !strings.Contains(shown(w), "arrows") {
		t.Fatal("the key help does not come back")
	}
}
