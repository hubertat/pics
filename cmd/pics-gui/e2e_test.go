package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
	"github.com/hubertat/pics/web"
)

func TestArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want settings
	}{
		{nil, settings{}},
		{[]string{"lib"}, settings{Dir: "lib"}},
		{[]string{"--index", "x", "lib"}, settings{Dir: "lib", Index: "x"}},
		{[]string{"lib", "--index", "x"}, settings{Dir: "lib", Index: "x"}},
		{[]string{"--server", "photos:8787"}, settings{Server: "photos:8787"}},
	} {
		if got, ok := parseArgs(tc.args); !ok || got != tc.want {
			t.Errorf("%q: got %+v, %v", tc.args, got, ok)
		}
	}
}

func TestWrongArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--bogus"}, {"a", "b"}, {"--index", "x"}, {"--server"}, {"a", "--index", "x", "b"},
		{"lib", "--server", "photos"}, {"--server", "photos", "--index", "x"},
		{""}, {"--server="}, {"--server", ""}, {"--index=", "lib"}, {"--server", "photos", "--index="},
	} {
		if got, ok := parseArgs(args); ok { // run would open a window
			t.Errorf("%q: accepted as %+v", args, got)
			continue
		}
		var stderr bytes.Buffer
		if code := run(args, &stderr); code != 2 || stderr.String() != usage+"\n" {
			t.Errorf("%q: code %d, stderr %q", args, code, stderr.String())
		}
	}
}

func TestIndexCheckedBeforeOpen(t *testing.T) {
	lib := t.TempDir()
	writeTree(t, lib, map[string]string{".pics": "version = 1\nrole = \"library\"\n"})
	bad := filepath.Join(lib, "x.sqlite")
	if _, err := openSource(t.Context(), settings{Dir: lib, Index: bad}); !errors.Is(err, pics.ErrInvalid) {
		t.Fatal("index inside the library opened:", err)
	}
	if _, err := os.Lstat(bad); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("index file was created:", err)
	}
}

// TestRemembersSource uses the real settings file in a temporary HOME. It is saved only once
// the source has opened.
func TestRemembersSource(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	lib, idx := t.TempDir(), filepath.Join(t.TempDir(), "index")
	writeTree(t, lib, map[string]string{".pics": "version = 1\nrole = \"library\"\n"})
	var saved settings
	window := func(s *state, args settings) (*gui.Window, gui.WindowCfg) {
		cfg := startCfg(s, args)
		w := gui.NewWindow(cfg)
		cfg.OnInit(w)
		t.Cleanup(w.WindowCleanup)
		return w, cfg
	}

	s := &state{open: openSource}
	w, _ := window(s, settings{Dir: t.TempDir()})
	start := s.screens[0].(*startScreen)
	until(t, w, func() bool { return start.err != nil })
	if err := gui.LoadSettings(w, &saved); err != nil || saved != (settings{}) {
		t.Fatalf("saved after a failed open: %+v, %v", saved, err)
	}

	s = &state{open: openSource}
	w, _ = window(s, settings{Dir: lib, Index: idx})
	until(t, w, func() bool { return s.session != nil })
	if err := gui.LoadSettings(w, &saved); err != nil || saved.Dir != lib || saved.Index != idx {
		t.Fatalf("not saved: %+v, %v", saved, err)
	}
	gui.DispatchCloseRequest(w)
	until(t, w, w.CloseRequested)
	s.closing.Wait()
}

// TestEndToEnd serves a library as pics web does, behind a fake ssh. It imports a card,
// rates and tags a capture, closes, and opens again: all is there, and no ssh child stays.
func TestEndToEnd(t *testing.T) {
	lib := t.TempDir()
	writeTree(t, lib, map[string]string{".pics": "version = 1\nrole = \"library\"\n"})
	card := t.TempDir()
	writeTree(t, card, map[string]string{"DCIM/100/a.JPG": "jpeg a", "DCIM/100/a.ARW": "raw a"})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	l, err := archive.Open(lib)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(t.TempDir(), "index"))
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(l, ix)
	if err := a.EnsureIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	h, err := web.Handler(a, addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, Protocols: new(http.Protocols)}
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ix.Close(); l.Close() })

	// The fake ssh records its process id and leads to the server.
	bin := t.TempDir()
	pids := filepath.Join(bin, "pids")
	script := fmt.Sprintf("#!/bin/sh\necho $$ >>'%s'\nexec nc 127.0.0.1 %d\n", pids, ln.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := "photos:" + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	day := "trip/100"
	key := id{day, "a"}

	s := &state{open: openSource}
	w := gui.NewTestWindow(t, startCfg(s, settings{Server: server}))
	until(t, w, func() bool { return s.session != nil })
	press(w, gui.KeyI)
	sc := s.screens[len(s.screens)-1].(*importScreen)
	sc.card, sc.collection, sc.path = card, newCollection, "trip"
	w.FrameFn()
	compared(t, w, sc)
	copied(t, w, sc)
	clickID(t, w, "import-open")
	until(t, w, func() bool { return len(s.confirmed) > 0 })

	press(w, gui.Key2)
	until(t, w, func() bool { return s.confirmed[key].Rating == "2" })
	press(w, gui.KeyT)
	w.FrameFn()
	if err := w.TestType(w.ResolveID(fieldPrefix + "tag")[0], "forest"); err != nil {
		t.Fatal(err)
	}
	press(w, gui.KeyEnter)
	until(t, w, func() bool { return slices.Contains(s.confirmed[key].Tags, "forest") })
	gui.DispatchCloseRequest(w)
	until(t, w, w.CloseRequested)
	s.closing.Wait()

	s = &state{open: openSource}
	w = gui.NewTestWindow(t, startCfg(s, settings{Server: server}))
	until(t, w, func() bool { return s.session != nil })
	until(t, w, func() bool { return strings.Contains(shown(w), "trip") })
	press(w, gui.KeyEnter) // the collection
	until(t, w, func() bool { return strings.Contains(shown(w), "100") })
	press(w, gui.KeyEnter) // the day
	until(t, w, func() bool { return slices.Contains(s.confirmed[key].Tags, "forest") })
	if s.confirmed[key].Rating != "2" {
		t.Fatal("rating lost after opening again")
	}
	gui.DispatchCloseRequest(w)
	until(t, w, w.CloseRequested)
	s.closing.Wait()

	pf, err := os.ReadFile(filepath.Join(lib, "trip", "100", ".pics"))
	if err != nil || !strings.Contains(string(pf), "a = 2") || !strings.Contains(string(pf), "forest") {
		t.Fatalf("archive lacks the change: %v\n%s", err, pf)
	}
	list, _ := os.ReadFile(pids)
	if len(list) == 0 {
		t.Fatal("no ssh child was started")
	}
	for _, field := range strings.Fields(string(list)) {
		pid, _ := strconv.Atoi(field)
		if syscall.Kill(pid, 0) == nil {
			t.Errorf("ssh child %d stays", pid)
		}
	}
}
