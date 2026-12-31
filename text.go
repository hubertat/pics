package pics

import "fmt"

// Size writes n bytes in decimal units, as cards are sold: "850 B", "34.1 MB".
func Size(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n)/1000, 0
	for ; v >= 999.95 && i < 3; i++ { // 999.95 would round to 1000.0
		v /= 1000
	}
	return fmt.Sprintf("%.1f %cB", v, "kMGT"[i])
}

// Count writes n with its noun: "1 day", "2 days".
func Count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
