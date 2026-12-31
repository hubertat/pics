package pics

import (
	"errors"
	"strings"
	"testing"
)

func TestParseDigest(t *testing.T) {
	want := Digest(strings.Repeat("0a", 32))
	for _, s := range []string{string(want), strings.ToUpper(string(want))} {
		if d, err := ParseDigest(s); err != nil || d != want {
			t.Errorf("ParseDigest(%q) = %q, %v", s, d, err)
		}
	}
	for _, s := range []string{"", "0a", strings.Repeat("0a", 33), strings.Repeat("0g", 32)} {
		if _, err := ParseDigest(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseDigest(%q): %v", s, err)
		}
	}
}
