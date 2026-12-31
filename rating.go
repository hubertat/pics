package pics

import "fmt"

// Rating is "", "0", "1" or "2"; the zero value means unrated.
type Rating string

// Unrated is the absence of a rating, which differs from "0".
const Unrated Rating = ""

// ParseRating accepts "0", "1", "2" and "" for unrated.
func ParseRating(s string) (Rating, error) {
	switch s {
	case "", "0", "1", "2":
		return Rating(s), nil
	}
	return Unrated, fmt.Errorf("%w rating %q", ErrInvalid, s)
}
