package pics

import (
	"errors"
	"testing"
)

func TestRating(t *testing.T) {
	var zero Rating
	if zero != Unrated || zero == "0" {
		t.Errorf("zero Rating = %q", zero)
	}
	for _, s := range []string{"", "0", "1", "2"} {
		if r, err := ParseRating(s); err != nil || r != Rating(s) {
			t.Errorf("ParseRating(%q) = %q, %v", s, r, err)
		}
	}
	for _, s := range []string{"3", "-1", "01", " 1"} {
		if _, err := ParseRating(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseRating(%q): %v", s, err)
		}
	}
}
