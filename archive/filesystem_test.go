package archive

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hubertat/pics"
)

func TestOpenRefuses(t *testing.T) {
	for _, content := range []string{"", "version = 1\nrole = \"collection\"\n", "version = 2\nrole = \"library\"\n"} {
		dir := t.TempDir()
		if content != "" {
			write(t, dir, ".pics", content)
		}
		before := snapshot(t, dir)
		if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "version = 1\nrole = \"library\"") {
			t.Errorf("%q: %v", content, err)
		}
		if after := snapshot(t, dir); after != before {
			t.Errorf("%q: something was created: %s", content, after)
		}
	}
}

func TestInventory(t *testing.T) {
	l, dir := newLibrary(t)
	for _, name := range []string{"A.JPG", "GONE.MP4"} {
		if err := put(l, name, "data"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, testDay, "GONE.MP4")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, testDay+"/B.JPG", "unrecorded")
	if err := os.Symlink("A.JPG", filepath.Join(dir, testDay, "LINK.JPG")); err != nil {
		t.Fatal(err)
	}
	if err := ensure(l, "2026/kampinos", "empty"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "2026/kampinos/empty/.pics", dayHead+"[captures]\nx = [\"x.DNG\"]\n")
	// A collection with a malformed .pics still has its days.
	if err := ensure(l, "tatry", "bad"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "tatry/.pics", "version = 1\n")
	write(t, dir, "tatry/bad/SHA256SUMS", "junk\n")
	if err := os.Symlink("2026", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "loose"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "loose/.pics", dayHead) // a day outside any collection

	files, days, problems, err := l.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []pics.Entry{
		{Path: testDay + "/A.JPG", Size: 4, Digest: digestOf("data")},
		{Path: testDay + "/B.JPG", Size: 10},
		{Path: testDay + "/GONE.MP4", Digest: digestOf("data"), Missing: true},
	}
	if !slices.Equal(files, wantFiles) {
		t.Errorf("files: %+v", files)
	}
	wantDays := []pics.DayState{{Path: testDay}, {Path: "2026/kampinos/empty", Captures: map[string][]string{"x": {"x.DNG"}}}, {Path: "tatry/bad"}}
	if !reflect.DeepEqual(days, wantDays) {
		t.Errorf("days: %+v", days)
	}
	var at []string
	for _, p := range problems {
		at = append(at, p.Path)
	}
	if want := []string{"link", "loose", "tatry/.pics", testDay + "/LINK.JPG", "tatry/bad/SHA256SUMS"}; !slices.Equal(at, want) {
		t.Errorf("problems: %+v", problems)
	}
}

func TestWalk(t *testing.T) {
	l, dir := newLibrary(t)
	write(t, dir, "2026/kampinos/.pics", "version = 1\nrole = \"collection\"\ntitle = \"Kampinos\"\n")
	// The root of an ext4 disk has one, which only root can list.
	if err := os.Mkdir(filepath.Join(dir, "lost+found"), 0); err != nil {
		t.Fatal(err)
	}
	want := pics.Collection{Path: "2026/kampinos", Title: "Kampinos"}
	_, err := l.Walk(ctx, func(c pics.Collection, _ string) error {
		if c != want {
			t.Error(c)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	if c, err := l.Collection("2026/kampinos"); err != nil || c != want {
		t.Error(c, err)
	}
	if _, err := l.Collection("2026"); !errors.Is(err, pics.ErrNotFound) {
		t.Error("organizational:", err)
	}
}

func TestOpenFile(t *testing.T) {
	l, dir := newLibrary(t)
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "2026/loose.JPG", "not archived")
	if err := os.Mkdir(filepath.Join(dir, testDay, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := l.OpenFile(testDay + "/A.JPG")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if b, err := io.ReadAll(f); string(b) != "data" || err != nil {
		t.Error(string(b), err)
	}
	for _, p := range []string{testDay, testDay + "/sub", testDay + "/B.JPG", "2026/loose.JPG"} {
		if _, err := l.OpenFile(p); !errors.Is(err, pics.ErrNotFound) {
			t.Error(p, err)
		}
	}
}

func TestCheckIndex(t *testing.T) {
	l, dir := newLibrary(t)
	outside := t.TempDir()
	link := filepath.Join(outside, "library")
	if err := os.Symlink(filepath.Join(dir, "2026"), link); err != nil {
		t.Fatal(err)
	}
	write(t, dir, testDay+"/A.JPG", "data")
	photo := filepath.Join(outside, ".pics-index-photo")
	if err := os.Symlink(filepath.Join(dir, testDay, "A.JPG"), photo); err != nil {
		t.Fatal(err)
	}
	for path, ok := range map[string]bool{
		filepath.Join(dir, ".pics-index.sqlite"):       true,
		filepath.Join(dir, "2026", ".pics-index-x.db"): true,
		filepath.Join(outside, "x.sqlite"):             true,
		filepath.Join(dir, "x.sqlite"):                 false,
		filepath.Join(dir, ".pics-lock"):               false,
		filepath.Join(link, "x.sqlite"):                false,
		link + "/../x.sqlite":                          false, // the parent of the target
		photo:                                          false,
	} {
		if err := l.CheckIndex(path); ok != (err == nil) || err != nil && !errors.Is(err, pics.ErrInvalid) {
			t.Error(path, err)
		}
	}
	t.Chdir(dir)
	if err := l.CheckIndex("x.sqlite"); !errors.Is(err, pics.ErrInvalid) {
		t.Error("relative:", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.sqlite")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("created", err)
	}
}
