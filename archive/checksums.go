package archive

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hubertat/pics"
)

// parseSums reads SHA256SUMS into digests by filename.
func parseSums(b []byte) (map[string]pics.Digest, error) {
	m := map[string]pics.Digest{}
	n := 0
	for line := range strings.Lines(string(b)) {
		n++
		hexDigest, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		digest, err := pics.ParseDigest(hexDigest)
		// rest starts with the second space, or with the "*" of binary mode.
		if err != nil || len(rest) == 0 || (rest[0] != ' ' && rest[0] != '*') ||
			pics.CheckName(rest[1:]) != nil || m[rest[1:]] != "" {
			return nil, fmt.Errorf("line %d: %w", n, pics.ErrMalformed)
		}
		m[rest[1:]] = digest
	}
	return m, nil
}

func formatSums(m map[string]pics.Digest) []byte {
	var b bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "%s  %s\n", m[name], name)
	}
	return b.Bytes()
}
