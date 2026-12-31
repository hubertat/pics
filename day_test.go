package pics

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNewDayCaptures(t *testing.T) {
	type over = map[string][]string
	tests := []struct {
		name     string
		files    string
		captures over
		want     string // key:files, "!" marks a problem
		others   string
		problems int
	}{
		{name: "pair, JPEG first", files: "a.ARW a.JPG", want: "a:a.JPG,a.ARW"},
		{name: "XMP and MP4 do not join", files: "a.JPG a.NEF a.xmp a.MP4", want: "a:a.JPG,a.NEF", others: "a.MP4 a.xmp"},
		{name: "keys are exact and sorted", files: "b.JPG a.JPG A.ARW", want: "A:A.ARW a:a.JPG b:b.JPG"},
		{name: "two RAWs", files: "a.ARW a.DNG a.JPG", want: "a!:a.JPG,a.ARW,a.DNG"},
		{name: "two JPEGs", files: "a.JPG a.jpeg", want: "a!:a.JPG,a.jpeg"},
		{name: "empty key", files: ".jpg", want: "!:.jpg"},
		{name: "reserved key", files: "SHA256SUMS.jpg", want: "SHA256SUMS!:SHA256SUMS.jpg"},
		{
			name: "override resolves two RAWs", files: "a.ARW a.DNG a.JPG",
			captures: over{"a-b": {"a.DNG"}}, want: "a:a.JPG,a.ARW a-b:a.DNG",
		},
		{name: "override joins two stems", files: "x.JPG y.ARW", captures: over{"z": {"y.ARW", "x.JPG"}}, want: "z:x.JPG,y.ARW"},
		{name: "override with two RAWs", files: "a.ARW b.DNG", captures: over{"c": {"a.ARW", "b.DNG"}}, want: "c!:a.ARW,b.DNG"},
		{name: "listed file missing", files: "a.ARW", captures: over{"c": {"a.ARW", "no.JPG"}}, want: "c!:a.ARW"},
		{name: "listed file is other", files: "a.ARW a.xmp", captures: over{"c": {"a.ARW", "a.xmp"}}, want: "c!:a.ARW", others: "a.xmp"},
		{name: "listed twice in one entry", files: "a.ARW", captures: over{"c": {"a.ARW", "a.ARW"}}, want: "c!:a.ARW"},
		{name: "listed in two entries", files: "a.ARW b.JPG", captures: over{"c": {"a.ARW"}, "d": {"b.JPG", "a.ARW"}}, want: "c!:a.ARW d!:b.JPG"},
		{name: "key of a group with files left", files: "a.ARW a.JPG", captures: over{"a": {"a.ARW"}}, want: "a!:a.JPG,a.ARW"},
		{name: "key of a group that is emptied", files: "a.ARW a.JPG", captures: over{"a": {"a.ARW", "a.JPG"}}, want: "a:a.JPG,a.ARW"},
		{name: "entry without any file", captures: over{"c": {"no.JPG"}, "d": {}}, problems: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var files []File
			for _, n := range strings.Fields(tt.files) {
				files = append(files, File{Name: n})
			}
			d := NewDay("c/d", Meta{Captures: tt.captures}, files)
			var got, others []string
			for _, c := range d.Captures {
				key := c.Key
				if c.Problem != "" {
					key += "!"
				}
				var names []string
				for _, f := range c.Files {
					names = append(names, f.Name)
				}
				got = append(got, key+":"+strings.Join(names, ","))
			}
			for _, f := range d.Others {
				others = append(others, f.Name)
			}
			if s := strings.Join(got, " "); s != tt.want {
				t.Errorf("captures = %q, want %q", s, tt.want)
			}
			if s := strings.Join(others, " "); s != tt.others {
				t.Errorf("others = %q, want %q", s, tt.others)
			}
			if len(d.Problems) != tt.problems {
				t.Errorf("problems = %q, want %d", d.Problems, tt.problems)
			}
		})
	}
}

func TestNewDayMetadata(t *testing.T) {
	m := Meta{
		Date: "2025-01-21", Title: "T", Description: "D",
		Ratings: map[string]Rating{"a": "0", "gone": "2"},
		Tags:    map[string][]string{"a": {"forest"}, "lost": {"x"}},
	}
	got := NewDay("c/d", m, []File{{Name: "b.JPG"}, {Name: "a.JPG", Size: 7}})
	want := Day{
		Path: "c/d", Date: "2025-01-21", Title: "T", Description: "D",
		Captures: []Capture{
			{Key: "a", Files: []File{{Name: "a.JPG", Size: 7}}, Rating: "0", Tags: []string{"forest"}},
			{Key: "b", Files: []File{{Name: "b.JPG"}}},
		},
		Problems: []string{`rating for "gone": no such capture`, `tags for "lost": no such capture`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestNewDayProblemKeepsMetadata(t *testing.T) {
	m := Meta{Ratings: map[string]Rating{"a": "0"}, Tags: map[string][]string{"a": {"forest"}}}
	d := NewDay("c/d", m, []File{{Name: "a.ARW"}, {Name: "a.DNG"}})
	if c := d.Captures[0]; c.Problem == "" || c.Rating != "0" || !slices.Equal(c.Tags, []string{"forest"}) {
		t.Errorf("got %+v", c)
	}
}

func TestDayDate(t *testing.T) {
	photo := func(name string, day int) File {
		return File{Name: name, Exif: Exif{Taken: time.Date(2025, 1, day, 23, 59, 0, 0, time.UTC)}}
	}
	none := File{Name: "n.JPG"}
	tests := []struct {
		name  string
		files []File
		want  string
	}{
		{"most common", []File{photo("a.JPG", 20), photo("b.JPG", 21), photo("c.ARW", 21)}, "2025-01-21"},
		{"tie takes the earlier", []File{photo("a.JPG", 22), photo("b.JPG", 21)}, "2025-01-21"},
		{"files without EXIF are ignored", []File{none, none, photo("a.JPG", 21)}, "2025-01-21"},
		{"only photos count", []File{photo("a.MP4", 20), photo("b.MP4", 20), photo("a.JPG", 21)}, "2025-01-21"},
		{"no EXIF", []File{none}, ""},
	}
	for _, tt := range tests {
		if got := DayDate(tt.files); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
