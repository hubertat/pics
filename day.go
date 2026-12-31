package pics

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// Meta is a decoded .pics; Date is "2025-01-21" or "".
type Meta struct {
	Role, Date, Title, Description string
	Ratings                        map[string]Rating
	Tags, Captures                 map[string][]string
}

// Day is a day directory. Captures are sorted by key; ReadOnly is set when metadata is malformed or unsupported.
type Day struct {
	Path        string    `json:"path"`
	Date        string    `json:"date"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Captures    []Capture `json:"captures"`
	Others      []File    `json:"others"`
	Problems    []string  `json:"problems"`
	ReadOnly    bool      `json:"read_only"`
}

// DayState is one managed day of the inventory, with its [captures].
type DayState struct {
	Path     string              `json:"path"`
	Captures map[string][]string `json:"captures,omitempty"`
}

// DaySpec describes a day to create.
type DaySpec struct {
	Collection      string `json:"collection"`
	CollectionTitle string `json:"collection_title"`
	Name            string `json:"name"`
	Date            string `json:"date"`
	Title           string `json:"title"`
	Description     string `json:"description"`
}

// Origin is the provenance of one file.
type Origin struct {
	Import         time.Time
	Source, Device string
}

// Problem is something wrong at a path of the archive or card.
type Problem struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// NewDay groups files into captures, applies m.Captures and attaches ratings and tags.
// Faulty overrides that leave no capture, and orphan ratings and tags, are listed in Problems.
func NewDay(dayPath string, m Meta, files []File) Day {
	d := Day{Path: dayPath, Date: m.Date, Title: m.Title, Description: m.Description}
	files = slices.SortedFunc(slices.Values(files), func(a, b File) int { return cmp.Compare(a.Name, b.Name) })
	present := map[string]bool{}
	for _, f := range files {
		present[f.Name] = true
	}

	faults := map[string][]string{}
	owner := map[string]string{} // filename to override key
	for _, key := range slices.Sorted(maps.Keys(m.Captures)) {
		if len(m.Captures[key]) == 0 {
			faults[key] = append(faults[key], "empty [captures] entry")
		}
		for _, name := range m.Captures[key] {
			first, twice := owner[name]
			switch {
			case !present[name]:
				faults[key] = append(faults[key], fmt.Sprintf("%q is missing", name))
			case KindOf(name) == Other:
				faults[key] = append(faults[key], fmt.Sprintf("%q is not JPEG or RAW", name))
			case twice:
				text := fmt.Sprintf("%q is listed twice", name)
				faults[key] = append(faults[key], text)
				if first != key {
					faults[first] = append(faults[first], text)
				}
			default:
				owner[name] = key
			}
		}
	}

	groups := map[string][]File{}
	for _, f := range files {
		if KindOf(f.Name) == Other {
			d.Others = append(d.Others, f)
			continue
		}
		key, listed := owner[f.Name]
		if !listed {
			key = strings.TrimSuffix(f.Name, path.Ext(f.Name))
			if _, ok := m.Captures[key]; ok {
				faults[key] = append(faults[key], fmt.Sprintf("%q has the key of a [captures] entry but is not in it", f.Name))
			}
		}
		groups[key] = append(groups[key], f)
	}

	for _, key := range slices.Sorted(maps.Keys(groups)) {
		c := Capture{Key: key, Files: groups[key], Rating: m.Ratings[key], Tags: m.Tags[key]}
		// Only JPEG and RAW are grouped, and the sort is stable: JPEG first, then by name.
		slices.SortStableFunc(c.Files, func(a, b File) int { return cmp.Compare(KindOf(a.Name), KindOf(b.Name)) })
		jpegs := 0
		for _, f := range c.Files {
			if KindOf(f.Name) == JPEG {
				jpegs++
			}
		}
		if jpegs > 1 {
			faults[key] = append(faults[key], "more than one JPEG")
		}
		if len(c.Files)-jpegs > 1 {
			faults[key] = append(faults[key], "more than one RAW")
		}
		if CheckName(key) != nil {
			faults[key] = append(faults[key], "the capture key is not a valid name")
		}
		c.Problem = strings.Join(faults[key], "; ")
		d.Captures = append(d.Captures, c)
	}

	for _, key := range slices.Sorted(maps.Keys(faults)) {
		if groups[key] == nil {
			d.Problems = append(d.Problems, fmt.Sprintf("capture %q: %s", key, strings.Join(faults[key], "; ")))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.Ratings)) {
		if groups[key] == nil {
			d.Problems = append(d.Problems, fmt.Sprintf("rating for %q: no such capture", key))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.Tags)) {
		if groups[key] == nil {
			d.Problems = append(d.Problems, fmt.Sprintf("tags for %q: no such capture", key))
		}
	}
	return d
}

// DayDate returns the most common date among the photos, the earlier one on a tie, or "" without EXIF.
func DayDate(files []File) string {
	count := map[string]int{}
	for _, f := range files {
		if KindOf(f.Name) != Other && !f.Exif.Taken.IsZero() {
			count[f.Exif.Taken.Format(time.DateOnly)]++
		}
	}
	best := ""
	for _, date := range slices.Sorted(maps.Keys(count)) {
		if count[date] > count[best] {
			best = date
		}
	}
	return best
}
