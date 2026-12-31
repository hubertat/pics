package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/hubertat/pics"
)

var taken = time.Date(2025, 1, 21, 10, 0, 0, 0, time.UTC)

func open(t *testing.T, path string) *Index {
	t.Helper()
	x, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

// fresh returns an index built with no content, as EnsureIndex leaves it.
func fresh(t *testing.T) *Index {
	t.Helper()
	x := open(t, filepath.Join(t.TempDir(), "x.sqlite"))
	if err := x.Rebuild(context.Background(), fill(pics.Collection{})); err != nil {
		t.Fatal(err)
	}
	return x
}

// capture has a JPEG and a RAW with EXIF.
func capture(key string, r pics.Rating, tags ...string) pics.Capture {
	return pics.Capture{
		Key: key,
		Files: []pics.File{
			{Name: key + ".JPG", Size: 10, Digest: "d1", Exif: pics.Exif{Taken: taken, Make: "SONY", Model: "A7", Orientation: 1}},
			{Name: key + ".ARW", Size: 20, Digest: "d2", Exif: pics.Exif{Taken: taken, Make: "SONY", Model: "A7", Orientation: 1}},
		},
		Rating: r,
		Tags:   tags,
	}
}

func day(path string, caps ...pics.Capture) pics.Day {
	return pics.Day{Path: path, Date: "2025-01-21", Title: "Walk", Captures: caps}
}

// fill puts days into collection c.
func fill(c pics.Collection, days ...pics.Day) func(func(pics.Collection, pics.Day) error) error {
	return func(put func(pics.Collection, pics.Day) error) error {
		for _, d := range days {
			if err := put(c, d); err != nil {
				return err
			}
		}
		return nil
	}
}

func keys(hits []pics.Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Day+"/"+h.Capture.Key)
	}
	return out
}

func TestSchemaVersion(t *testing.T) {
	ctx := context.Background()
	x := open(t, filepath.Join(t.TempDir(), "x.sqlite"))
	if ok, err := x.SchemaOK(ctx); err != nil || ok {
		t.Fatalf("new file: SchemaOK = %v, %v", ok, err)
	}
	if err := x.Rebuild(ctx, fill(pics.Collection{Path: "c"})); err != nil {
		t.Fatal(err)
	}
	if ok, err := x.SchemaOK(ctx); err != nil || !ok {
		t.Fatalf("after Rebuild: SchemaOK = %v, %v", ok, err)
	}
	if _, err := x.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := x.SchemaOK(ctx); ok {
		t.Fatal("user_version 99 passed SchemaOK")
	}
	if err := x.Rebuild(ctx, fill(pics.Collection{Path: "c"})); err != nil {
		t.Fatal(err)
	}
	if ok, err := x.SchemaOK(ctx); err != nil || !ok {
		t.Fatalf("Rebuild over version 99: SchemaOK = %v, %v", ok, err)
	}
	if err := x.PutDay(ctx, pics.Collection{Path: "c"}, day("c/d", capture("k", pics.Unrated))); err != nil {
		t.Fatalf("PutDay after Rebuild: %v", err)
	}

	// A database of another version with a foreign table named like ours is replaced.
	foreign := filepath.Join(t.TempDir(), "foreign.sqlite")
	f, err := Open(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("CREATE TABLE collections (foo TEXT); PRAGMA user_version = 9"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	y := open(t, foreign)
	if ok, err := y.SchemaOK(ctx); err != nil || ok {
		t.Fatalf("version 9: SchemaOK = %v, %v", ok, err)
	}
	if err := y.Rebuild(ctx, fill(pics.Collection{Path: "c"})); err != nil {
		t.Fatalf("Rebuild over foreign table: %v", err)
	}
	if ok, err := y.SchemaOK(ctx); err != nil || !ok {
		t.Fatalf("after Rebuild of foreign file: SchemaOK = %v, %v", ok, err)
	}
}

func TestRebuildErrorKeepsOldContent(t *testing.T) {
	ctx := context.Background()
	c := pics.Collection{Path: "c"}
	x := open(t, filepath.Join(t.TempDir(), "x.sqlite"))
	if err := x.Rebuild(ctx, fill(c, day("c/old", capture("k", pics.Unrated)))); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := x.Rebuild(ctx, func(put func(pics.Collection, pics.Day) error) error {
		if err := put(c, day("c/new", capture("k", pics.Unrated))); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Rebuild error = %v", err)
	}
	hits, err := x.Captures(ctx, pics.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"c/old/k"}; !reflect.DeepEqual(keys(hits), want) {
		t.Errorf("after failed Rebuild: %v, want %v", keys(hits), want)
	}
}

func TestSecondConnectionReadsOldRowsDuringRebuild(t *testing.T) {
	ctx := context.Background()
	c := pics.Collection{Path: "c"}
	path := filepath.Join(t.TempDir(), "x.sqlite")
	x := open(t, path)
	other := open(t, path)
	if err := x.Rebuild(ctx, fill(c, day("c/old", capture("k", pics.Unrated)))); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := x.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v; want wal", mode, err)
	}

	var during []string
	err := x.Rebuild(ctx, func(put func(pics.Collection, pics.Day) error) error {
		if err := put(c, day("c/new", capture("k", pics.Unrated))); err != nil {
			return err
		}
		hits, err := other.Captures(ctx, pics.Query{})
		during = keys(hits)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"c/old/k"}; !reflect.DeepEqual(during, want) {
		t.Errorf("reader during Rebuild saw %v, want %v", during, want)
	}
	hits, err := other.Captures(ctx, pics.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"c/new/k"}; !reflect.DeepEqual(keys(hits), want) {
		t.Errorf("reader after Rebuild saw %v, want %v", keys(hits), want)
	}
}

func TestPathWithSpecialCharacters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a?b%c d.sqlite")
	x := open(t, path)
	if err := x.Rebuild(ctx, fill(pics.Collection{Path: "c"}, day("c/d", capture("k", pics.Unrated)))); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not at the given path: %v", err)
	}
	hits, err := x.Captures(ctx, pics.Query{})
	if err != nil || len(hits) != 1 {
		t.Fatalf("Captures = %v, %v", keys(hits), err)
	}
}

func TestCaptureRoundTrip(t *testing.T) {
	ctx := context.Background()
	x := fresh(t)
	c := pics.Collection{Path: "c", Title: "Trip", Description: "Spring"}
	want := pics.Capture{
		Key: "DSC_0125-b",
		Files: []pics.File{
			{Name: "DSC_0125.JPG", Size: 1000, Digest: "aa", Exif: pics.Exif{Taken: taken, Make: "SONY", Model: "A7", Orientation: 6}},
			{Name: "DSC_0125.ARW", Size: 2000, Digest: "bb"},
		},
		Rating:  pics.Rating("2"),
		Tags:    []string{"zeta", "alpha"},
		Problem: "more than one RAW",
	}
	others := []pics.File{{Name: "notes.txt", Size: 3, Digest: "cc"}}
	d := pics.Day{Path: "c/d", Date: "2025-01-21", Title: "Walk", Problems: []string{"x"},
		Captures: []pics.Capture{want}, Others: others}
	if err := x.PutDay(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	hits, err := x.Captures(ctx, pics.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !reflect.DeepEqual(hits[0].Capture, want) {
		t.Errorf("Captures = %+v, want %+v", hits, want)
	}
	files, err := x.Exif(ctx, "c/d")
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := map[string]pics.File{"DSC_0125.JPG": want.Files[0], "DSC_0125.ARW": want.Files[1], "notes.txt": others[0]}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("Exif = %+v, want %+v", files, wantFiles)
	}
}

func TestUnratedIsNotZero(t *testing.T) {
	ctx := context.Background()
	x := fresh(t)
	c := pics.Collection{Path: "c"}
	d := day("c/d", capture("none", pics.Unrated), capture("zero", "0"), capture("one", "1"))
	if err := x.PutDay(ctx, c, d); err != nil {
		t.Fatal(err)
	}
	unrated, zero := pics.Unrated, pics.Rating("0")
	cases := []struct {
		name string
		q    pics.Query
		want []string
	}{
		{"any", pics.Query{}, []string{"c/d/none", "c/d/one", "c/d/zero"}},
		{"unrated", pics.Query{Rating: &unrated}, []string{"c/d/none"}},
		{"zero", pics.Query{Rating: &zero}, []string{"c/d/zero"}},
	}
	for _, tc := range cases {
		hits, err := x.Captures(ctx, tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(keys(hits), tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, keys(hits), tc.want)
		}
	}
	hits, _ := x.Captures(ctx, pics.Query{})
	if got := hits[0].Capture.Rating; got != pics.Unrated {
		t.Errorf("unrated read back as %q", got)
	}
	if got := hits[2].Capture.Rating; got != zero {
		t.Errorf("0 read back as %q", got)
	}
}

func TestPutDayRemovesGoneCaptures(t *testing.T) {
	ctx := context.Background()
	x := fresh(t)
	c := pics.Collection{Path: "c"}
	if err := x.PutDay(ctx, c, day("c/d", capture("a", pics.Unrated), capture("b", "1", "gone"))); err != nil {
		t.Fatal(err)
	}
	if err := x.PutDay(ctx, c, day("c/d", capture("a", pics.Unrated))); err != nil {
		t.Fatal(err)
	}
	hits, err := x.Captures(ctx, pics.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"c/d/a"}; !reflect.DeepEqual(keys(hits), want) {
		t.Errorf("Captures = %v, want %v", keys(hits), want)
	}
	tags, err := x.Tags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 0 {
		t.Errorf("Tags after PutDay = %v, want none", tags)
	}
	files, err := x.Exif(ctx, "c/d")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files["b.JPG"].Name != "" {
		t.Errorf("files after PutDay = %v, want only the two of a", files)
	}
}

func TestCapturesSortAndLimit(t *testing.T) {
	ctx := context.Background()
	x := fresh(t)
	c := pics.Collection{Path: "c"}
	if err := x.PutDay(ctx, c, day("c/b", capture("a", pics.Unrated))); err != nil {
		t.Fatal(err)
	}
	if err := x.PutDay(ctx, c, day("c/a", capture("z", pics.Unrated), capture("m", pics.Unrated))); err != nil {
		t.Fatal(err)
	}
	all := []string{"c/a/m", "c/a/z", "c/b/a"}
	for _, tc := range []struct {
		limit, offset int
		want          []string
	}{{0, 0, all}, {2, 0, all[:2]}, {1, 1, all[1:2]}} {
		hits, err := x.Captures(ctx, pics.Query{Limit: tc.limit, Offset: tc.offset})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(keys(hits), tc.want) {
			t.Errorf("Limit %d Offset %d: %v, want %v", tc.limit, tc.offset, keys(hits), tc.want)
		}
	}
}

func TestCollectionFilters(t *testing.T) {
	ctx := context.Background()
	x := fresh(t)
	kamp := pics.Collection{Path: "2026/kamp"}
	kampinos := pics.Collection{Path: "2026/kampinos"}
	if err := x.PutDay(ctx, kamp, day("2026/kamp/d1", capture("a", pics.Unrated, "forest"))); err != nil {
		t.Fatal(err)
	}
	if err := x.PutDay(ctx, kampinos, day("2026/kampinos/d1", capture("b", pics.Unrated))); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		q    pics.Query
		want []string
	}{
		{"any collection", pics.Query{}, []string{"2026/kamp/d1/a", "2026/kampinos/d1/b"}},
		{"exact collection", pics.Query{Collection: "2026/kamp"}, []string{"2026/kamp/d1/a"}},
		{"prefix is not a match", pics.Query{Collection: "2026/kam"}, nil},
		{"tag", pics.Query{Tag: "forest"}, []string{"2026/kamp/d1/a"}},
		{"tag absent", pics.Query{Tag: "sea"}, nil},
	}
	for _, tc := range cases {
		hits, err := x.Captures(ctx, tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(keys(hits), tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, keys(hits), tc.want)
		}
	}
	for _, tc := range []struct {
		collection string
		want       []string
	}{{"", []string{"2026/kamp/d1", "2026/kampinos/d1"}}, {"2026/kamp", []string{"2026/kamp/d1"}}, {"2026/kam", nil}} {
		days, err := x.Days(ctx, tc.collection)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range days {
			got = append(got, d.Path)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Days(%q) = %v, want %v", tc.collection, got, tc.want)
		}
	}
}

func TestCollectionsDaysAndTags(t *testing.T) {
	ctx := context.Background()
	x := open(t, filepath.Join(t.TempDir(), "x.sqlite"))
	c := pics.Collection{Path: "2025/a", Title: "A", Description: "Trip"}
	d1 := pics.Day{Path: "2025/a/d1", Date: "2025-01-02", Title: "One", Captures: []pics.Capture{
		capture("k1", pics.Unrated, "forest", "family"),
		capture("k2", "1", "forest"),
		capture("k3", "0"), // rated 0 is not unrated
	}, Others: []pics.File{{Name: "notes.txt"}}}
	// d2 has no captures: it must not count as unrated.
	d2 := pics.Day{Path: "2025/a/d2", Date: "2025-01-05", Title: "Two", Problems: []string{"bad"}}
	if err := x.Rebuild(ctx, fill(c, d1, d2)); err != nil {
		t.Fatal(err)
	}

	cols, err := x.Collections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantCols := []pics.CollectionInfo{{Collection: c, First: "2025-01-02", Last: "2025-01-05", Days: 2, Captures: 3, Unrated: 1}}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Errorf("Collections = %+v, want %+v", cols, wantCols)
	}

	days, err := x.Days(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	wantDays := []pics.DayInfo{
		{Path: "2025/a/d1", Date: "2025-01-02", Title: "One", Captures: 3, Unrated: 1, Others: 1},
		{Path: "2025/a/d2", Date: "2025-01-05", Title: "Two", Problems: []string{"bad"}},
	}
	if !reflect.DeepEqual(days, wantDays) {
		t.Errorf("Days = %+v, want %+v", days, wantDays)
	}

	tags, err := x.Tags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantTags := []pics.TagCount{{Tag: "family", Count: 1}, {Tag: "forest", Count: 2}}
	if !reflect.DeepEqual(tags, wantTags) {
		t.Errorf("Tags = %+v, want %+v", tags, wantTags)
	}
}
