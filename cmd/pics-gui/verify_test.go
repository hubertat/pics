package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics/app"
)

// below is a screen with something selected.
type below struct {
	fakeScreen
	path string
}

func (b *below) verifyPath() string { return b.path }

// verified presses v above a screen and waits for the end.
func verified(t *testing.T, w *gui.Window, s *state, path string) *verifyScreen {
	t.Helper()
	s.screens = []screen{&below{path: path}}
	press(w, gui.KeyV)
	sc := s.screens[len(s.screens)-1].(*verifyScreen)
	until(t, w, func() bool { return sc.started && !sc.running })
	return sc
}

func TestVerifyIncomplete(t *testing.T) {
	tg := testLibrary(t, map[string]string{"d1/A.JPG": "a", "d1/B.JPG": "bb", "d2/C.JPG": "c"})
	writeTree(t, filepath.Dir(filepath.Dir(filepath.Dir(fileOf(t, tg, "trip/d1/A.JPG")))), map[string]string{"trip-2/d9/Z.JPG": "not recorded"}) // beside the collection
	w, s, _ := importing(t, tg, nil)
	if err := os.WriteFile(fileOf(t, tg, "trip/d1/B.JPG"), []byte("xx"), 0o644); err != nil {
		t.Fatal(err)
	}
	verified(t, w, s, "trip")
	wants(t, w, "verify trip", "3 checked · 2 ok · 1 changed", "complete: 1 finding", "changed     d1/B.JPG")
	verified(t, w, s, "trip/d2") // beside the day with the finding
	wants(t, w, "verify trip/d2", "1 checked · 1 ok", "complete: all files match")
	verified(t, w, s, "trip")

	locked := strings.TrimSuffix(fileOf(t, tg, "trip/d2/C.JPG"), "/C.JPG")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	press(w, gui.KeyV) // again
	sc := s.screens[len(s.screens)-1].(*verifyScreen)
	until(t, w, func() bool { return !sc.running })
	wants(t, w, "INCOMPLETE, not everything was checked: not all directories were listed", "unreadable  d2")
}

func TestVerifyNoFiles(t *testing.T) {
	tg := testLibrary(t, nil)
	w, s, _ := importing(t, tg, nil)
	s.screens = []screen{&fakeScreen{}}
	press(w, gui.KeyV)
	sc := s.screens[len(s.screens)-1].(*verifyScreen)
	until(t, w, func() bool { return sc.started && !sc.running })
	wants(t, w, "verify the whole library", "No files found; is the archive mounted?")
	if strings.Contains(shown(w), "all files match") {
		t.Error("an empty archive passes")
	}
}

func TestVerifyResultIsKept(t *testing.T) {
	tg := testLibrary(t, nil)
	w, s, _ := importing(t, tg, nil)
	hold := make(chan struct{})
	s.session.dial = func() (app.Importer, func() error, error) {
		return slowVerify{tg, hold}, func() error { return nil }, nil
	}
	s.screens = []screen{&below{path: "trip"}}
	press(w, gui.KeyV)
	sc := s.screens[len(s.screens)-1].(*verifyScreen)
	press(w, gui.KeyEscape)
	s.say("Not saved: the rating of X")
	close(hold)
	until(t, w, func() bool { return !s.running() })
	wants(t, w, "verification finished: v", "Not saved: the rating of X")
	s.screens = []screen{&below{path: "other"}} // something else is selected now
	press(w, gui.KeyV)
	if s.screens[len(s.screens)-1] != screen(sc) {
		t.Fatal("the unseen result is gone")
	}
	wants(t, w, "verify trip\n", "2 findings")
	press(w, gui.KeyEscape)
	press(w, gui.KeyV) // it was seen
	wants(t, w, "verify other")
}
