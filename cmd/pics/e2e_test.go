package main

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestEndToEnd runs the built binary: serve, import over ssh, verify, rate over HTTP,
// restart without the index, import again.
func TestEndToEnd(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "pics")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	lib := newLibrary(t)
	src := card(t)
	check(os.RemoveAll(filepath.Join(src, "MISC"))) // outside day directories: both imports would exit 3
	srcBefore := tree(t, src)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	addr := ln.Addr().String()
	ln.Close()

	// The fake ssh of main_test.go, leading to the server.
	script := "#!/bin/sh\nexec nc " + strings.Replace(addr, ":", " ", 1) + "\n"
	check(os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// The context kills a server that stop has not ended.
	var srv *exec.Cmd
	start := func() {
		srv = exec.CommandContext(t.Context(), bin, "web", lib, "--listen", addr)
		check(srv.Start())
		for range 500 {
			if c, err := net.Dial("tcp", addr); err == nil {
				c.Close()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("web does not listen on " + addr)
	}
	stop := func() {
		p := srv.Process
		defer time.AfterFunc(10*time.Second, func() { p.Kill() }).Stop() // a server that ignores SIGTERM
		check(p.Signal(syscall.SIGTERM))
		if err := srv.Wait(); err != nil {
			t.Fatalf("web after SIGTERM: %v", err)
		}
	}
	command := func(args ...string) (string, int) {
		cmd := exec.Command(bin, args...)
		out, err := cmd.CombinedOutput()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	call := func(method, path string, form url.Values) string {
		req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(form.Encode()))
		check(err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := http.DefaultClient.Do(req)
		check(err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %s, %v", method, path, resp.Status, err)
		}
		return string(body)
	}
	imp := []string{"import", src, "--server", "photos", "--collection", "trip", "--yes"}

	start()
	if out, code := command(imp...); code != 0 {
		t.Fatalf("first import: code %d:\n%s", code, out)
	}
	if out, code := command("verify", filepath.Join(lib, "trip")); code != 0 {
		t.Fatalf("verify: code %d:\n%s", code, out)
	}
	call("POST", "/rating/trip/100/a", url.Values{"rating": {"2"}})

	stop()
	check(os.Remove(filepath.Join(lib, ".pics-index.sqlite")))
	start()
	if !strings.Contains(call("GET", "/day/trip/100", nil), `-r2" aria-pressed="true"`) {
		t.Fatal("day page after restart lacks the rating")
	}
	if !strings.Contains(call("GET", "/find?rating=2", nil), "/capture/trip/100/a") {
		t.Fatal("find after restart misses the rated capture")
	}
	pf, err := os.ReadFile(filepath.Join(lib, "trip", "100", ".pics"))
	if !strings.Contains(string(pf), "a = 2") {
		t.Fatalf(".pics lacks the rating: %v\n%s", err, pf)
	}

	before := tree(t, lib)
	if out, code := command(imp...); code != 0 || !strings.Contains(out, "Nothing to copy.") {
		t.Fatalf("second import: code %d:\n%s", code, out)
	}
	if tree(t, lib) != before || tree(t, src) != srcBefore {
		t.Fatal("second import changed the archive or the card")
	}
	stop()

	if _, err := exec.LookPath("shasum"); err != nil {
		t.Log("shasum is missing: checksum step skipped")
		return
	}
	sum := exec.Command("shasum", "-a", "256", "-c", "SHA256SUMS")
	sum.Dir = filepath.Join(lib, "trip", "100")
	if out, err := sum.CombinedOutput(); err != nil {
		t.Fatalf("shasum: %v\n%s", err, out)
	}
}
