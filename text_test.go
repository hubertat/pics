package pics

import "testing"

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 34_120_000: "34.1 MB",
		999_949: "999.9 kB", 999_950: "1.0 MB", 7_900_000_000: "7.9 GB", 5_000_000_000_000_000: "5000.0 TB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestCount(t *testing.T) {
	for n, want := range map[int]string{0: "0 days", 1: "1 day", 2: "2 days"} {
		if got := Count(n, "day"); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}
