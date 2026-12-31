// Package pics is the domain of the photo archive: names, captures, days and ratings.
package pics

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Every package wraps these; the HTTP layer maps them to status codes with errors.Is.
var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrMalformed = errors.New("malformed")
	ErrLocked    = errors.New("archive is locked")
	ErrMismatch  = errors.New("size or digest mismatch")
	ErrInvalid   = errors.New("invalid")
)

// Kind is what a file is, judged by its extension.
type Kind int

const (
	Other Kind = iota
	JPEG
	RAW
)

// KindOf returns the kind of a file name.
func KindOf(name string) Kind {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return JPEG
	case ".arw", ".cr2", ".cr3", ".dng", ".nef", ".nrw", ".orf", ".pef", ".raf", ".rw2", ".srw":
		return RAW
	}
	return Other
}

// Ignored reports whether name is a system file, skipped on the card and in the archive.
func Ignored(name string) bool {
	switch name {
	case ".DS_Store", ".Spotlight-V100", ".Trashes", ".fseventsd", ".TemporaryItems",
		"System Volume Information", "Thumbs.db", "desktop.ini", ".zfs", "lost+found":
		return true
	}
	return strings.HasPrefix(name, "._")
}

// CheckName reports whether name can be a file or directory in the archive.
func CheckName(name string) error {
	rule := ""
	switch r := []rune(name); {
	case name == "" || len(name) > 255:
		rule = "empty or too long"
	case !utf8.ValidString(name):
		rule = "not UTF-8"
	case strings.ContainsAny(name, `/\`) || strings.ContainsFunc(name, unicode.IsControl):
		rule = "slash, backslash or control character"
	case name == "." || name == "..":
		rule = `"." or ".."`
	case strings.EqualFold(name, "SHA256SUMS") || len(r) >= 5 && strings.EqualFold(string(r[:5]), ".pics"):
		rule = "reserved"
	case Ignored(name):
		rule = "system file"
	default:
		return nil
	}
	return fmt.Errorf("%w name %q: %s", ErrInvalid, name, rule)
}

// CheckPath reports whether p is a relative slash path of valid names.
func CheckPath(p string) error {
	if !fs.ValidPath(p) || p == "." {
		return fmt.Errorf("%w path %q", ErrInvalid, p)
	}
	for name := range strings.SplitSeq(p, "/") {
		if err := CheckName(name); err != nil {
			return err
		}
	}
	return nil
}

// CleanTag trims a tag and reports whether the result can be stored.
func CleanTag(s string) (string, error) {
	t := strings.TrimSpace(s)
	if t == "" || len(t) > 100 || !utf8.ValidString(t) || strings.ContainsRune(t, ',') || strings.ContainsFunc(t, unicode.IsControl) {
		return "", fmt.Errorf("%w tag %q", ErrInvalid, s)
	}
	return t, nil
}
