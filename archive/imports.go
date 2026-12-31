package archive

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hubertat/pics"
	"github.com/pelletier/go-toml/v2"
)

// importsFile is .pics-imports.
type importsFile struct {
	Version int64         `toml:"version"`
	Import  []importEntry `toml:"import"`
}

type importEntry struct {
	Time   time.Time `toml:"time"`
	Source string    `toml:"source"`
	Device string    `toml:"device,omitempty"`
	Files  []string  `toml:"files"`
}

func parseImports(b []byte) (importsFile, error) {
	var f importsFile
	// Unknown fields would be lost when the file is written again.
	err := toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&f)
	if err == nil && f.Version != 1 {
		err = errors.New("version is not 1")
	}
	seen := map[string]bool{}
	for _, e := range f.Import {
		if err == nil && e.Time.IsZero() {
			err = errors.New("import without time")
		}
		if err == nil && (e.Source == "" || len(e.Files) == 0) {
			err = errors.New("import without source or files")
		}
		for _, name := range e.Files {
			if err == nil && (pics.CheckName(name) != nil || seen[name]) {
				err = fmt.Errorf("invalid or repeated file %q", name)
			}
			seen[name] = true
		}
	}
	if err != nil {
		return importsFile{}, fmt.Errorf("%w .pics-imports: %w", pics.ErrMalformed, err)
	}
	return f, nil
}

// addImport records name under the import o, taking it out of any other entry.
func addImport(b []byte, o pics.Origin, name string) ([]byte, error) {
	if err := pics.CheckName(name); err != nil {
		return nil, err
	}
	f := importsFile{Version: 1}
	if b != nil {
		var err error
		if f, err = parseImports(b); err != nil {
			return nil, err
		}
	}
	for i := range f.Import {
		f.Import[i].Files = slices.DeleteFunc(f.Import[i].Files, func(s string) bool { return s == name })
	}
	i := slices.IndexFunc(f.Import, func(e importEntry) bool { return e.Time.Equal(o.Import) && e.Source == o.Source })
	if i < 0 {
		i = len(f.Import)
		f.Import = append(f.Import, importEntry{Time: o.Import.UTC(), Source: o.Source, Device: o.Device})
	}
	f.Import[i].Files = append(f.Import[i].Files, name)
	f.Import = slices.DeleteFunc(f.Import, func(e importEntry) bool { return len(e.Files) == 0 })

	out, err := toml.Marshal(f)
	if err == nil {
		var got importsFile
		got, err = parseImports(out)
		// go-toml silently replaces bytes that are not UTF-8.
		if err == nil && !slices.EqualFunc(got.Import, f.Import, func(x, y importEntry) bool {
			return x.Time.Equal(y.Time) && x.Source == y.Source && x.Device == y.Device && slices.Equal(x.Files, y.Files)
		}) {
			err = errors.New("the result differs")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w import of %q: edit .pics-imports by hand: %v", pics.ErrInvalid, name, err)
	}
	return out, nil
}

func checkImports(b []byte) error {
	_, err := parseImports(b)
	return err
}
