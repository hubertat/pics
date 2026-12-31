package archive

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hubertat/pics"
)

// snapshot describes every file below dir, to show that nothing changed.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var s strings.Builder
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			fmt.Fprintln(&s, p)
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		var content []byte
		if e.Type().IsRegular() {
			content, _ = os.ReadFile(p)
		}
		fmt.Fprintln(&s, p, info.Mode(), info.ModTime().UnixNano(), digestOf(string(content)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s.String()
}

// verified runs a verification and returns its lines as "status path".
func verified(run func(func(pics.Check) error) error) (lines []string, err error) {
	err = run(func(c pics.Check) error {
		if (c.Text != "") != (c.Status == "malformed" || c.Status == "unreadable") {
			return fmt.Errorf("text of %+v", c)
		}
		lines = append(lines, c.Status+" "+c.Path)
		return nil
	})
	return lines, err
}

func TestVerify(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	// Every status, without a library above.
	dir := t.TempDir()
	for _, d := range []string{"day", "bad", "plain/.zfs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	line := func(name string) string { return string(digestOf("data")) + "  " + name + "\n" }
	write(t, dir, "day/SHA256SUMS", line("changed.JPG")+line("gone.JPG")+line("link.JPG")+line("ok.JPG")+line("secret.JPG"))
	write(t, dir, "day/ok.JPG", "data")
	write(t, dir, "day/changed.JPG", "DATA")
	write(t, dir, "day/new.MP4", "data")
	write(t, dir, "day/secret.JPG", "data")
	write(t, dir, "day/.pics", "not looked at")
	write(t, dir, "day/.DS_Store", "ignored")
	write(t, dir, "bad/SHA256SUMS", "junk\n")
	write(t, dir, "bad/a.JPG", "data")
	write(t, dir, "plain/b.JPG", "data")
	write(t, dir, "plain/.zfs/snapshot.JPG", "data")
	if err := os.Symlink("ok.JPG", filepath.Join(dir, "day/link.JPG")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "day/secret.JPG"), 0); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	got, err := verified(func(r func(pics.Check) error) error { return Verify(ctx, dir, r) })
	want := []string{
		"malformed bad/SHA256SUMS", "unrecorded bad/a.JPG",
		"changed day/changed.JPG", "missing day/gone.JPG", "unreadable day/link.JPG",
		"unrecorded day/new.MP4", "ok day/ok.JPG", "unreadable day/secret.JPG",
		"unrecorded plain/b.JPG",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v", got, err)
	}
	if after := snapshot(t, dir); after != before {
		t.Errorf("changed:\n%s\n%s", before, after)
	}

	// Cancelled when only the last file was left.
	during, cancelDuring := context.WithCancel(ctx)
	err = Verify(during, dir, func(c pics.Check) error {
		if c.Path == "plain/b.JPG" {
			cancelDuring()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Error("cancelled in the last file:", err)
	}

	stop := errors.New("client gone")
	if err := Verify(ctx, dir, func(pics.Check) error { return stop }); !errors.Is(err, stop) {
		t.Error("report error:", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := Verify(cancelled, dir, func(pics.Check) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Error("cancelled:", err)
	}
}

func TestVerifyLibraryPath(t *testing.T) {
	l, _ := newLibrary(t)
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "2026", testDay} {
		got, err := verified(func(r func(pics.Check) error) error { return l.Verify(ctx, p, r) })
		if err != nil || !slices.Equal(got, []string{"ok " + testDay + "/A.JPG"}) {
			t.Errorf("%q: %q, %v", p, got, err)
		}
	}
	if err := l.Verify(ctx, "2027", nil); !errors.Is(err, pics.ErrNotFound) {
		t.Error(err)
	}
}

func TestVerifyUnlisted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := t.TempDir()
	for _, d := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, dir, d+"/x.JPG", "data")
	}
	if err := os.Chmod(filepath.Join(dir, "a"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "a"), 0o755) })
	got, err := verified(func(r func(pics.Check) error) error { return Verify(ctx, dir, r) })
	if !errors.Is(err, fs.ErrPermission) || !slices.Equal(got, []string{"unreadable a", "unrecorded b/x.JPG"}) {
		t.Errorf("%q, %v", got, err)
	}
}
