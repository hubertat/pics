package pics

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Digest is a SHA-256 as 64 lowercase hex characters, or "" when not recorded.
type Digest string

// ParseDigest accepts 64 hex characters in either case; "" is an error.
func ParseDigest(s string) (Digest, error) {
	if b, err := hex.DecodeString(s); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("%w digest %q", ErrInvalid, s)
	}
	return Digest(strings.ToLower(s)), nil
}

// Entry is one file of the inventory.
type Entry struct {
	Path    string `json:"path"`
	Size    int64  `json:"size,omitempty"`
	Digest  Digest `json:"sha256,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// Check is one result of verification.
type Check struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
}
