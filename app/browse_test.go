package app_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/web"
)

const day = "trip/101"

var (
	_ app.Source   = (*app.Client)(nil)
	_ app.Importer = (*app.Client)(nil)
	_ app.Importer = (*app.App)(nil)
)

// library has rated, zero-rated, unrated and problem captures, and a name that a URL must escape.
func library(t *testing.T) (*app.App, string) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 80, 60)), nil); err != nil {
		t.Fatal(err)
	}
	return app.NewApp(t, map[string]string{
		"trip/.pics":       "version = 1\nrole = \"collection\"\ntitle = \"Trip\"\n",
		day + "/.pics":     "version = 1\nrole = \"day\"\n[ratings]\na = 2\nb = 0\n[tags]\na = [\"forest\"]\n",
		day + "/a.JPG":     b.String(),
		day + "/a.ARW":     "raw",
		day + "/b.JPG":     "not a photo",
		day + "/ó ? %.JPG": b.String(),
		day + "/d.ARW":     "raw",
		day + "/d.DNG":     "raw",
		day + "/v.MP4":     "video",
	})
}

// fakeSSH puts a shell script named ssh first in PATH.
func fakeSSH(t *testing.T, script string) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// serve serves a with the protocols of "pics web", unless h2 is false, and makes ssh lead there.
func serve(t *testing.T, a *app.App, h2 bool, wrap func(http.Handler) http.Handler) {
	h, err := web.Handler(a, "127.0.0.1:8787")
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		h = wrap(h)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(h2)
	srv.Start()
	t.Cleanup(srv.Close)
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fakeSSH(t, "exec nc "+host+" "+port+"\n")
}

// dial returns a client of the server behind the fake ssh, closed before that server.
func dial(t *testing.T, how func(string) (*app.Client, error)) *app.Client {
	c, err := how("photos")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// gone waits until a process is reaped: a zombie still takes signal 0.
func gone(t *testing.T, p *os.Process) {
	t.Helper()
	for range 500 {
		if syscall.Kill(p.Pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("ssh child %d stays", p.Pid)
}

func TestSameAnswers(t *testing.T) {
	ctx := context.Background()
	a, _ := library(t)
	serve(t, a, true, nil)
	c := dial(t, app.DialShared)
	unrated, zero := pics.Unrated, pics.Rating("0")
	captures := func(q pics.Query) func(app.Source) (any, error) {
		return func(s app.Source) (any, error) { return s.Captures(ctx, q) }
	}
	for _, tc := range []struct {
		name string
		kind error // of both answers
		call func(app.Source) (any, error)
	}{
		{"rating", nil, func(s app.Source) (any, error) { return s.SetRating(ctx, day, "ó ? %", "0") }},
		{"clear", nil, func(s app.Source) (any, error) { return s.SetRating(ctx, day, "b", pics.Unrated) }},
		{"tags", nil, func(s app.Source) (any, error) {
			return s.EditTags(ctx, day, "ó ? %", []string{"ó ? %"}, []string{"none"})
		}},
		{"problem", pics.ErrConflict, func(s app.Source) (any, error) { return s.SetRating(ctx, day, "d", "1") }},
		{"no capture", pics.ErrNotFound, func(s app.Source) (any, error) { return s.EditTags(ctx, day, "none", []string{"x"}, nil) }},
		{"collections", nil, func(s app.Source) (any, error) { return s.Collections(ctx) }},
		{"days", nil, func(s app.Source) (any, error) { return s.Days(ctx, "trip") }},
		{"all days", nil, func(s app.Source) (any, error) { return s.Days(ctx, "") }},
		{"day", nil, func(s app.Source) (any, error) { return s.Day(ctx, day) }},
		{"no day", pics.ErrNotFound, func(s app.Source) (any, error) { return s.Day(ctx, "trip/999") }},
		{"captures", nil, captures(pics.Query{})},
		{"unrated", nil, captures(pics.Query{Rating: &unrated})},
		{"rated 0", nil, captures(pics.Query{Rating: &zero})},
		{"filtered", nil, captures(pics.Query{Collection: "trip", Tag: "ó ? %", Limit: 1})},
		{"offset", nil, captures(pics.Query{Limit: 2, Offset: 1})},
		{"tag list", nil, func(s app.Source) (any, error) { return s.Tags(ctx) }},
		{"preview", nil, func(s app.Source) (any, error) { return s.Preview(ctx, day+"/ó ? %.JPG", 64) }},
		{"no preview", pics.ErrNotFound, func(s app.Source) (any, error) { return s.Preview(ctx, day+"/b.JPG", 64) }},
		{"original", nil, func(s app.Source) (any, error) {
			r, err := s.Original(ctx, day+"/ó ? %.JPG")
			if err != nil {
				return nil, err
			}
			defer r.Close()
			return io.ReadAll(r)
		}},
		{"no original", pics.ErrNotFound, func(s app.Source) (any, error) {
			_, err := s.Original(ctx, day+"/none.JPG")
			return nil, err
		}},
	} {
		want, wantErr := tc.call(a)
		got, err := tc.call(c)
		// A refusal is an answer; a missing file is not a missing route.
		refusedWrong := err != nil && (errors.Is(err, app.ErrOffline) || strings.Contains(err.Error(), "server version"))
		if !errors.Is(wantErr, tc.kind) || !errors.Is(err, tc.kind) || refusedWrong || tc.kind == nil && !reflect.DeepEqual(got, want) {
			t.Errorf("%s: client %+v, %v\napp %+v, %v", tc.name, got, err, want, wantErr)
		}
	}
}

func TestIndexFailureReturnsSaved(t *testing.T) {
	ctx := context.Background()
	a, _ := library(t)
	a.BreakIndex()
	serve(t, a, true, nil)
	c := dial(t, app.DialShared)
	got, err := c.SetRating(ctx, day, "a", "1")
	if !errors.Is(err, app.ErrIndex) || got.Rating != "1" || strings.Count(err.Error(), app.ErrIndex.Error()) != 1 {
		t.Errorf("SetRating = %+v, %v", got, err)
	}
	got, err = c.EditTags(ctx, day, "a", []string{"lake"}, nil)
	if !errors.Is(err, app.ErrIndex) || !slices.Equal(got.Tags, []string{"forest", "lake"}) {
		t.Errorf("EditTags = %+v, %v", got, err)
	}
	if created, err := c.EnsureDay(ctx, pics.DaySpec{Collection: "trip", Name: "102"}); !created || !errors.Is(err, app.ErrIndex) {
		t.Errorf("EnsureDay = %v, %v", created, err)
	}
}

func TestSharedConnection(t *testing.T) {
	a, _ := library(t)
	entered := make(chan struct{})
	serve(t, a, true, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/preview/") {
				entered <- struct{}{}
				<-r.Context().Done()
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	c := dial(t, app.DialShared)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	previews := make(chan error)
	for range 4 {
		go func() {
			_, err := c.Preview(ctx, day+"/a.JPG", 480)
			previews <- err
		}()
	}
	for range 4 {
		<-entered
	}
	short, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := c.SetRating(short, day, "a", "1"); err != nil {
		t.Errorf("rating while previews are blocked: %v", err)
	}
	cancel()
	for range 4 {
		if err := <-previews; !errors.Is(err, context.Canceled) || errors.Is(err, app.ErrOffline) {
			t.Errorf("cancelled preview: %v", err)
		}
	}
	if _, err := c.Tags(short); err != nil || len(c.Children()) != 1 {
		t.Errorf("after cancel: %v, %d ssh starts", err, len(c.Children()))
	}
}

func TestFrozenConnection(t *testing.T) {
	if *app.PingWait != 5*time.Second {
		t.Errorf("pings after %v", *app.PingWait)
	}
	defer func(d time.Duration) { *app.PingWait = d }(*app.PingWait)
	*app.PingWait = 200 * time.Millisecond
	a, _ := library(t)
	serve(t, a, true, nil)
	c := dial(t, app.DialShared)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Tags(ctx); err != nil {
		t.Fatal(err)
	}
	frozen := c.Children()[0]
	if err := frozen.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Tags(ctx); !errors.Is(err, app.ErrOffline) {
		t.Errorf("frozen: %v", err)
	}
	gone(t, frozen)
	if _, err := c.Tags(ctx); err != nil || len(c.Children()) != 2 {
		t.Errorf("next call: %v, %d ssh starts", err, len(c.Children()))
	}
}

func TestSSHTextInError(t *testing.T) {
	const denied = "photos: Permission denied (publickey)."
	const want = "no answer from the server: ssh failed (exit status 255): " + denied
	for name, script := range map[string]string{
		"plain": "echo '" + denied + "' >&2; exit 255",
		// An ssh master process can keep stderr open.
		"stderr held": "sleep 3 </dev/null >/dev/null & echo '" + denied + "' >&2; exit 255",
		"long":        "printf 'y%9000s\\n' x >&2; echo '" + denied + "' >&2; exit 255",
	} {
		for how, dialer := range map[string]func(string) (*app.Client, error){"import": app.Dial, "shared": app.DialShared} {
			t.Run(how+" "+name, func(t *testing.T) {
				fakeSSH(t, script)
				c := dial(t, dialer)
				start := time.Now()
				_, err := c.Tags(context.Background())
				if !errors.Is(err, app.ErrOffline) || time.Since(start) > 2500*time.Millisecond {
					t.Fatalf("after %v: %v", time.Since(start), err)
				}
				text := err.Error()
				if name == "long" && len(text) < 4200 && strings.HasSuffix(text, denied) {
					return // only the last 4 KiB are kept
				}
				if text != want {
					t.Errorf("error %q", text)
				}
			})
		}
	}
}

func TestNoChildStays(t *testing.T) {
	a, _ := library(t)
	serve(t, a, true, nil)
	for name, dialer := range map[string]func(string) (*app.Client, error){"import": app.Dial, "shared": app.DialShared} {
		t.Run(name, func(t *testing.T) {
			c := dial(t, dialer)
			if _, err := c.Tags(context.Background()); err != nil {
				t.Fatal(err)
			}
			// A child that ends by itself is reaped without another call.
			dead := c.Children()[0]
			dead.Kill()
			gone(t, dead)
			if _, err := c.Tags(context.Background()); err != nil {
				t.Fatalf("after ssh ended: %v", err)
			}
			c.Close()
			for _, p := range c.Children() {
				gone(t, p)
			}
			if _, err := c.Tags(context.Background()); err == nil || len(c.Children()) != 2 {
				t.Errorf("after Close: %v, %d ssh starts", err, len(c.Children()))
			}
		})
	}
}

func TestOldServerIsNamed(t *testing.T) {
	a, _ := library(t)
	serve(t, a, false, nil)
	c := dial(t, app.DialShared)
	_, err := c.Collections(context.Background())
	if !errors.Is(err, app.ErrOffline) || !strings.Contains(err.Error(), "the pics server is too old for this app") {
		t.Errorf("error %v", err)
	}
}

// importWhile imports one new day into each kind of target; during gets a Source of the
// same library and runs while the file is being sent.
func importWhile(t *testing.T, broken bool, during func(t *testing.T, s app.Source)) {
	for _, name := range []string{"app", "client"} {
		t.Run(name, func(t *testing.T) {
			a, dir := library(t)
			if broken {
				a.BreakIndex()
			}
			var target app.Importer = a
			var source app.Source = a
			if name == "client" {
				serve(t, a, true, nil)
				target, source = dial(t, app.Dial), dial(t, app.DialShared)
			}
			ctx := context.Background()
			card, err := app.ScanCard(ctx, app.WriteCard(t, map[string]string{"102/n.JPG": strings.Repeat("n", 1<<20)}))
			if err != nil {
				t.Fatal(err)
			}
			inv, err := target.Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			p, err := app.Compare(ctx, card, inv, "trip", nil)
			if err == nil {
				err = p.Select(nil, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			sending := false
			err = app.Transfer(ctx, card, target, p, func(_ string, done, total int64) {
				if !sending && done < total {
					sending = true
					during(t, source)
				}
			})
			if _, statErr := os.Stat(filepath.Join(dir, "trip/102/n.JPG")); err != nil || statErr != nil || !sending {
				t.Fatalf("Transfer = %v, %v, sending %v", err, statErr, sending)
			}
			warned := slices.ContainsFunc(p.Problems, func(pr pics.Problem) bool {
				return pr.Path == "trip/102" && strings.HasPrefix(pr.Text, app.ErrIndex.Error())
			})
			if warned != broken {
				t.Errorf("problems %+v", p.Problems)
			}
		})
	}
}

func TestDayWarningGoesOn(t *testing.T) {
	importWhile(t, true, func(*testing.T, app.Source) {})
}

func TestRatingDuringUpload(t *testing.T) {
	importWhile(t, false, func(t *testing.T, s app.Source) {
		if c, err := s.SetRating(context.Background(), day, "a", "1"); err != nil || c.Rating != "1" {
			t.Errorf("SetRating = %+v, %v", c, err)
		}
	})
}
