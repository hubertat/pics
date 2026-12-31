package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/hubertat/pics"
)

// testClient serves h and returns a client that waits wait for "100 Continue".
func testClient(t *testing.T, wait time.Duration, h http.HandlerFunc) *Client {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, &http.Client{Transport: &http.Transport{ExpectContinueTimeout: wait}})
	t.Cleanup(func() { c.Close() })
	return c
}

// countingReader counts the bytes that the transport took from a body.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestPutSendsNamesIntact(t *testing.T) {
	path := "2025 kampinos?/dzień ó/100%.JPG"
	u := Upload{
		Path: path, Size: 4, Digest: pics.Digest(strings.Repeat("a", 64)),
		Origin: pics.Origin{Import: time.Date(2026, 10, 31, 18, 4, 5, 0, time.UTC), Source: "DCIM/ó ?%&", Device: "SONY ILCE-7M4"},
		Seen:   []string{"100%.ARW", "a b&c.JPG"},
	}
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		body, _ := io.ReadAll(r.Body)
		if r.Method != "PUT" || r.URL.Path != "/api/v1/files/"+path || string(body) != "data" || r.ContentLength != 4 ||
			q.Get("sha256") != string(u.Digest) || q.Get("import") != "2026-10-31T18:04:05Z" ||
			q.Get("source") != u.Origin.Source || q.Get("device") != u.Origin.Device || !slices.Equal(q["seen"], u.Seen) {
			t.Errorf("got %s %q %v body %q", r.Method, r.URL.Path, q, body)
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"result":"stored","warning":"index"}`)
	})
	res, err := c.Put(context.Background(), u, strings.NewReader("data"))
	if err != nil || res != (PutResult{Result: "stored", Warning: "index"}) {
		t.Fatalf("Put = %+v, %v", res, err)
	}
}

func TestPutEmptyFile(t *testing.T) {
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Content-Length"); got != "0" || len(r.TransferEncoding) != 0 {
			t.Errorf("Content-Length %q, encoding %v", got, r.TransferEncoding)
		}
		io.WriteString(w, `{"result":"present"}`)
	})
	if _, err := c.Put(context.Background(), Upload{Path: "c/d/empty"}, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
}

func TestPutRefusedInTimeSendsNoBody(t *testing.T) {
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"other digest"}`)
	})
	body := &countingReader{r: strings.NewReader("data")}
	_, err := c.Put(context.Background(), Upload{Path: "c/d/f", Size: 4}, body)
	if !errors.Is(err, pics.ErrConflict) || !strings.Contains(err.Error(), "other digest") || body.n != 0 {
		t.Fatalf("error %v, %d body bytes sent", err, body.n)
	}
}

func TestPutRefusedAfterContinueTimeout(t *testing.T) {
	c := testClient(t, time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusConflict)
	})
	const size = 8 << 20 // more than the socket buffers and what the server drains
	_, err := c.Put(context.Background(), Upload{Path: "c/d/f", Size: size}, strings.NewReader(strings.Repeat("x", size)))
	if err == nil || !errors.Is(err, pics.ErrConflict) && !errors.Is(err, ErrLost) {
		t.Fatalf("error %v", err)
	}
}

// slowReader tells whether a Read is running.
type slowReader struct{ reading atomic.Bool }

func (s *slowReader) Read(p []byte) (int, error) {
	s.reading.Store(true)
	defer s.reading.Store(false)
	time.Sleep(200 * time.Millisecond)
	return len(p), nil
}

func TestPutReturnsAfterBody(t *testing.T) {
	c := testClient(t, time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusConflict)
	})
	body := &slowReader{}
	if _, err := c.Put(context.Background(), Upload{Path: "c/d/f", Size: 4}, body); err == nil || body.reading.Load() {
		t.Fatalf("error %v, still reading: %v", err, body.reading.Load())
	}
}

func TestPutSourceFailure(t *testing.T) {
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) })
	for want, body := range map[error]io.Reader{
		os.ErrPermission:    io.MultiReader(strings.NewReader("dat"), iotest.ErrReader(os.ErrPermission)),
		io.ErrUnexpectedEOF: strings.NewReader("dat"),
	} {
		_, err := c.Put(context.Background(), Upload{Path: "c/d/f", Size: 9}, body)
		if !errors.Is(err, want) || errors.Is(err, ErrLost) || !strings.Contains(err.Error(), "read source") {
			t.Errorf("error %v, want %v", err, want)
		}
	}
}

func TestPutLostConnection(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"no response": func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			panic(http.ErrAbortHandler)
		},
		"cut response": func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"result":`)
		},
		"no result": func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, `{}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, time.Minute, h)
			_, err := c.Put(context.Background(), Upload{Path: "c/d/f", Size: 4}, strings.NewReader("data"))
			if !errors.Is(err, ErrLost) {
				t.Fatalf("error %v", err)
			}
		})
	}
}

func TestStatusErrors(t *testing.T) {
	for status, want := range map[int]error{
		400: pics.ErrInvalid, 404: pics.ErrNotFound, 409: pics.ErrConflict,
		422: pics.ErrMismatch, 500: nil, 503: pics.ErrLocked, 507: nil,
	} {
		c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":"why it failed"}`)
		})
		_, err := c.EnsureDay(context.Background(), pics.DaySpec{Name: "d"})
		if err == nil || errors.Is(err, ErrOffline) || want != nil && !errors.Is(err, want) || !strings.Contains(err.Error(), "why it failed") {
			t.Errorf("%d: error %v, want %v", status, err, want)
		}
	}
}

func TestEnsureDay(t *testing.T) {
	spec := pics.DaySpec{Collection: "2025/kampinos", CollectionTitle: "Kampinos", Name: "14950121", Date: "2025-01-21", Description: "Walk"}
	for status, want := range map[int]bool{201: true, 200: false} {
		c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
			var got pics.DaySpec
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != spec || r.Method != "POST" || r.URL.Path != "/api/v1/days" {
				t.Errorf("got %s %s %+v, %v", r.Method, r.URL.Path, got, err)
			}
			w.WriteHeader(status)
			io.WriteString(w, `{}`)
		})
		if created, err := c.EnsureDay(context.Background(), spec); err != nil || created != want {
			t.Errorf("%d: EnsureDay = %v, %v", status, created, err)
		}
	}
}

func TestUnansweredDayStopsTransfer(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"aborted": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"no body": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
	} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				answer(w, r)
			})
			card, p := plan(t, writeCard(t, map[string]string{"101/a.JPG": "a", "102/b.JPG": "b"}), Inventory{})
			err := Transfer(context.Background(), card, c, p, nil)
			if !errors.Is(err, ErrOffline) || requests.Load() != 1 {
				t.Errorf("Transfer = %v after %d requests", err, requests.Load())
			}
		})
	}
}

func TestInventory(t *testing.T) {
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"files":[{"path":"c/d/f","size":3,"missing":true}],"days":[{"path":"c/d","captures":{"k":["k.DNG"]}}]}`)
	})
	inv, err := c.Inventory(context.Background())
	if err != nil || len(inv.Files) != 1 || inv.Files[0] != (pics.Entry{Path: "c/d/f", Size: 3, Missing: true}) ||
		len(inv.Days) != 1 || !slices.Equal(inv.Days[0].Captures["k"], []string{"k.DNG"}) {
		t.Fatalf("Inventory = %+v, %v", inv, err)
	}
}

func TestInventoryVersionMismatch(t *testing.T) {
	c := testClient(t, time.Minute, http.NotFound)
	_, err := c.Inventory(context.Background())
	if !errors.Is(err, pics.ErrNotFound) || !strings.Contains(err.Error(), "server version does not match") {
		t.Fatalf("error %v", err)
	}
}

func TestVerify(t *testing.T) {
	const line = `{"path":"c/d/f","status":"changed"}` + "\n"
	const done = `{"done":true}` + "\n"
	stop := errors.New("stop")
	for _, tc := range []struct {
		name, path, query string
		status            int
		body              string
		report            error
		calls             int
		want              string // in the error; "" is success
	}{
		{"complete", "c/d ó", "path=c%2Fd+%C3%B3", 200, line + done, nil, 1, ""},
		{"whole library without done", "", "", 200, line, nil, 1, "incomplete"},
		{"cut line", "", "", 200, line + `{"done":`, nil, 1, "incomplete"},
		{"report fails", "", "", 200, line + line + done, stop, 1, "stop"},
		{"no such path", "", "", 404, `{"error":"no such path"}`, nil, 0, "not found: no such path"},
		{"no such route", "", "", 404, "404 page not found", nil, 0, "server version does not match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/api/v1/verify" || r.URL.RawQuery != tc.query {
					t.Errorf("got %s %s", r.Method, r.URL)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			calls := 0
			err := c.Verify(context.Background(), tc.path, func(ch pics.Check) error {
				calls++
				if ch != (pics.Check{Path: "c/d/f", Status: "changed"}) {
					t.Errorf("check %+v", ch)
				}
				return tc.report
			})
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) || calls != tc.calls {
				t.Fatalf("Verify = %v after %d checks", err, calls)
			}
			if tc.status == 404 && !errors.Is(err, pics.ErrNotFound) || tc.report != nil && !errors.Is(err, tc.report) {
				t.Errorf("Verify = %v does not wrap its cause", err)
			}
		})
	}
}

func TestJSONLimit(t *testing.T) {
	defer func(n int64) { maxJSON = n }(maxJSON)
	maxJSON = 8
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/inventory" {
			io.WriteString(w, `{"files":[{"path":"c/d/f"}]}`)
			return
		}
		io.WriteString(w, `[{"tag":"forest"}]`)
	})
	if _, err := c.Tags(context.Background()); err == nil || errors.Is(err, ErrOffline) {
		t.Errorf("huge answer: %v", err)
	}
	if inv, err := c.Inventory(context.Background()); err != nil || len(inv.Files) != 1 {
		t.Errorf("Inventory = %+v, %v", inv, err)
	}
}

// ssh can end while its stdout stays open: only Write learns of it.
func TestWriteTellsWhySSHEnded(t *testing.T) {
	fakeSSH(t, "sleep 3 </dev/null 2>/dev/null & echo denied >&2; exit 255")
	c, err := Dial("photos")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn, err := c.ssh("127.0.0.1:1", "photos")
	if err != nil {
		t.Fatal(err)
	}
	for range 200 { // until the child is gone and the pipe breaks
		if _, err = conn.Write([]byte("x")); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err == nil || err.Error() != "ssh failed (exit status 255): denied" {
		t.Errorf("Write: %v", err)
	}
}

func TestBrokenAnswer(t *testing.T) {
	c := testClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/preview/") {
			w.Write(make([]byte, maxPreview+1))
			return
		}
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, `[{"tag":`)
	})
	ctx := context.Background()
	if _, err := c.Tags(ctx); !errors.Is(err, ErrOffline) {
		t.Errorf("cut JSON: %v", err)
	}
	r, err := c.Original(ctx, "c/d/f")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.ReadAll(r); !errors.Is(err, ErrOffline) {
		t.Errorf("cut original: %v", err)
	}
	if b, err := c.Preview(ctx, "c/d/f", 480); err == nil || errors.Is(err, ErrOffline) {
		t.Errorf("huge preview: %d bytes, %v", len(b), err)
	}
}

// fakeSSH puts a shell script named ssh first in PATH.
func fakeSSH(t *testing.T, script string) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDialRunsSSH(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	t.Setenv("ARGS", args)
	fakeSSH(t, `printf '%s\n' "$@" > "$ARGS"; exit 255`)
	for server, want := range map[string][]string{
		"photos":       {"-W", "127.0.0.1:8787", "--", "photos"},
		"me@photos:9":  {"-W", "127.0.0.1:9", "--", "me@photos"},
		"[::1]:9000":   {"-W", "127.0.0.1:9000", "--", "::1"},
		"me@[fe80::1]": {"-W", "127.0.0.1:8787", "--", "me@fe80::1"},
	} {
		want = append([]string{"-oServerAliveInterval=15"}, want...)
		c, err := Dial(server)
		if err != nil {
			t.Fatalf("Dial(%q): %v", server, err)
		}
		// A failing ssh is reported.
		if _, err := c.Inventory(context.Background()); err == nil || !strings.Contains(err.Error(), "ssh failed (exit status 255)") {
			t.Errorf("%q: error %v", server, err)
		}
		c.Close()
		got, err := os.ReadFile(args)
		if err != nil || !slices.Equal(strings.Split(strings.TrimSuffix(string(got), "\n"), "\n"), want) {
			t.Errorf("%q: ssh arguments %q, %v; want %q", server, got, err, want)
		}
		if tr := c.hc.Transport.(*http.Transport); tr.ExpectContinueTimeout != time.Minute || tr.MaxConnsPerHost != 1 {
			t.Errorf("transport waits %v with %d connections", tr.ExpectContinueTimeout, tr.MaxConnsPerHost)
		}
	}
}

func TestDialRefusesServer(t *testing.T) {
	for _, server := range []string{"", ":9000", "-oProxyCommand=x", "me@-oProxyCommand=x", "-l@photos", "photos:", "photos:x", "photos:0", "::1"} {
		if _, err := Dial(server); !errors.Is(err, pics.ErrInvalid) {
			t.Errorf("Dial(%q) = %v", server, err)
		}
	}
}

func TestCloseEndsSSH(t *testing.T) {
	// Both children outlive their closed pipes, so only a kill ends them in time.
	for name, tc := range map[string]struct {
		script string
		want   error
	}{
		"after a request": {`read line; printf 'HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}'; cat >/dev/null; exec sleep 60`, nil},
		"after cancel":    {`cat >/dev/null; exec sleep 60`, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			fakeSSH(t, tc.script)
			c, err := Dial("photos")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := c.Inventory(ctx); !errors.Is(err, tc.want) {
				t.Fatalf("Inventory: %v, want %v", err, tc.want)
			}
			start := time.Now()
			c.Close()
			if len(c.conns) != 1 || c.conns[0].cmd.ProcessState == nil || time.Since(start) > 10*time.Second {
				t.Fatalf("ssh child not ended: %d children, %v", len(c.conns), time.Since(start))
			}
			if _, err := c.Inventory(context.Background()); !errors.Is(err, net.ErrClosed) || len(c.conns) != 1 {
				t.Errorf("after Close: %v, %d children", err, len(c.conns))
			}
		})
	}
}
