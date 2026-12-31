package archive

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hubertat/pics"
)

const dayDoc = `# Kampinos
version = 1
role = "day"   # the role
note = """
[ratings]
DSC_0123 = 0
"""

[ratings]
# first
DSC_0123 = 2 # best
  "a=b"  =  1

[tags]
DSC_0123 = ["forest"]

[other]
DSC_0123 = 9
`

func TestSetRating(t *testing.T) {
	const head = "version = 1\nrole = \"day\"\n"
	// change replaces old, which occurs once in dayDoc.
	change := func(old, new string) string { return strings.Replace(dayDoc, old, new, 1) }
	for _, c := range []struct {
		name, in, key string
		r             pics.Rating
		want          string
	}{
		{"change", dayDoc, "DSC_0123", "0", change("DSC_0123 = 2", "DSC_0123 = 0")},
		{"change quoted key with =", dayDoc, "a=b", "2", change("=  1", "=  2")},
		{"clear keeps the comment", dayDoc, "DSC_0123", pics.Unrated, change("DSC_0123 = 2 ", "")},
		{"clear removes the line", dayDoc, "a=b", pics.Unrated, change("  \"a=b\"  =  1\n", "")},
		{"append to the table", dayDoc, "DSC_0124", "0", change("=  1\n", "=  1\nDSC_0124 = 0\n")},
		{"key with a dot is quoted", dayDoc, "DSC.1", "1", change("=  1\n", "=  1\n\"DSC.1\" = 1\n")},
		{"same value", dayDoc, "DSC_0123", "2", dayDoc},
		{"clear an absent key", dayDoc, "DSC_0124", pics.Unrated, dayDoc},
		{"new table", head + "[tags]\nA = [\"x\"]\n", "A", "1", head + "[tags]\nA = [\"x\"]\n\n[ratings]\nA = 1\n"},
		{"new table, no final newline", head + "# end", "A", "1", head + "# end\n\n[ratings]\nA = 1\n"},
		{"empty table", head + "[ \"ratings\" ] # none\n\n[tags]\n", "A", "1", head + "[ \"ratings\" ] # none\nA = 1\n\n[tags]\n"},
		{"header at the end, no newline", head + "[ratings]", "A", "1", head + "[ratings]\nA = 1\n"},
		{"entry at the end, no newline", head + "[ratings]\nA = 1", "B", "2", head + "[ratings]\nA = 1\nB = 2\n"},
		{"clear at the end, no newline", head + "[ratings]\nA = 1", "A", pics.Unrated, head + "[ratings]\n"},
	} {
		for _, nl := range []string{"\n", "\r\n"} {
			in, want := strings.ReplaceAll(c.in, "\n", nl), strings.ReplaceAll(c.want, "\n", nl)
			b := []byte(in)
			before := slices.Clone(b)
			got, err := setRating(b, c.key, c.r)
			if err != nil || string(got) != want {
				t.Errorf("%s: got %q, %v\nwant %q", c.name, got, err, want)
			}
			if !slices.Equal(b, before) {
				t.Errorf("%s: input changed", c.name)
			}
		}
	}
}

func TestSetTags(t *testing.T) {
	const head = "version = 1\r\nrole = \"day\"\r\n[tags]\r\n"
	const long = head + "\"a=b\" = [ # why\r\n  \"x]\",\r\n  'y = z',\r\n] # after\r\nB = [\"b\"]\r\n"
	for _, c := range []struct {
		name, in, key string
		tags          []string
		want          string
	}{
		{"multiline array is one value", long, "a=b", []string{"x]", `q"\`},
			head + "\"a=b\" = [\"x]\", \"q\\\"\\\\\"] # after\r\nB = [\"b\"]\r\n"},
		{"last tag removes the key", long, "a=b", nil, head + "# after\r\nB = [\"b\"]\r\n"},
		{"header stays", head + "B = [\"b\"]\r\n", "B", nil, head},
		{"new key", long, "C.1", []string{"las", "ptaki"}, long + "\"C.1\" = [\"las\", \"ptaki\"]\r\n"},
		{"same tags", long, "B", []string{"b"}, long},
		{"nothing to remove", long, "C", nil, long},
	} {
		b := []byte(c.in)
		before := slices.Clone(b)
		got, err := setTags(b, c.key, c.tags)
		if !slices.Equal(b, before) {
			t.Errorf("%s: input changed", c.name)
		}
		if err != nil || string(got) != c.want {
			t.Errorf("%s: got %q, %v\nwant %q", c.name, got, err, c.want)
		}
	}
}

func TestInlineAndDottedTables(t *testing.T) {
	const head = "version = 1\nrole = \"day\"\n"
	const inline = head + "ratings = { A = 1 }\n"
	const dotted = head + "ratings.A = 1\n"
	for _, c := range []struct {
		name, in, key string
		r             pics.Rating
		want          string // "" means refused
	}{
		{"inline change", inline, "A", "2", ""},
		{"inline clear", inline, "A", pics.Unrated, ""},
		{"inline new key", inline, "B", "2", ""},
		{"dotted change", dotted, "A", "2", head + "ratings.A = 2\n"},
		{"dotted clear", dotted, "A", pics.Unrated, head},
		{"dotted new key", dotted, "B", "2", ""},
	} {
		got, err := setRating([]byte(c.in), c.key, c.r)
		if c.want == "" {
			if got != nil || !errors.Is(err, pics.ErrInvalid) || !strings.Contains(err.Error(), "by hand") {
				t.Errorf("%s: got %q, %v, want a refusal", c.name, got, err)
			}
		} else if err != nil || string(got) != c.want {
			t.Errorf("%s: got %q, %v, want %q", c.name, got, err, c.want)
		}
	}
}

func TestEditRefusesInput(t *testing.T) {
	doc := []byte("version = 1\nrole = \"day\"\n")
	if _, err := setRating(doc, "A", "3"); !errors.Is(err, pics.ErrInvalid) {
		t.Errorf("rating 3: %v", err)
	}
	for _, tag := range []string{"", " x", "a,b"} {
		if _, err := setTags(doc, "A", []string{tag}); !errors.Is(err, pics.ErrInvalid) {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
	newer := []byte("version = 2\nrole = \"day\"\n")
	if out, err := setRating(newer, "A", "1"); out != nil || !errors.Is(err, pics.ErrMalformed) {
		t.Errorf("version 2: %q, %v", out, err)
	}
	if out, err := setTags(newer, "A", []string{"x"}); out != nil || !errors.Is(err, pics.ErrMalformed) {
		t.Errorf("version 2: %q, %v", out, err)
	}
}

func TestDecodeMeta(t *testing.T) {
	const head = "version = 1\nrole = \"day\"\n"
	got, err := decodeMeta([]byte(head + "date = 2025-01-21\ntitle = \"T\"\ndescription = \"D\"\nextra = 1.5\n" +
		"[ratings]\nA = 0\n[tags]\nA = [\"x\", \"y\"]\n[captures]\n\"A-b\" = [\"A.DNG\"]\n"))
	want := pics.Meta{Role: "day", Date: "2025-01-21", Title: "T", Description: "D",
		Ratings: map[string]pics.Rating{"A": "0"}, Tags: map[string][]string{"A": {"x", "y"}},
		Captures: map[string][]string{"A-b": {"A.DNG"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}

	for _, doc := range []string{
		"role = \"day\"\n",
		"version = 2\nrole = \"day\"\n",
		"version = 1.0\nrole = \"day\"\n",
		"Version = 1\nrole = \"day\"\n",
		"version = 1\n",
		"version = 1\nrole = \"album\"\n",
		"\ufeff" + head,
		head + "title = 1\n",
		head + "date = \"2025-01-21\"\n",
		head + "date = 2025-01-21T10:00:00\n",
		head + "ratings = 1\n",
		head + "[ratings]\nA = 3\n",
		head + "[ratings]\nA = -1\n",
		head + "[ratings]\nA = true\n",
		head + "[ratings]\nA = 1.0\n",
		head + "[ratings]\nA = \"1\"\n",
		head + "[ratings]\nA = 1\nA = 1\n",
		head + "[tags]\nA = \"x\"\n",
		head + "[tags]\nA = [1]\n",
		head + "[tags]\nA = [\"a,b\"]\n",
		head + "[tags]\nA = [\" a\"]\n",
		head + "[captures]\nA = \"A.DNG\"\n",
	} {
		if _, err := decodeMeta([]byte(doc)); !errors.Is(err, pics.ErrMalformed) {
			t.Errorf("%q: %v, want malformed", doc, err)
		}
	}
}

func TestEncodeMeta(t *testing.T) {
	for _, c := range []struct {
		m    pics.Meta
		want string
	}{
		{pics.Meta{Role: "collection"}, "version = 1\nrole = \"collection\"\n"},
		{pics.Meta{Role: "day", Date: "2025-01-21", Title: `"Las" \ łąka`, Description: "a\nb\x7f"},
			"version = 1\nrole = \"day\"\ndate = 2025-01-21\ntitle = \"\\\"Las\\\" \\\\ łąka\"\ndescription = \"a\\nb\\u007F\"\n"},
	} {
		got, err := encodeMeta(c.m)
		if err != nil || string(got) != c.want {
			t.Errorf("got %q, %v, want %q", got, err, c.want)
		}
	}
	for _, date := range []string{"21.01.2025", "2025-01-21 # x", "2025-01-21\nx = 1"} {
		if out, err := encodeMeta(pics.Meta{Role: "day", Date: date}); out != nil || !errors.Is(err, pics.ErrInvalid) {
			t.Errorf("date %q: %q, %v", date, out, err)
		}
	}
}
