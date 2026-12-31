// Command pics-gui is the native desktop client of pics: it browses, rates, tags, imports and verifies.
package main

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/appinfo"
	"github.com/go-gui-org/go-gui/gui/backend"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
)

const usage = "usage: pics-gui [DIR [--index FILE] | --server HOST[:PORT]]"

//go:embed appinfo.toml
var appInfo []byte

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run shows the window until it closes, and returns the exit status.
func run(args []string, stderr io.Writer) int {
	from, ok := parseArgs(args)
	if !ok {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	s := &state{open: openSource}
	backend.RunApp(gui.NewApp(), gui.NewWindow(startCfg(s, from)))
	// Libraries close off the main thread; the process waits three seconds for them.
	done := make(chan struct{})
	go func() { s.closing.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return 0
}

// parseArgs returns the source that the arguments name, and false for wrong arguments.
func parseArgs(args []string) (settings, bool) {
	fs := flag.NewFlagSet("pics-gui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	indexArg := fs.String("index", "", "")
	serverArg := fs.String("server", "", "")
	var dirs []string
	for len(args) > 0 { // flags may stand before and after DIR
		if fs.Parse(args) != nil {
			return settings{}, false
		}
		if args = fs.Args(); len(args) > 0 {
			dirs, args = append(dirs, args[0]), args[1:]
		}
	}
	s := settings{Dir: strings.Join(dirs, ""), Index: *indexArg, Server: *serverArg}
	empty := slices.Contains(dirs, "") // would stand for the source that was saved
	fs.Visit(func(f *flag.Flag) { empty = empty || f.Value.String() == "" })
	if empty || len(dirs) > 1 {
		return settings{}, false
	}
	if s.Server != "" && (s.Dir != "" || s.Index != "") || s.Index != "" && s.Dir == "" {
		return settings{}, false
	}
	return s, true
}

// startCfg is the window of the app. It opens the source that args names, else the one saved
// last; when that fails, the start screen shows why.
func startCfg(s *state, args settings) gui.WindowCfg {
	start := &startScreen{}
	s.screens = []screen{start}
	cfg := windowCfg(s)
	cfg.AppInfo, cfg.Width, cfg.Height = appinfo.MustParse(appInfo), 1280, 800
	cfg.MinWidth, cfg.MinHeight = 900, 600 // the toolbar of find needs them
	init := cfg.OnInit
	cfg.OnInit = func(w *gui.Window) {
		init(w)
		if err := gui.LoadSettings(w, &s.set); err != nil {
			s.say("settings: " + err.Error())
		}
		from := args
		if from == (settings{}) {
			from = s.set
		}
		if from.Dir != "" || from.Server != "" {
			start.server = from.Server
			start.try(s, w, from)
		}
	}
	return cfg
}

// openSource opens the server at s.Server, or else the library at s.Dir.
func openSource(ctx context.Context, s settings) (*library, error) {
	if s.Server != "" {
		return openServer(ctx, s.Server)
	}
	lib, err := archive.Open(s.Dir)
	if err != nil {
		return nil, err
	}
	indexPath := cmp.Or(s.Index, filepath.Join(s.Dir, ".pics-index.sqlite"))
	// Before SQLite opens, and so creates, the file.
	var ix *index.Index
	if err = lib.CheckIndex(indexPath); err == nil {
		ix, err = index.Open(indexPath)
	}
	if err != nil {
		lib.Close()
		return nil, err
	}
	a := app.New(lib, ix)
	if err = a.EnsureIndex(ctx); err != nil {
		ix.Close()
		lib.Close()
		return nil, err
	}
	return &library{Source: a,
		dial:  func() (app.Importer, func() error, error) { return a, func() error { return nil }, nil },
		close: func() error { return errors.Join(ix.Close(), lib.Close()) }}, nil
}

// openServer shares one connection for browsing. The server must answer before it counts as open.
func openServer(ctx context.Context, server string) (*library, error) {
	c, err := app.DialShared(server)
	if err != nil {
		return nil, err
	}
	if _, err := c.Tags(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return &library{Source: c, close: c.Close,
		dial: func() (app.Importer, func() error, error) {
			d, err := app.Dial(server)
			if err != nil {
				return nil, nil, err
			}
			return d, d.Close, nil
		}}, nil
}
