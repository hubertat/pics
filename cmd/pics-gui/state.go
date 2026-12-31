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
	"github.com/hubertat/pics/app"
)

const (
	edge      = 10 // around the window
	between   = 6  // between the header, the screen and the bottom line
	barHeight = 28
	around    = 2*edge + 2*(barHeight+between) // of the window height that the screen does not get
)

// fieldPrefix starts the ID of every text field: keys are not commands while one has the focus.
const fieldPrefix = "field-"

var sessions int // numbers the opened libraries, so that image keys never repeat

func newSession(parent context.Context, lib *library) *session {
	sessions++
	ctx, cancel := context.WithCancel(parent)
	return &session{library: lib, ctx: ctx, cancel: cancel, n: sessions, gen: 1, confirmed: map[id]confirmed{},
		readOnly: map[string]bool{}, dayAt: map[string]time.Time{}, failed: map[id]bool{},
		images: images{running: map[string]bool{}, failed: map[string]error{}}}
}

// windowCfg is the window around s; main.go adds AppInfo, the size and the first screen.
func windowCfg(s *state) gui.WindowCfg {
	return gui.WindowCfg{State: s, Title: "pics", MaxTextureBytes: 128 << 20,
		OnEvent: onEvent, OnCloseRequest: closeRequest,
		OnInit: func(w *gui.Window) {
			gui.SetMemImageBudget(256 << 20)
			w.FollowSystemAppearance(lightTheme, darkTheme)
			w.SetView(view)
		}}
}

func view(w *gui.Window) gui.View {
	s := gui.State[state](w)
	if s.session != nil {
		s.images.wanted, s.images.later = nil, nil
	}
	var crumbs []string
	for n, sc := range s.screens {
		_, covered := sc.(*photo)
		if t := sc.title(); t != "" && !(covered && n < len(s.screens)-1) {
			crumbs = append(crumbs, t)
		}
	}
	top := s.screens[len(s.screens)-1]
	status, message := "", s.message
	var retry, dismiss []gui.View
	if s.session != nil {
		status = s.status()
		if j := s.job; s.running() && top != j.screen {
			progress := j.phase
			if j.total > 0 {
				progress = fmt.Sprintf("%s %d %%", j.phase, j.done*100/j.total)
			}
			status = progress + "   " + status
		}
		if news := s.unseen(); news != "" && top != s.job.screen {
			status = news + "   " + status
		}
		if s.paused != nil {
			message = cmp.Or(message, s.paused.Error())
			retry = []gui.View{button("retry", "try again", s.reload)}
		}
	}
	if s.message != "" {
		dismiss = []gui.View{button("dismiss", "×", func(*gui.Window) {
			s.message = ""
			if s.session != nil {
				clear(s.failed)
			}
		})}
	}
	width, height := w.WindowSize()
	// A long line must not push what follows it out of the window.
	style := gui.CurrentTheme().TextStyleDef
	path, room := strings.Join(crumbs, " / "), float32(width)-w.TextWidth(status, style)-150
	if n := len(crumbs) - 1; n > 0 { // the screen in front keeps its room: the way to it is cut
		front := " / " + crumbs[n]
		path = cut(w, strings.Join(crumbs[:n], " / "), style, room-w.TextWidth(front, style)) + front
	}
	path = cut(w, path, style, room)
	// A message takes the place of the key help, so that a photo has the room of one line.
	bottom := []gui.View{dim(cut(w, top.help(), style, float32(width)-2*edge))}
	if message != "" {
		bottom = append([]gui.View{row(label(cut(w, message, style, float32(width)-100)))}, dismiss...)
	}
	return gui.Column(gui.ContainerCfg{Sizing: gui.FixedFixed, Width: float32(width), Height: float32(height),
		Padding: gui.PadAll(edge), SizeBorder: gui.NoBorder, Spacing: gui.SpacingPx(between),
		Content: []gui.View{
			bar(append([]gui.View{row(label(path)), label(status)}, retry...)...),
			gui.Column(gui.ContainerCfg{Sizing: gui.FillFill, Padding: gui.NoPadding, SizeBorder: gui.NoBorder,
				Content: []gui.View{top.view(s, w)}}),
			bar(bottom...),
		}})
}

func onEvent(e *gui.Event, w *gui.Window) {
	s := gui.State[state](w)
	if e.Type != gui.EventKeyDown || w.DialogIsVisible() || strings.Contains(w.FocusID(), fieldPrefix) {
		return
	}
	if s.session != nil { // the key may move on: what was wanted is wanted no more
		s.images.wanted, s.images.later = nil, nil
	}
	s.act(w)
	if s.screens[len(s.screens)-1].key(s, w, e) {
		e.IsHandled = true
		return
	}
	if e.Modifiers&(gui.ModShift|gui.ModCtrl|gui.ModAlt|gui.ModSuper) != 0 {
		return
	}
	var job func(*state) screen
	switch e.KeyCode {
	case gui.KeyEscape:
		s.back(w)
	case gui.KeyR:
		s.reload(w)
	case gui.KeyI:
		job = newImport
	case gui.KeyV:
		job = newVerify
	default:
		return
	}
	if job != nil && s.session != nil {
		s.push(w, job(s))
	}
	e.IsHandled = true
}

func (s *state) push(w *gui.Window, sc screen) {
	if len(s.screens) > 0 && s.screens[len(s.screens)-1] == sc {
		return
	}
	s.screens = append(s.screens, sc)
	w.ClearFocus() // a field of the screen below would swallow the keys
	s.act(w)
}

func (s *state) back(w *gui.Window) {
	if len(s.screens) > 1 {
		s.screens = slices.Delete(s.screens, len(s.screens)-1, len(s.screens))
		w.ClearFocus()
		s.act(w)
	}
}

func (s *state) say(text string) { s.message = text }

func (s *state) save(w *gui.Window) {
	if err := gui.SaveSettings(w, s.set); err != nil {
		s.say("settings not saved: " + err.Error())
	}
}

// fetch runs call off the main thread and hands its result to done there, unless another
// library was opened meanwhile. While offline, call is not made and done gets that error.
func fetch[T any](s *state, w *gui.Window, call func(context.Context, app.Source) (T, error), done func(T, error)) {
	ses, reason := s.session, s.paused
	go func() {
		var v T
		err := reason
		if !errors.Is(reason, app.ErrOffline) {
			v, err = call(ses.ctx, ses.Source)
		}
		s.later(w, ses, func() {
			if err != reason && errors.Is(err, app.ErrOffline) {
				ses.pause(err)
			}
			done(v, err)
		})
	}()
}

// later runs then on the main thread, unless another library was opened meanwhile.
func (s *state) later(w *gui.Window, ses *session, then func()) {
	w.QueueCommand(func(w *gui.Window) {
		if s.session == ses {
			then()
			w.InvalidateLayout()
		}
	})
}

func (s *session) pause(err error) {
	if s.paused == nil {
		s.retried = false
	}
	s.paused = err
}

// reload is what r does: reconnect, or make the screens read again.
func (s *state) reload(w *gui.Window) {
	switch {
	case s.session == nil:
	case s.paused != nil:
		s.reconnect(w)
	default:
		s.gen++
	}
}

// act comes before every action of the user: the first one after a pause tries again.
func (s *state) act(w *gui.Window) {
	if s.session != nil && s.paused != nil && !s.retried {
		s.reconnect(w)
	}
}

func (s *state) reconnect(w *gui.Window) {
	ses := s.session
	if ses.reconnecting {
		return
	}
	ses.reconnecting, ses.retried = true, true
	go func() {
		_, err := ses.Tags(ses.ctx)
		s.later(w, ses, func() {
			ses.reconnecting = false
			if errors.Is(err, app.ErrOffline) {
				ses.paused = err // no other failure of the probe is a better reason
			}
			if err != nil {
				return
			}
			ses.paused = nil
			ses.gen++
			if len(ses.edits) > 0 {
				ses.edits[0].tries = 0
			}
			s.send(w)
			s.finishLeave(w)
		})
	}()
}

// connect replaces the open library. done gets nil when the new one is open and only the first
// screen is left, or an error when it did not open or the user keeps the old one.
func (s *state) connect(w *gui.Window, from settings, done func(error)) {
	kept := func() { done(errors.New("not opened: the old library has unfinished work")) }
	s.leave(w, "Open anyway", func(w *gui.Window) {
		given := s.atStake() // what the user has agreed to lose
		s.abort()
		ctx, cancel := context.WithCancel(w.Ctx()) // ends with the attempt, or with the window
		s.opening = cancel
		set, open := s.set, s.open
		set.Dir, set.Index, set.Server = from.Dir, from.Index, from.Server
		s.closing.Go(func() {
			lib, err := open(ctx, set)
			taken := false // by the new session; written before cancel and read after it
			w.QueueCommand(func(w *gui.Window) {
				if ctx.Err() != nil {
					return
				}
				handOver := func(w *gui.Window) {
					taken = true
					if err == nil {
						if s.session != nil {
							s.cancel()
							s.discard(s.library)
						}
						s.session, s.message = newSession(w.Ctx(), lib), ""
						s.set.Dir, s.set.Index, s.set.Server = set.Dir, set.Index, set.Server
						s.screens = s.screens[:min(1, len(s.screens))]
						s.save(w)
					}
					cancel()
					s.opening = nil
					done(err)
					w.InvalidateLayout()
				}
				if err == nil && s.atStake() != given {
					s.leave(w, "Open anyway", handOver, func() {
						cancel()
						kept()
					})
				} else {
					handOver(w)
				}
			})
			<-ctx.Done()
			if !taken && err == nil {
				lib.close()
			}
		})
	}, kept)
}

// abort gives up the opening under way, if any.
func (s *state) abort() {
	if s.opening != nil {
		s.opening()
		s.opening = nil
	}
}

// stake is what leaving the library now would drop.
type stake struct {
	job    *job
	queued int
}

func (s *state) atStake() (st stake) {
	if s.session != nil {
		st.queued = s.queued
	}
	if s.running() {
		st.job = s.job
	}
	return st
}

// discard closes lib off the main thread: ending ssh takes a while.
func (s *state) discard(lib *library) { s.closing.Go(func() { lib.close() }) }

func (s *state) running() bool { return s.session != nil && s.job != nil && !s.job.ended }

// unseen is what the header says while the result of the job was not looked at.
func (s *state) unseen() string {
	if s.session != nil && s.job != nil && s.job.ended {
		if sc, ok := s.job.screen.(interface{ news() string }); ok {
			return sc.news()
		}
	}
	return ""
}

func (s *state) waiting() bool { return s.session != nil && (len(s.edits) > 0 || s.running()) }

func closeRequest(w *gui.Window) {
	s := gui.State[state](w)
	s.abort() // an opening that answers now would replace the library, and with it the quit
	s.leave(w, "Quit anyway", func(w *gui.Window) {
		if s.session != nil {
			s.cancel()
			s.discard(s.library)
		}
		w.Close()
	}, func() {})
}

// leave runs then at once if no change waits and no job runs. Else a dialog names what is
// open, and then runs when all is done or after the button anyway; stay runs on Cancel.
func (s *state) leave(w *gui.Window, anyway string, then func(*gui.Window), stay func()) {
	if !s.waiting() {
		then(w)
		return
	}
	s.leaving = then
	cancel := func(*gui.Window) {
		s.leaving = nil
		stay()
	}
	w.Dialog(gui.DialogCfg{DialogType: gui.DialogCustom, Title: "Not finished", OnCancelNo: cancel,
		CustomView: func(*gui.Window) gui.View {
			lines := []gui.View{label(s.status())}
			buttons := []gui.View{button("leave-cancel", "Cancel", func(w *gui.Window) {
				w.DialogDismiss()
				cancel(w)
			})}
			if s.running() {
				lines = append(lines, label(s.job.phase+" is not finished"))
				buttons = append(buttons, button("leave-stop", "Stop the "+s.job.title(), func(*gui.Window) { s.job.cancel() }))
			}
			buttons = append(buttons, button("leave-anyway", anyway, func(w *gui.Window) {
				s.leaving = nil
				w.DialogDismiss()
				then(w)
			}))
			// Below each other: side by side they do not fit the dialog.
			return gui.Column(gui.ContainerCfg{Content: append(lines, buttons...)})
		}})
}

func (s *state) finishLeave(w *gui.Window) {
	if then := s.leaving; then != nil && !s.waiting() {
		s.leaving = nil
		w.DialogDismiss()
		then(w)
	}
}

// startJob starts the one job, or returns false. run reports progress in j through
// w.QueueCommand; what it returns runs on the main thread, also while sc is hidden.
func (s *state) startJob(w *gui.Window, sc screen, phase string, run func(ctx context.Context, j *job) (done func())) bool {
	if s.running() {
		return false
	}
	ses := s.session
	ctx, cancel := context.WithCancel(ses.ctx)
	j := &job{screen: sc, phase: phase, cancel: cancel}
	ses.job = j
	s.closing.Go(func() { // the job may still hold a connection when the window closes
		done := run(ctx, j)
		s.later(w, ses, func() {
			cancel()
			j.ended = true
			done()
			s.finishLeave(w)
		})
	})
	return true
}
