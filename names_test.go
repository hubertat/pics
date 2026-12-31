package pics

import (
	"errors"
	"strings"
	"testing"
)

func TestKindOf(t *testing.T) {
	for want, exts := range map[Kind]string{
		JPEG:  "jpg jpeg JPG",
		RAW:   "arw cr2 cr3 dng nef nrw orf pef raf rw2 srw ARW",
		Other: "xmp mp4",
	} {
		for _, ext := range strings.Fields(exts) {
			if got := KindOf("a.b." + ext); got != want {
				t.Errorf("KindOf(.%s) = %d, want %d", ext, got, want)
			}
		}
	}
	if KindOf("jpg") != Other {
		t.Error("a name without an extension is not Other")
	}
}

func TestIgnored(t *testing.T) {
	for _, name := range []string{
		".DS_Store", "._DSC_1.JPG", ".Spotlight-V100", ".Trashes", ".fseventsd", ".TemporaryItems",
		"System Volume Information", "Thumbs.db", "desktop.ini", ".zfs", "lost+found",
	} {
		if !Ignored(name) {
			t.Errorf("%q is not ignored", name)
		}
	}
	for _, name := range []string{".ds_store", "DSC_1.JPG", ".hidden"} {
		if Ignored(name) {
			t.Errorf("%q is ignored", name)
		}
	}
}

func TestCheckPath(t *testing.T) {
	for _, p := range []string{"a", "2026/kampinos/DSC 1 ó?%.JPG", ".jpg", strings.Repeat("a", 255)} {
		if err := CheckPath(p); err != nil {
			t.Errorf("CheckPath(%q): %v", p, err)
		}
	}
	for _, p := range []string{
		"", ".", "..", "../x", "a/../b", "/a", "a/", "a//b", ".PICS", "d/.pics-tmp-x", ".picſ-tmp-x", "sha256sums",
		"a\nb", "a\x7fb", `a\b`, "\xff", "d/.DS_Store", strings.Repeat("a", 256),
	} {
		if err := CheckPath(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("CheckPath(%q) = %v, want ErrInvalid", p, err)
		}
	}
	if err := CheckName("a/b"); !errors.Is(err, ErrInvalid) {
		t.Errorf("CheckName with a slash = %v", err)
	}
}

func TestCleanTag(t *testing.T) {
	for in, want := range map[string]string{
		" Las ": "Las", "two words": "two words", strings.Repeat("a", 100): strings.Repeat("a", 100),
		"": "", "  ": "", "a,b": "", "a\tb": "", strings.Repeat("a", 101): "",
	} {
		got, err := CleanTag(in)
		if got != want || (want == "") != errors.Is(err, ErrInvalid) {
			t.Errorf("CleanTag(%q) = %q, %v", in, got, err)
		}
	}
}
