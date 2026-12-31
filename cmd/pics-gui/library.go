package main

import (
	"context"
	"sync"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// settings is what the app remembers between runs.
type settings struct {
	Dir, Index, Server, Card, Collection string
	Next                                 bool
}

// library is an opened source; close is never nil.
type library struct {
	app.Source
	dial  func() (app.Importer, func() error, error)
	close func() error
}

type opener func(ctx context.Context, s settings) (*library, error)

// screen is one level of the window. It loads in view whenever session.gen differs from
// the gen it loaded at; key reports whether it used the event.
type screen interface {
	title() string
	view(*state, *gui.Window) gui.View
	key(*state, *gui.Window, *gui.Event) bool
	help() string // the keys that matter here, the most useful first
}

type id struct{ day, key string }

// state is the window's State; it is touched only on the main thread, so there are no locks.
type state struct {
	*session // nil until a library is open
	set      settings
	open     opener
	screens  []screen
	message  string

	opening context.CancelFunc // of the last connect, nil before the first
	leaving func(*gui.Window)  // runs when nothing is waiting
	closing sync.WaitGroup     // libraries being opened or closed; main.go waits for them
}

type session struct {
	*library
	ctx       context.Context // of every call; ends when the session is retired
	cancel    context.CancelFunc
	n, gen    int // of the library and of its last reload; both start at 1
	confirmed map[id]confirmed
	readOnly  map[string]bool      // has an entry for each day that was read
	dayAt     map[string]time.Time // when that read began
	edits     []edit
	images    images
	paused    error // why nothing is sent
	job       *job

	saves        int         // counts the captures that saves and read-backs brought
	queued       int         // counts the changes of the user
	failed       map[id]bool // refused changes, until the message is dismissed
	busy         bool        // the first edit is on its way or waits for the lock
	retried      bool        // the one automatic try of this pause is used
	reconnecting bool
}

type confirmed struct {
	pics.Capture
	at time.Time // when the read that brought it began, or the save was answered
}

// edit is a change of the user that the archive has not confirmed.
type edit struct {
	id
	rating      *pics.Rating
	add, remove []string
	sent, lost  bool
	tries       int
}

// job is an import or a verification.
type job struct {
	screen
	phase       string
	done, total int64
	cancel      func()
	ended       bool
}

type images struct {
	wanted, later []picture // of the last view build, in loading order
	running       map[string]bool
	failed        map[string]error
	queued        bool // load is in the command queue
}

type picture struct {
	key, path string
	max       int
}
