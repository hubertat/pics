package archive

import (
	"errors"
	"testing"
	"time"

	"github.com/hubertat/pics"
)

func TestAddImport(t *testing.T) {
	at := time.Date(2026, 10, 31, 18, 4, 5, 0, time.UTC)
	first := pics.Origin{Import: at, Source: "DCIM/14950121", Device: "SONY ILCE-7M4"}
	other := pics.Origin{Import: at, Source: "DCIM/15050122"}
	later := pics.Origin{Import: at.Add(time.Hour).In(time.FixedZone("CET", 3600)), Source: "DCIM/14950121"}

	const (
		head   = "version = 1\n\n[[import]]\ntime = 2026-10-31T18:04:05Z\nsource = 'DCIM/14950121'\ndevice = 'SONY ILCE-7M4'\n"
		second = "\n[[import]]\ntime = 2026-10-31T18:04:05Z\nsource = 'DCIM/15050122'\n"
		third  = "\n[[import]]\ntime = 2026-10-31T19:04:05Z\nsource = 'DCIM/14950121'\n"
	)
	var b []byte
	for _, step := range []struct {
		name string
		o    pics.Origin
		file string
		want string
	}{
		{"new file", first, "A.JPG", head + "files = ['A.JPG']\n"},
		{"same import", first, "A.NEF", head + "files = ['A.JPG', 'A.NEF']\n"},
		{"other source", other, "B.JPG", head + "files = ['A.JPG', 'A.NEF']\n" + second + "files = ['B.JPG']\n"},
		{"new time moves a name", later, "A.JPG",
			head + "files = ['A.NEF']\n" + second + "files = ['B.JPG']\n" + third + "files = ['A.JPG']\n"},
		{"emptied entry goes", later, "B.JPG", head + "files = ['A.NEF']\n" + third + "files = ['A.JPG', 'B.JPG']\n"},
	} {
		var err error
		if b, err = addImport(b, step.o, step.file); err != nil || string(b) != step.want {
			t.Fatalf("%s: got %q, %v\nwant %q", step.name, b, err, step.want)
		}
	}
}

func TestAddImportRefuses(t *testing.T) {
	o := pics.Origin{Import: time.Date(2026, 10, 31, 18, 4, 5, 0, time.UTC), Source: "DCIM"}
	for _, c := range []struct {
		name string
		b    []byte
		o    pics.Origin
		file string
		want error
	}{
		{"newer file", []byte("version = 2\n"), o, "A.JPG", pics.ErrMalformed},
		{"empty file", []byte{}, o, "A.JPG", pics.ErrMalformed},
		{"invalid name", nil, o, "a/b", pics.ErrInvalid},
		{"no time", nil, pics.Origin{Source: "DCIM"}, "A.JPG", pics.ErrInvalid},
		{"device not UTF-8", nil, pics.Origin{Import: o.Import, Source: "DCIM", Device: "x\xff"}, "A.JPG", pics.ErrInvalid},
	} {
		if out, err := addImport(c.b, c.o, c.file); out != nil || !errors.Is(err, c.want) {
			t.Errorf("%s: got %q, %v", c.name, out, err)
		}
	}
}

func TestCheckImports(t *testing.T) {
	const entry = "version = 1\n[[import]]\ntime = 2026-10-31T18:04:05Z\nsource = \"DCIM\"\n"
	if err := checkImports([]byte(entry + "files = [\"A.JPG\"]\n")); err != nil {
		t.Error(err)
	}
	for _, doc := range []string{
		"",
		"version = 2\n",
		"version = \"1\"\n",
		"version = 1\n[[import]]\nsource = \"DCIM\"\nfiles = [\"A.JPG\"]\n",
		"version = 1\n[[import]]\ntime = 2026-10-31T18:04:05Z\nfiles = [\"A.JPG\"]\n",
		entry,
		entry + "files = []\n",
		entry + "files = [\"A.JPG\"]\nnote = \"x\"\n",
		"note = \"x\"\n" + entry + "files = [\"A.JPG\"]\n",
		entry + "files = \"A.JPG\"\n",
		entry + "files = [\"../A.JPG\"]\n",
		entry + "files = [\"A.JPG\", \"A.JPG\"]\n",
		entry + "files = [\"A.JPG\"]\n[[import]]\ntime = 2026-11-01T00:00:00Z\nsource = \"DCIM\"\nfiles = [\"A.JPG\"]\n",
		entry + "files = [",
	} {
		if err := checkImports([]byte(doc)); !errors.Is(err, pics.ErrMalformed) {
			t.Errorf("%q: %v, want malformed", doc, err)
		}
	}
}
