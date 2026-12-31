package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
	"github.com/hubertat/pics/web"
)

// runPics runs one command; terminal says what the terminal check answers.
func runPics(t *testing.T, terminal bool, input string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(t.Context(), args, strings.NewReader(input), &out, &errOut, func(any) bool { return terminal })
	return code, out.String(), errOut.String()
}

func write(t *testing.T, dir string, files map[string]string) {
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(content), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

func newDir(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	write(t, dir, files)
	return dir
}

func newLibrary(t *testing.T) string {
	return newDir(t, map[string]string{".pics": "version = 1\nrole = \"library\"\n"})
}

func card(t *testing.T) string {
	return newDir(t, map[string]string{"DCIM/100/a.JPG": "jpeg a", "DCIM/100/a.ARW": "raw a", "DCIM/101/b.JPG": "jpeg b", "MISC/x.txt": "x"})
}

// tree is what the archive holds below dir, without the index and the lock.
func tree(t *testing.T, dir string) string {
	var all strings.Builder
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || strings.HasPrefix(e.Name(), ".pics-index") || e.Name() == ".pics-lock" {
			return err
		}
		var content []byte
		if !e.IsDir() {
			content, err = os.ReadFile(filepath.Join(dir, p))
		}
		fmt.Fprintf(&all, "%s %q\n", p, content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

// serve puts the library behind the real web handler, and into PATH an ssh that
// leads there. It returns the file that lists the process ids of the ssh children.
func serve(t *testing.T, library string, wrap func(http.Handler) http.Handler) (pids string) {
	lib, err := archive.Open(library)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lib.Close() })
	ix, err := index.Open(filepath.Join(t.TempDir(), "index"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	a := app.New(lib, ix)
	if err := a.EnsureIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	h, err := web.Handler(a, "127.0.0.1:8787")
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		h = wrap(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	bin := t.TempDir()
	pids = filepath.Join(bin, "pids")
	script := fmt.Sprintf("#!/bin/sh\necho $$ >>'%s'\nexec nc 127.0.0.1 %d\n", pids, srv.Listener.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return pids
}

func contains(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, tc := range []struct {
		args, stdout, stderr string
		code                 int
	}{
		{"", "", "usage: pics COMMAND", 2},
		{"help", "usage: pics COMMAND", "", 0},
		{"help verify", "usage: pics verify", "", 0},
		{"import -h", "usage: pics import", "", 0},
		{"web dir --help", "usage: pics web", "", 0},
		{"browse", "", `unknown command "browse"`, 2},
	} {
		code, stdout, stderr := runPics(t, false, "", strings.Fields(tc.args)...)
		if code != tc.code || !strings.Contains(stdout, tc.stdout) || !strings.Contains(stderr, tc.stderr) {
			t.Errorf("%q: code %d, stdout %q, stderr %q", tc.args, code, stdout, stderr)
		}
	}
}

func TestWrongArguments(t *testing.T) {
	lib := newLibrary(t)
	for _, tc := range [][2]string{ // arguments, message
		{"import card --server photos --collection c", "no terminal"},
		{"import card --collection c --plan", "--server"},
		{"import card other --server photos --collection c --plan", "one SOURCE"},
		{"import --server photos --collection c --plan -- card --yes", "one SOURCE"},
		{"import card --server photos --collection ../c --plan", "--collection"},
		{"import card --server -oProxyCommand=x --collection c --plan", "want [user@]host[:port]"},
		{"verify", "one directory"},
		{"verify a b", "one directory"},
		{"reindex", "one library directory"},
		{"reindex --nope " + lib, "-nope"},
		{"web --listen 8787 " + lib, "--listen"},
	} {
		code, _, stderr := runPics(t, false, "", strings.Fields(tc[0])...)
		if code != 2 || !strings.Contains(stderr, tc[1]) {
			t.Errorf("%s: code %d, stderr %q", tc[0], code, stderr)
		}
	}
}

func TestIndexFlag(t *testing.T) {
	lib := newLibrary(t)
	bad := filepath.Join(lib, "x.sqlite")
	for _, order := range []string{"--index INDEX LIB", "LIB --index INDEX"} { // flags before and after
		ix := filepath.Join(t.TempDir(), "i")
		code, _, stderr := runPics(t, false, "", strings.Fields("reindex "+strings.NewReplacer("INDEX", ix, "LIB", lib).Replace(order))...)
		if _, err := os.Stat(ix); code != 0 || err != nil {
			t.Errorf("%s: code %d, %v: %s", order, code, err, stderr)
		}
	}
	code, _, stderr := runPics(t, false, "", "reindex", lib, "--index", bad)
	if _, err := os.Lstat(bad); code != 2 || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("bad name: code %d, file: %v, stderr %s", code, err, stderr)
	}
}

func TestEmptyMountWriters(t *testing.T) {
	for _, command := range []string{"web", "tui", "reindex"} {
		dir := t.TempDir()
		code, _, stderr := runPics(t, false, "", command, dir)
		if code != 1 || tree(t, dir) != ". \"\"\n" {
			t.Errorf("%s: code %d, holds %s", command, code, tree(t, dir))
		}
		contains(t, stderr, "version = 1\nrole = \"library\"")
	}
}

func TestReindexProblems(t *testing.T) {
	lib := newLibrary(t)
	write(t, lib, map[string]string{
		"c/.pics":     "version = 1\nrole = \"collection\"\n",
		"c/100/.pics": "version = 1\nrole = \"day\"\n[ratings]\ngone = 1\n",
	})
	code, stdout, _ := runPics(t, false, "", "reindex", lib)
	if code != 3 {
		t.Errorf("code %d", code)
	}
	contains(t, stdout, `c/100: rating for "gone"`, "1 problem\n")
}

func TestVerify(t *testing.T) {
	const sum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824  a\n" // "hello"
	for _, tc := range []struct {
		name  string
		files map[string]string
		code  int
		want  []string
	}{
		{"ok", map[string]string{"a": "hello", "SHA256SUMS": sum}, 0, []string{"1 checked, 1 ok\n"}},
		{"changed", map[string]string{"a": "other", "SHA256SUMS": sum}, 3, []string{"changed     a\n", "1 checked, 1 changed\n"}},
		{"malformed sums", map[string]string{"a": "hello", "SHA256SUMS": "junk\n"}, 3, []string{"malformed   SHA256SUMS: ", "1 unrecorded, 1 malformed"}},
		{"empty mount", nil, 1, nil},
	} {
		code, stdout, stderr := runPics(t, false, "", "verify", newDir(t, tc.files))
		if code != tc.code {
			t.Errorf("%s: code %d, stderr %s", tc.name, code, stderr)
		}
		contains(t, stdout, tc.want...)
	}
}

func TestVerifyIncomplete(t *testing.T) {
	dir := newDir(t, map[string]string{"a": "hello", "locked/b": "x"})
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	code, stdout, _ := runPics(t, false, "", "verify", dir)
	if code != 1 {
		t.Errorf("code %d", code)
	}
	contains(t, stdout, "unreadable  locked", "INCOMPLETE")
	if _, stdout, _ = runPics(t, false, "", "verify", dir, "--json"); strings.Contains(stdout, "done") {
		t.Errorf("done after an incomplete traversal: %s", stdout)
	}
}

func TestVerifyServer(t *testing.T) {
	lib := newLibrary(t)
	write(t, lib, map[string]string{"c/a": "x"})
	serve(t, lib, nil)
	code, stdout, stderr := runPics(t, false, "", "verify", "--server", "photos", "c", "--json")
	if want := `{"path":"c/a","status":"unrecorded"}` + "\n" + `{"done":true}` + "\n"; code != 3 || stdout != want {
		t.Errorf("code %d, stdout %q, stderr %s", code, stdout, stderr)
	}
	if code, _, _ := runPics(t, false, "", "verify", "--server", "photos", "../c"); code != 2 {
		t.Errorf("invalid path: code %d", code)
	}
	if code, _, stderr := runPics(t, false, "", "verify", "--server", "photos", "nope"); code != 1 || !strings.Contains(stderr, `server: not found: "nope"`) {
		t.Errorf("missing path: code %d, stderr %q", code, stderr)
	}
}

func TestImport(t *testing.T) {
	lib, src := newLibrary(t), card(t)
	serve(t, lib, nil)
	imp := func(terminal bool, input string, more ...string) (int, string, string) {
		return runPics(t, terminal, input, append([]string{"import", src, "--server", "photos", "--collection", "trip"}, more...)...)
	}
	untouched := tree(t, lib)

	// On a terminal that would say yes to anything, --plan still copies nothing.
	code, stdout, stderr := imp(true, "\n\n\ny\n", "--plan")
	if code != 3 || tree(t, lib) != untouched {
		t.Errorf("--plan: code %d, stderr %q, archive:\n%s", code, stderr, tree(t, lib))
	}
	contains(t, stdout, "CAPTURES  FILES", "new day", "2 new", "4 files on the card", "3  to copy, 17 B",
		"MISC/x.txt: outside day directories", "1  will NOT be copied", "1 JPEG, 1 RAW: 2 new")

	if code, _, _ := imp(false, "", "--plan", "--only", "102"); code != 2 {
		t.Errorf("--only with an unknown day: code %d", code)
	}
	code, stdout, _ = imp(true, "\n\n\nn\n")
	if code != 3 || tree(t, lib) != untouched {
		t.Errorf("not confirmed: code %d, archive:\n%s", code, tree(t, lib))
	}
	contains(t, stdout, "Copy 3 files (17 B) to photos? [y/N]", "Nothing copied.")

	// Day 3 does not exist; the second answer picks the second day.
	code, stdout, stderr = imp(true, "3\n2\nAfternoon walk\ny\n", "--title", "The trip")
	if code != 3 {
		t.Errorf("chosen day: code %d, stderr %s", code, stderr)
	}
	contains(t, stdout, `There is no day "3".`, "Description of the new day 101", "files not selected\n", "DCIM/100/a.JPG: not selected", "1  copied and verified now")
	contains(t, tree(t, lib), `trip/101/b.JPG "jpeg b"`, "Afternoon walk", "The trip")
	if strings.Contains(tree(t, lib), "trip/100") {
		t.Error("copied a day that was not chosen")
	}

	code, stdout, stderr = imp(false, "", "--yes")
	if code != 3 || stderr != "" {
		t.Errorf("--yes: code %d, stderr %q", code, stderr)
	}
	contains(t, stdout, "2  copied and verified now", "1  already in the archive, matched", "1  NOT in the archive:")

	if err := os.RemoveAll(filepath.Join(src, "MISC")); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = imp(false, "", "--yes")
	if code != 0 {
		t.Errorf("again: code %d", code)
	}
	contains(t, stdout, "Nothing to copy.", "All files on the card are in the archive.")

	// Another collection has it all already, which the verdict must not hide.
	_, stdout, _ = runPics(t, false, "", "import", src, "--server", "photos", "--collection", "other", "--plan")
	contains(t, stdout, "2 files of 100 at trip/100", "3  only elsewhere in the archive, not copied")
}

func TestImportJoins(t *testing.T) {
	lib := newLibrary(t)
	serve(t, lib, nil)
	imp := func(files map[string]string, more ...string) string {
		_, stdout, _ := runPics(t, false, "", append([]string{"import", newDir(t, files), "--server", "photos", "--collection", "trip"}, more...)...)
		return stdout
	}
	imp(map[string]string{"100/a.JPG": "jpeg", "100/b.JPG": "b"}, "--yes")
	second := map[string]string{"100/a.ARW": "raw", "100/b.JPG": "another b", "100/c.JPG": "c"}
	contains(t, imp(second, "--plan"), "JOINS", "100/a: adds a.ARW", "2 JPEG, 1 RAW: 2 new, 1 conflict", "100/b.JPG: conflict")
	if stdout := imp(second, "--plan", "--only", "100/c"); strings.Contains(stdout, "JOINS") {
		t.Errorf("a file that is not copied is said to join:\n%s", stdout)
	}
}

func TestImportUnrecorded(t *testing.T) {
	lib := newLibrary(t)
	write(t, lib, map[string]string{"trip/.pics": "version = 1\nrole = \"collection\"\n",
		"trip/100/.pics": "version = 1\nrole = \"day\"\n", "trip/100/a.JPG": "jpeg a"})
	serve(t, lib, nil)
	src := newDir(t, map[string]string{"100/a.JPG": "jpeg a", "100/n.JPG": "new"})
	code, stdout, _ := runPics(t, true, "\ny\n", "import", src, "--server", "photos", "--collection", "trip")
	if code != 0 {
		t.Errorf("code %d", code)
	}
	contains(t, stdout, "1  to copy, 3 B", "1  to verify and record", "Copy 1 file (3 B), verify and record 1, to photos?",
		"1  copied and verified now", "1  already there, verified now and recorded")
}

func TestImportIncompleteScan(t *testing.T) {
	serve(t, newLibrary(t), nil)
	src := newDir(t, map[string]string{"100/a.JPG": "jpeg"})
	locked := filepath.Join(src, "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	args := []string{"import", src, "--server", "photos", "--collection", "trip"}
	_, stdout, _ := runPics(t, true, "\n\nn\n", args...)
	contains(t, stdout, "The card scan is INCOMPLETE.\nCopy 1 file")

	code, stdout, _ := runPics(t, false, "", append(args, "--yes")...)
	if code != 3 {
		t.Errorf("code %d", code)
	}
	_, final, _ := strings.Cut(stdout, "copied and verified now")
	contains(t, final, "SCAN INCOMPLETE", "locked")
}

func TestImportFailedFile(t *testing.T) {
	serve(t, newLibrary(t), func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/a.ARW") {
				w.WriteHeader(http.StatusInsufficientStorage)
				io.WriteString(w, `{"error":"disk full"}`)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	code, stdout, _ := runPics(t, false, "", "import", card(t), "--server", "photos", "--collection", "trip", "--yes")
	if code != 1 {
		t.Errorf("code %d", code)
	}
	contains(t, stdout, "2  copied and verified now", "disk full", "PARTLY in the archive", "100/a\n")
}

// onWrite calls do when text is written.
type onWrite struct {
	bytes.Buffer
	text string
	do   func()
}

func (w *onWrite) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.text) {
		w.do()
	}
	return w.Buffer.Write(p)
}

func TestInterruptAtPrompt(t *testing.T) {
	lib := newLibrary(t)
	serve(t, lib, nil)
	untouched := tree(t, lib)
	ctx, cancel := context.WithCancel(t.Context())
	silent, _ := io.Pipe() // nobody answers
	out := &onWrite{text: "Days to copy", do: cancel}
	code := run(ctx, []string{"import", card(t), "--server", "photos", "--collection", "trip"}, silent, out, io.Discard,
		func(any) bool { return true })
	if code != 130 || tree(t, lib) != untouched {
		t.Errorf("code %d, archive:\n%s", code, tree(t, lib))
	}
	contains(t, out.String(), "4  NOT in the archive:", "DCIM/100/a.JPG: not sent", "Interrupted.")
}

func TestInterruptDuringImport(t *testing.T) {
	lib := newLibrary(t)
	temps := func() []string {
		found, _ := filepath.Glob(filepath.Join(lib, "trip", "100", ".pics-tmp-*"))
		return found
	}
	ctx, cancel := context.WithCancel(t.Context())
	during := 0
	interrupt := sync.OnceFunc(func() {
		during = len(temps())
		cancel()
		time.Sleep(200 * time.Millisecond) // the client gives up meanwhile
	})
	pids := serve(t, lib, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				r.Body = io.NopCloser(io.TeeReader(r.Body, &onWrite{text: "x", do: interrupt})) // at the first read
			}
			h.ServeHTTP(w, r)
		})
	})
	src := newDir(t, map[string]string{"100/a.JPG": strings.Repeat("x", 16<<20)})
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"import", src, "--server", "photos", "--collection", "trip", "--yes"}, nil, &out, &errOut,
		func(any) bool { return true })
	if code != 130 {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
	contains(t, out.String(), "1  NOT in the archive:", "100/a.JPG", "Interrupted.")
	contains(t, errOut.String(), "\r\x1b[Kcopying ")

	for wait := time.Now().Add(5 * time.Second); len(temps()) > 0 && time.Now().Before(wait); {
		time.Sleep(10 * time.Millisecond)
	}
	if during != 1 || len(temps()) != 0 {
		t.Errorf("temporary files: %d during the upload, then %v", during, temps())
	}
	b, err := os.ReadFile(pids)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(string(b)) {
		if pid, err := strconv.Atoi(field); err != nil || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			t.Errorf("ssh child %s is still there", field)
		}
	}
}

func TestWeb(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	stdout, w := io.Pipe()
	code := make(chan int)
	lib := newLibrary(t)
	go func() {
		code <- run(ctx, []string{"web", lib, "--listen", "127.0.0.1:0"}, nil, w, io.Discard, isTerminal)
		w.Close()
	}()
	first, err := bufio.NewReader(stdout).ReadString('\n')
	url, ok := strings.CutPrefix(strings.TrimSpace(first), "listening on ")
	if err != nil || !ok {
		t.Fatalf("printed %q, %v", first, err)
	}
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status %d", resp.StatusCode)
	}

	// The desktop client needs HTTP/2 without TLS.
	h2 := &http.Transport{Protocols: new(http.Protocols)}
	h2.Protocols.SetUnencryptedHTTP2(true)
	defer h2.CloseIdleConnections()
	if resp, err := (&http.Client{Transport: h2}).Get(url + "/api/v1/tags"); err != nil || resp.ProtoMajor != 2 || resp.StatusCode != http.StatusOK {
		t.Errorf("HTTP/2: %v, %v", resp, err)
	} else {
		resp.Body.Close()
	}

	busy := strings.TrimPrefix(url, "http://")
	if code, _, stderr := runPics(t, false, "", "web", lib, "--listen", busy); code != 1 || !strings.Contains(stderr, busy+": bind: address already in use") {
		t.Errorf("busy port: code %d, stderr %q", code, stderr)
	}

	cancel()
	if got := <-code; got != 0 {
		t.Errorf("stopped with code %d", got)
	}
}
