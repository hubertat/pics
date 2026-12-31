package app

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
)

const (
	testDay   = "trip/101"
	collMeta  = "version = 1\nrole = \"collection\"\ntitle = \"Trip\"\n"
	dayMeta   = "version = 1\nrole = \"day\"\n"
	libMeta   = "version = 1\nrole = \"library\"\n"
	photoDate = "2025:01:21"
)

var errBroken = errors.New("index is broken")

// failingIndex is a real index whose writes fail.
type failingIndex struct{ Index }

func (failingIndex) PutDay(context.Context, pics.Collection, pics.Day) error { return errBroken }

// unreadableIndex also fails to give the EXIF.
type unreadableIndex struct{ failingIndex }

func (unreadableIndex) Exif(context.Context, string) (map[string]pics.File, error) {
	return nil, errBroken
}

// cancellingIndex cancels the request when the changed day is being indexed.
type cancellingIndex struct {
	Index
	cancel context.CancelFunc
}

func (x cancellingIndex) Exif(ctx context.Context, day string) (map[string]pics.File, error) {
	x.cancel()
	return x.Index.Exif(ctx, day)
}

// lockedIndex fails the test when the index is written without the writer lock.
type lockedIndex struct {
	Index
	t    *testing.T
	dir  string
	puts int
}

func (x *lockedIndex) check() {
	f, err := os.Open(filepath.Join(x.dir, ".pics-lock"))
	if err != nil {
		x.t.Fatal(err)
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		x.t.Error("index written without the writer lock")
	}
}

func (x *lockedIndex) PutDay(ctx context.Context, c pics.Collection, d pics.Day) error {
	x.puts++
	x.check()
	return x.Index.PutDay(ctx, c, d)
}

func (x *lockedIndex) Rebuild(ctx context.Context, fill func(func(pics.Collection, pics.Day) error) error) error {
	x.check()
	return x.Index.Rebuild(ctx, fill)
}

// newApp makes a library with the given files and a built index for it.
func newApp(t *testing.T, files map[string]string) (*App, string) {
	t.Helper()
	all := map[string]string{".pics": libMeta}
	maps.Copy(all, files)
	dir := writeCard(t, all)
	lib, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lib.Close() })
	a := New(lib, openIndex(t, filepath.Join(t.TempDir(), "index")))
	if err := a.EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func openIndex(t *testing.T, path string) *index.Index {
	t.Helper()
	ix, err := index.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	return ix
}

func oneDay() map[string]string {
	return map[string]string{
		"trip/.pics":         collMeta,
		testDay + "/.pics":   dayMeta,
		testDay + "/a.JPG":   photo(photoDate, "SONY", "ILCE-7M4"),
		testDay + "/a.ARW":   "raw without exif",
		testDay + "/v.MP4":   "video",
		testDay + "/bad.JPG": "not a photo",
	}
}

func upload(path, data string, seen ...string) Upload {
	return Upload{Path: path, Size: int64(len(data)), Digest: sum(data), Seen: seen,
		Origin: pics.Origin{Import: time.Date(2026, 10, 31, 18, 4, 5, 0, time.UTC), Source: "DCIM/101"}}
}

// indexed returns the indexed captures by key.
func indexed(t *testing.T, a *App) map[string]pics.Capture {
	t.Helper()
	hits, err := a.Captures(context.Background(), pics.Query{})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]pics.Capture{}
	for _, h := range hits {
		m[h.Capture.Key] = h.Capture
	}
	return m
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRatingAndTagsSaved(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, oneDay())

	c, err := a.SetRating(ctx, testDay, "a", "2")
	if err != nil || c.Rating != "2" {
		t.Fatalf("SetRating = %+v, %v", c, err)
	}
	c, err = a.EditTags(ctx, testDay, "a", []string{"forest"}, nil)
	if err != nil || !slices.Equal(c.Tags, []string{"forest"}) {
		t.Fatalf("EditTags = %+v, %v", c, err)
	}
	meta := read(t, filepath.Join(dir, testDay, ".pics"))
	if !strings.Contains(meta, "a = 2") || !strings.Contains(meta, "forest") {
		t.Errorf(".pics = %q", meta)
	}
	if got := indexed(t, a)["a"]; got.Rating != "2" || !slices.Equal(got.Tags, c.Tags) {
		t.Errorf("indexed %+v", got)
	}
}

func TestIndexFailure(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, oneDay())
	a.ix = failingIndex{a.ix}

	c, err := a.SetRating(ctx, testDay, "a", "1")
	if !errors.Is(err, ErrIndex) || c.Rating != "1" {
		t.Errorf("SetRating = %+v, %v", c, err)
	}
	c, err = a.EditTags(ctx, testDay, "a", []string{"forest"}, nil)
	if !errors.Is(err, ErrIndex) || !slices.Equal(c.Tags, []string{"forest"}) {
		t.Errorf("EditTags = %+v, %v", c, err)
	}
	created, err := a.EnsureDay(ctx, pics.DaySpec{Collection: "trip", Name: "102"})
	if !errors.Is(err, ErrIndex) || !created {
		t.Errorf("EnsureDay = %v, %v", created, err)
	}
	res, err := a.Put(ctx, upload(testDay+"/n.MP4", "new"), strings.NewReader("new"))
	if err != nil || res.Result != "stored" || !strings.Contains(res.Warning, errBroken.Error()) {
		t.Errorf("Put = %+v, %v", res, err)
	}
	if got := read(t, filepath.Join(dir, testDay, "n.MP4")); got != "new" {
		t.Errorf("stored %q", got)
	}

	// Without the EXIF of the index, the files are not read again.
	a.ix = unreadableIndex{failingIndex{a.ix}}
	c, err = a.SetRating(ctx, testDay, "a", "2")
	if !errors.Is(err, ErrIndex) || c.Rating != "2" || c.Files[0].Exif != (pics.Exif{}) {
		t.Errorf("SetRating without EXIF = %+v, %v", c, err)
	}
	d, err := a.Day(ctx, testDay)
	if err != nil || d.Captures[0].Rating != "2" {
		t.Errorf("Day = %+v, %v", d, err)
	}
}

func TestIndexAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	a, _ := newApp(t, oneDay())
	a.ix = cancellingIndex{a.ix, cancel}

	if _, err := a.SetRating(ctx, testDay, "a", "1"); err != nil {
		t.Fatal(err)
	}
	if got := indexed(t, a)["a"].Rating; got != "1" {
		t.Errorf("indexed rating %q", got)
	}
}

func TestEditRefused(t *testing.T) {
	a, _ := newApp(t, map[string]string{
		"trip/.pics":       collMeta,
		testDay + "/.pics": dayMeta,
		testDay + "/a.JPG": "1",
		testDay + "/a.ARW": "2",
		testDay + "/a.DNG": "3",
		"trip/102/.pics":   "version = 2\nrole = \"day\"\n",
		"trip/102/a.JPG":   "4",
	})
	for _, tc := range []struct {
		day, key string
		want     error
	}{
		{testDay, "a", pics.ErrConflict},
		{testDay, "unknown", pics.ErrNotFound},
		{"trip/102", "a", pics.ErrMalformed},
	} {
		if _, err := a.SetRating(context.Background(), tc.day, tc.key, "1"); !errors.Is(err, tc.want) {
			t.Errorf("SetRating %s %s: %v, want %v", tc.day, tc.key, err, tc.want)
		}
		if _, err := a.EditTags(context.Background(), tc.day, tc.key, []string{"x"}, nil); !errors.Is(err, tc.want) {
			t.Errorf("EditTags %s %s: %v, want %v", tc.day, tc.key, err, tc.want)
		}
	}
}

func TestIndexUpdateOrder(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, oneDay())
	ix := &lockedIndex{Index: a.ix, t: t, dir: dir}
	a.ix = ix

	a.SetRating(ctx, testDay, "a", "1")
	a.EditTags(ctx, testDay, "a", []string{"x"}, nil)
	a.EnsureDay(ctx, pics.DaySpec{Collection: "trip", Name: "102"})
	a.Put(ctx, upload(testDay+"/n.MP4", "new"), strings.NewReader("new"))
	if ix.puts != 4 {
		t.Errorf("%d days indexed, want 4", ix.puts)
	}
	if _, err := a.Reindex(ctx); err != nil {
		t.Error(err)
	}
}

func TestExifReadOnce(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, oneDay())
	model := func() string {
		d, err := a.Day(ctx, testDay)
		if err != nil {
			t.Fatal(err)
		}
		// a.JPG is first in the first capture.
		return d.Captures[0].Files[0].Exif.Model
	}
	if got := model(); got != "ILCE-7M4" {
		t.Fatalf("model %q", got)
	}

	// Same name and size: the indexed EXIF is kept.
	p := filepath.Join(dir, testDay, "a.JPG")
	if err := os.WriteFile(p, []byte(photo(photoDate, "SONY", "ILCE-9M3")), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := a.SetRating(ctx, testDay, "a", "1")
	if err != nil || c.Files[0].Exif.Model != "ILCE-7M4" || model() != "ILCE-7M4" {
		t.Errorf("same size: %+v, %v", c.Files, err)
	}

	// Another size: read again.
	if err := os.WriteFile(p, []byte(photo(photoDate, "SONY", "ZV-E1")), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err = a.SetRating(ctx, testDay, "a", "2")
	if err != nil || c.Files[0].Exif.Model != "ZV-E1" || model() != "ZV-E1" {
		t.Errorf("other size: %+v, %v", c.Files, err)
	}
}

// contents reads every file of the library except the lock.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Name() != ".pics-lock" {
			m[p] = read(t, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// queries returns what every library-wide list answers.
func queries(t *testing.T, a *App) []any {
	t.Helper()
	ctx := context.Background()
	collections, err1 := a.Collections(ctx)
	days, err2 := a.Days(ctx, "")
	captures, err3 := a.Captures(ctx, pics.Query{})
	tags, err4 := a.Tags(ctx)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
	return []any{collections, days, captures, tags}
}

func TestReindexRestores(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, map[string]string{"trip/.pics": collMeta})
	// Built up through the App, under an organizational directory too.
	for _, day := range []pics.DaySpec{
		{Collection: "trip", Name: "101", Date: "2025-01-21"},
		{Collection: "2026/hills", CollectionTitle: "Hills", Name: "102"},
	} {
		if _, err := a.EnsureDay(ctx, day); err != nil {
			t.Fatal(err)
		}
		data := photo(photoDate, "SONY", day.Name)
		res, err := a.Put(ctx, upload(day.Collection+"/"+day.Name+"/p"+day.Name+".JPG", data), strings.NewReader(data))
		if err != nil || res != (PutResult{Result: "stored"}) {
			t.Fatalf("Put = %+v, %v", res, err)
		}
	}
	if _, err := a.SetRating(ctx, testDay, "p101", "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.EditTags(ctx, "2026/hills/102", "p102", []string{"snow"}, nil); err != nil {
		t.Fatal(err)
	}

	want, before := queries(t, a), contents(t, dir)

	a.ix = openIndex(t, filepath.Join(t.TempDir(), "new"))
	if err := a.EnsureIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if got := queries(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after reindex %+v\nwant %+v", got, want)
	}
	if !maps.Equal(contents(t, dir), before) {
		t.Error("reindex changed the archive")
	}
}

func TestOrganizationalDirectory(t *testing.T) {
	ctx := context.Background()
	a, _ := newApp(t, map[string]string{
		"trip/.pics":       collMeta,
		"trip/x/101/.pics": dayMeta,
		"trip/x/101/a.JPG": "1",
	})
	if _, err := a.SetRating(ctx, "trip/x/101", "a", "1"); err != nil {
		t.Fatal(err)
	}
	want := queries(t, a)
	if _, err := a.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	if got := queries(t, a); !reflect.DeepEqual(got, want) {
		t.Errorf("after reindex %+v\nwant %+v", got, want)
	}
}

func TestReindexProblems(t *testing.T) {
	files := oneDay()
	files[testDay+"/.pics"] = dayMeta + "[ratings]\ngone = 1\n"
	files["stray/.pics"] = dayMeta
	a, _ := newApp(t, files)

	problems, err := a.Reindex(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, p := range problems {
		paths = append(paths, p.Path)
	}
	if want := []string{"stray", testDay}; !slices.Equal(paths, want) {
		t.Errorf("problems %+v, want paths %v", problems, want)
	}
}

func TestReindexFailureKeepsIndex(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, oneDay())
	locked := filepath.Join(dir, "zz")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	if _, err := a.Reindex(ctx); err == nil {
		t.Fatal("a directory that cannot be listed did not abort")
	}
	if n := len(indexed(t, a)); n != 2 {
		t.Errorf("%d captures left, want 2", n)
	}
}

func TestEnsureIndexKeepsCurrent(t *testing.T) {
	a, dir := newApp(t, oneDay())
	if err := os.Remove(filepath.Join(dir, testDay, "bad.JPG")); err != nil {
		t.Fatal(err)
	}
	if err := a.EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := indexed(t, a)["bad"]; !ok {
		t.Error("an index with the current schema was rebuilt")
	}
}

// unread fails the test when the body of an upload is read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.EOF
}

func TestPutExisting(t *testing.T) {
	ctx := context.Background()
	a, _ := newApp(t, oneDay())

	for _, tc := range []struct {
		data, want string
		err        error
	}{
		{data: "video", want: "recorded"},
		{data: "video", want: "present"},
		{data: "other", err: pics.ErrConflict},
	} {
		res, err := a.Put(ctx, upload(testDay+"/v.MP4", tc.data), unread{t})
		if res != (PutResult{Result: tc.want}) || !errors.Is(err, tc.err) {
			t.Errorf("Put %q = %+v, %v; want %q, %v", tc.data, res, err, tc.want, tc.err)
		}
	}
	inv, err := a.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inv.Files, pics.Entry{Path: testDay + "/v.MP4", Size: 5, Digest: sum("video")}) {
		t.Errorf("inventory %+v", inv.Files)
	}
}

// atEOF runs do when the whole body has been read.
type atEOF struct {
	r  io.Reader
	do func()
}

func (a atEOF) Read(p []byte) (int, error) {
	n, err := a.r.Read(p)
	if err == io.EOF {
		a.do()
	}
	return n, err
}

func TestPutDiscardsRefused(t *testing.T) {
	a, dir := newApp(t, oneDay())
	body := atEOF{strings.NewReader("new"), func() {
		if err := os.WriteFile(filepath.Join(dir, testDay, "n.MP4"), []byte("first"), 0o644); err != nil {
			t.Error(err)
		}
	}}
	if _, err := a.Put(context.Background(), upload(testDay+"/n.MP4", "new"), body); !errors.Is(err, pics.ErrConflict) {
		t.Fatalf("Put: %v", err)
	}
	left, err := filepath.Glob(filepath.Join(dir, testDay, ".pics-tmp-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("left %q, %v", left, err)
	}
}
