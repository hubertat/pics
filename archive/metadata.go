package archive

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hubertat/pics"
	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

func decodeMeta(b []byte) (pics.Meta, error) {
	var doc map[string]any
	if err := toml.Unmarshal(b, &doc); err != nil {
		return pics.Meta{}, fmt.Errorf("%w .pics: %w", pics.ErrMalformed, err)
	}
	// A map, not a struct: go-toml matches struct fields without case and would hide the value types.
	if doc["version"] != int64(1) {
		return pics.Meta{}, badMeta("version is not 1")
	}
	var m pics.Meta
	for name, p := range map[string]*string{"role": &m.Role, "title": &m.Title, "description": &m.Description} {
		if v, ok := doc[name]; ok {
			if *p, ok = v.(string); !ok {
				return pics.Meta{}, badMeta(name + " is not a string")
			}
		}
	}
	if m.Role != "library" && m.Role != "collection" && m.Role != "day" {
		return pics.Meta{}, badMeta("role is not library, collection or day")
	}
	if v, ok := doc["date"]; ok {
		date, ok := v.(toml.LocalDate)
		if !ok {
			return pics.Meta{}, badMeta("date is not a local date")
		}
		m.Date = date.String()
	}

	var err error
	if m.Ratings, err = metaTable(doc, "ratings", func(v any) (pics.Rating, bool) {
		n, ok := v.(int64)
		return pics.Rating(strconv.FormatInt(n, 10)), ok && n >= 0 && n <= 2
	}); err != nil {
		return pics.Meta{}, err
	}
	if m.Tags, err = metaTable(doc, "tags", func(v any) ([]string, bool) {
		tags, ok := stringList(v)
		for _, t := range tags {
			clean, err := pics.CleanTag(t)
			ok = ok && err == nil && clean == t
		}
		return tags, ok
	}); err != nil {
		return pics.Meta{}, err
	}
	if m.Captures, err = metaTable(doc, "captures", stringList); err != nil {
		return pics.Meta{}, err
	}
	return m, nil
}

func badMeta(what string) error {
	return fmt.Errorf("%w .pics: %s", pics.ErrMalformed, what)
}

// metaTable converts each value of the optional table doc[name].
func metaTable[V any](doc map[string]any, name string, convert func(any) (V, bool)) (map[string]V, error) {
	v, present := doc[name]
	if !present {
		return nil, nil
	}
	t, ok := v.(map[string]any)
	if !ok {
		return nil, badMeta(name + " is not a table")
	}
	m := make(map[string]V, len(t))
	for key, v := range t {
		if m[key], ok = convert(v); !ok {
			return nil, badMeta(fmt.Sprintf("wrong value of %q in [%s]", key, name))
		}
	}
	return m, nil
}

func stringList(v any) ([]string, bool) {
	list, ok := v.([]any)
	s := make([]string, len(list))
	for i := range list {
		var isString bool
		s[i], isString = list[i].(string)
		ok = ok && isString
	}
	return s, ok
}

// encodeMeta writes a new file, which has no tables yet.
func encodeMeta(m pics.Meta) ([]byte, error) {
	s := "version = 1\nrole = " + quote(m.Role) + "\n"
	if m.Date != "" {
		s += "date = " + m.Date + "\n"
	}
	if m.Title != "" {
		s += "title = " + quote(m.Title) + "\n"
	}
	if m.Description != "" {
		s += "description = " + quote(m.Description) + "\n"
	}
	return checkedMeta([]byte(s), m)
}

func setRating(b []byte, key string, r pics.Rating) ([]byte, error) {
	if _, err := pics.ParseRating(string(r)); err != nil {
		return nil, err
	}
	m, err := decodeMeta(b)
	if err != nil {
		return nil, err
	}
	if m.Ratings[key] == r {
		return b, nil
	}
	if r == pics.Unrated {
		delete(m.Ratings, key)
	} else {
		if m.Ratings == nil {
			m.Ratings = map[string]pics.Rating{}
		}
		m.Ratings[key] = r
	}
	return checkedMeta(editEntry(b, "ratings", key, string(r)), m)
}

// setTags replaces the tags of key; no tags removes the key.
func setTags(b []byte, key string, tags []string) ([]byte, error) {
	quoted := make([]string, len(tags))
	for i, t := range tags {
		if clean, err := pics.CleanTag(t); err != nil || clean != t {
			return nil, fmt.Errorf("%w tag %q", pics.ErrInvalid, t)
		}
		quoted[i] = quote(t)
	}
	m, err := decodeMeta(b)
	if err != nil {
		return nil, err
	}
	if slices.Equal(m.Tags[key], tags) {
		return b, nil
	}
	value := ""
	if len(tags) == 0 {
		delete(m.Tags, key)
	} else {
		if m.Tags == nil {
			m.Tags = map[string][]string{}
		}
		m.Tags[key] = tags
		value = "[" + strings.Join(quoted, ", ") + "]"
	}
	return checkedMeta(editEntry(b, "tags", key, value), m)
}

// checkedMeta returns b only if it decodes to want.
func checkedMeta(b []byte, want pics.Meta) ([]byte, error) {
	got, err := decodeMeta(b)
	if err != nil || got.Role != want.Role || got.Date != want.Date || got.Title != want.Title ||
		got.Description != want.Description || !maps.Equal(got.Ratings, want.Ratings) ||
		!maps.EqualFunc(got.Tags, want.Tags, slices.Equal) || !maps.EqualFunc(got.Captures, want.Captures, slices.Equal) {
		return nil, fmt.Errorf("%w change: .pics cannot be changed automatically, edit the file by hand", pics.ErrInvalid)
	}
	return b, nil
}

// editEntry splices the TOML text value into table.key of a valid document; "" removes the entry.
// The result can be wrong for inline and dotted tables, so the caller must check it.
func editEntry(b []byte, table, key, value string) []byte {
	var p unstable.Parser
	p.Reset(b)
	var current []string // the table header in effect
	found := false
	var start, keyEnd, end int // the entry of table.key
	after := -1                // where a new entry of the table goes
	for p.NextExpression() {
		e := p.Expression()
		var names []string
		last := 0 // end of the last key token; table nodes have no range of their own
		for it := e.Key(); it.Next(); {
			names = append(names, string(it.Node().Data))
			last = int(it.Node().Raw.Offset + it.Node().Raw.Length)
		}
		if e.Kind != unstable.KeyValue {
			current = names
			if e.Kind == unstable.Table && slices.Equal(names, []string{table}) {
				after = lineEnd(b, last)
			}
			continue
		}
		valueEnd := int(e.Raw.Offset + e.Raw.Length)
		if slices.Equal(current, []string{table}) {
			after = lineEnd(b, valueEnd)
		}
		if slices.Equal(slices.Concat(current, names), []string{table, key}) {
			found, start, keyEnd, end = true, int(e.Raw.Offset), last, valueEnd
		}
	}

	nl := "\n"
	if bytes.Contains(b, []byte("\r\n")) {
		nl = "\r\n"
	}
	switch {
	case found && value != "":
		i := keyEnd + bytes.IndexByte(b[keyEnd:end], '=') + 1
		for b[i] == ' ' || b[i] == '\t' {
			i++
		}
		return slices.Concat(b[:i], []byte(value), b[end:])
	case found:
		if i := bytes.IndexByte(b[end:lineEnd(b, end)], '#'); i >= 0 {
			return slices.Concat(b[:start], b[end+i:])
		}
		return slices.Concat(b[:bytes.LastIndexByte(b[:start], '\n')+1], b[lineEnd(b, end):])
	case value == "":
		return b
	}
	name := key
	if !bareKey.MatchString(key) {
		name = quote(key)
	}
	text := name + " = " + value + nl
	if after < 0 {
		after = len(b)
		text = nl + "[" + table + "]" + nl + text
	}
	if !bytes.HasSuffix(b[:after], []byte("\n")) {
		text = nl + text
	}
	return slices.Concat(b[:after], []byte(text), b[after:])
}

// lineEnd returns the offset just past the line that contains offset i.
func lineEnd(b []byte, i int) int {
	if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(b)
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// quote returns s as a TOML basic string.
func quote(s string) string {
	var q strings.Builder
	q.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			q.WriteByte('\\')
			q.WriteRune(r)
		case r == '\n':
			q.WriteString(`\n`)
		case unicode.IsControl(r):
			fmt.Fprintf(&q, `\u%04X`, r)
		default:
			q.WriteRune(r)
		}
	}
	q.WriteByte('"')
	return q.String()
}
