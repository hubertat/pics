// Package archive reads and writes a photo library on disk.
package archive

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hubertat/pics"
)

const (
	metaName    = ".pics"
	sumsName    = "SHA256SUMS"
	importsName = ".pics-imports"
	lockName    = ".pics-lock"
	indexPrefix = ".pics-index"
	tempPrefix  = ".pics-tmp-"

	notFollowed = "symlink or special file, not followed"
)

// Library is an open photo library.
type Library struct {
	root *os.Root
	// after is set by tests only: it sees each named step, and an error from it ends a
	// write there. At the crash points nothing is cleaned up, as after a crash.
	after func(step string) error
}

func (l *Library) step(name string) error {
	if l.after == nil {
		return nil
	}
	return l.after(name)
}

// Open opens the library at dir, whose .pics has role = "library". It creates nothing.
func Open(dir string) (*Library, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	l := &Library{root: root}
	_, m, err := l.readMeta(".")
	if err == nil && m.Role != "library" {
		err = fmt.Errorf(`%w: no .pics with role = "library"`, pics.ErrInvalid)
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("%s is not a library: %w\na new library needs a file %s with these two lines:\nversion = 1\nrole = \"library\"",
			dir, err, filepath.Join(dir, metaName))
	}
	return l, nil
}

// Close closes the library.
func (l *Library) Close() error { return l.root.Close() }

// CheckIndex refuses an index path inside the library whose name does not start with ".pics-index".
func (l *Library) CheckIndex(index string) error {
	library, err := l.root.Stat(".")
	if err != nil {
		return err
	}
	paths := []string{index}
	// SQLite follows a symlink, so its target has to pass too.
	if target, err := filepath.EvalSymlinks(index); err == nil {
		paths = append(paths, target)
	} else if info, err := os.Lstat(index); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w index %s: a symlink that leads nowhere", pics.ErrInvalid, index)
	}
	for _, p := range paths {
		dir, name := filepath.Split(p)
		if !filepath.IsAbs(dir) {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			// Not filepath.Join: it would remove ".." before the symlinks are resolved.
			dir = wd + string(filepath.Separator) + dir
		}
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			return err
		}
		// Parents are compared as files, so that another spelling of a name does not pass.
		for {
			info, err := os.Stat(dir)
			if err != nil {
				return err
			}
			if os.SameFile(info, library) {
				if !strings.HasPrefix(strings.ToLower(name), indexPrefix) {
					return fmt.Errorf("%w index %s: inside the library the name must start with %s", pics.ErrInvalid, index, indexPrefix)
				}
				break
			}
			if dir == filepath.Dir(dir) {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return nil
}

var lockTimeout = 5 * time.Second

// lock takes the writer lock of the library; closing the file releases it.
func (l *Library) lock(ctx context.Context) (*os.File, error) {
	if info, err := l.root.Lstat(lockName); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w %s: not a regular file", pics.ErrInvalid, lockName)
	}
	f, err := l.root.OpenFile(lockName, os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(lockTimeout); ; time.Sleep(50 * time.Millisecond) {
		if err = ctx.Err(); err != nil {
			break
		}
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
		if time.Now().After(deadline) {
			err = pics.ErrLocked
			break
		}
	}
	f.Close()
	return nil, err
}

// skipped reports whether name is a system file or one that pics writes.
func skipped(name string) bool {
	return pics.Ignored(name) || strings.EqualFold(name, sumsName) ||
		len(name) >= len(metaName) && strings.EqualFold(name[:len(metaName)], metaName)
}

// readDir lists a directory, sorted by name.
func readDir(root *os.Root, dir string) ([]fs.DirEntry, error) {
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

// readRegular reads a metadata file; it returns nil without an error when there is none.
func readRegular(root *os.Root, p string) ([]byte, error) {
	info, err := root.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errors.New(notFollowed)
	}
	return root.ReadFile(p)
}

// readMeta reads the .pics of dir; text is nil without an error when there is none.
// An error wraps ErrMalformed, also for a file that cannot be read.
func (l *Library) readMeta(dir string) (text []byte, m pics.Meta, err error) {
	text, err = readRegular(l.root, path.Join(dir, metaName))
	if err != nil {
		return nil, m, fmt.Errorf("%w .pics: %w", pics.ErrMalformed, err)
	}
	if text != nil {
		m, err = decodeMeta(text)
	}
	return text, m, err
}

// lstat finds p by its exact names and refuses a symlink at any component.
// A name that differs from an existing one only in case or Unicode form is a conflict.
func (l *Library) lstat(p string) (fs.FileInfo, error) {
	if err := pics.CheckPath(p); err != nil {
		return nil, err
	}
	dir := "."
	var info fs.FileInfo
	for name := range strings.SplitSeq(p, "/") {
		if info != nil && !info.IsDir() {
			return nil, fmt.Errorf("%w: %q", pics.ErrNotFound, p)
		}
		f, err := l.root.Open(dir)
		if err != nil {
			return nil, err
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return nil, err
		}
		dir = path.Join(dir, name)
		info, err = l.root.Lstat(dir)
		// err == nil without an exact entry: the file system takes two spellings as one.
		if !slices.Contains(names, name) && (err == nil || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })) {
			return nil, fmt.Errorf("%w: %q differs from an existing name only in case or Unicode form", pics.ErrConflict, dir)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("%w: %q", pics.ErrNotFound, dir)
		case err != nil:
			return nil, err
		case info.Mode()&fs.ModeSymlink != 0:
			return nil, fmt.Errorf("%w path %q: symlink", pics.ErrInvalid, dir)
		}
	}
	return info, nil
}

// lstatEach is lstat without the directory listings, for reads of many files: it takes
// every spelling of a name that the file system takes.
func (l *Library) lstatEach(p string) (fs.FileInfo, error) {
	if err := pics.CheckPath(p); err != nil {
		return nil, err
	}
	dir := "."
	var info fs.FileInfo
	for name := range strings.SplitSeq(p, "/") {
		dir = path.Join(dir, name)
		var err error
		info, err = l.root.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			return nil, fmt.Errorf("%w: %q", pics.ErrNotFound, dir)
		case err != nil:
			return nil, err
		case info.Mode()&fs.ModeSymlink != 0:
			return nil, fmt.Errorf("%w path %q: symlink", pics.ErrInvalid, dir)
		}
	}
	return info, nil
}

// Walk calls day for every day directory of a collection. The problems it returns are
// those outside day directories; Day reports the ones inside.
func (l *Library) Walk(ctx context.Context, day func(c pics.Collection, path string) error) ([]pics.Problem, error) {
	var problems []pics.Problem
	report := func(p, text string) { problems = append(problems, pics.Problem{Path: p, Text: text}) }
	var walk func(dir string, c *pics.Collection) error
	walk = func(dir string, c *pics.Collection) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := readDir(l.root, dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name, p := e.Name(), path.Join(dir, e.Name())
			if skipped(name) || e.Type().IsRegular() {
				continue
			}
			if !e.IsDir() {
				report(p, notFollowed)
				continue
			}
			if err := pics.CheckName(name); err != nil {
				report(p, err.Error())
				continue
			}
			text, m, err := l.readMeta(p)
			if err == nil && text == nil { // organizational
				if err := walk(p, c); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				// A malformed .pics does not say what the directory is.
				if _, sumsErr := l.root.Lstat(path.Join(p, sumsName)); c != nil || sumsErr == nil {
					m.Role = "day"
				} else {
					m.Role = "collection"
					report(path.Join(p, metaName), err.Error())
				}
			}
			switch m.Role {
			case "day":
				if c == nil {
					report(p, "day outside a collection, not listed")
				} else if err := day(*c, p); err != nil {
					return err
				}
			case "collection":
				if c != nil {
					report(p, "collection inside a collection")
				}
				if err := walk(p, &pics.Collection{Path: p, Title: m.Title, Description: m.Description}); err != nil {
					return err
				}
			default:
				report(p, "library inside the library, not listed")
			}
		}
		return nil
	}
	err := walk(".", nil)
	return problems, err
}

// Collection reads the collection at p.
func (l *Library) Collection(p string) (pics.Collection, error) {
	c := pics.Collection{Path: p}
	info, err := l.lstat(p)
	if err != nil {
		return c, err
	}
	notCollection := fmt.Errorf("%w: no collection at %q", pics.ErrNotFound, p)
	if !info.IsDir() {
		return c, notCollection
	}
	_, m, err := l.readMeta(p)
	if err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	if m.Role != "collection" {
		return c, notCollection
	}
	c.Title, c.Description = m.Title, m.Description
	return c, nil
}

// dayDir is what is read from one day directory.
type dayDir struct {
	path    string
	meta    pics.Meta
	text    []byte // .pics
	sums    map[string]pics.Digest
	imports []byte         // .pics-imports, nil when there is none
	files   []pics.File    // with their recorded digests
	bad     []pics.Problem // malformed or unreadable metadata: the day is read-only
	odd     []pics.Problem // entries that are not taken as files
}

func (d *dayDir) writable() error {
	if len(d.bad) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s: %s", pics.ErrMalformed, d.bad[0].Path, d.bad[0].Text)
}

func (l *Library) readDay(day string) (*dayDir, error) {
	info, err := l.lstat(day)
	if err != nil {
		return nil, err
	}
	notDay := fmt.Errorf("%w: no day at %q", pics.ErrNotFound, day)
	if !info.IsDir() {
		return nil, notDay
	}
	d := &dayDir{path: day, sums: map[string]pics.Digest{}}
	bad := func(name string, err error) {
		d.bad = append(d.bad, pics.Problem{Path: path.Join(day, name), Text: err.Error()})
	}

	// Metadata is read before the listing: a file published meanwhile is then
	// unrecorded, not a record without its file.
	text, m, err := l.readMeta(day)
	if err == nil && text == nil {
		return nil, notDay
	}
	switch {
	case err != nil:
		bad(metaName, err)
	case m.Role != "day":
		return nil, notDay
	default:
		d.meta, d.text = m, text
	}
	b, err := readRegular(l.root, path.Join(day, sumsName))
	if err == nil && b != nil {
		var sums map[string]pics.Digest
		if sums, err = parseSums(b); err == nil {
			d.sums = sums
		}
	}
	if err != nil {
		bad(sumsName, err)
	}
	d.imports, err = readRegular(l.root, path.Join(day, importsName))
	if err == nil && d.imports != nil {
		err = checkImports(d.imports)
	}
	if err != nil {
		bad(importsName, err)
	}

	// Opened once: a path from the root is resolved anew for every file.
	sub, err := l.root.OpenRoot(day)
	if err != nil {
		return nil, err
	}
	defer sub.Close()
	entries, err := readDir(sub, ".")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name, p := e.Name(), path.Join(day, e.Name())
		if skipped(name) || e.IsDir() {
			continue
		}
		if !e.Type().IsRegular() {
			d.odd = append(d.odd, pics.Problem{Path: p, Text: notFollowed})
			continue
		}
		if err := pics.CheckName(name); err != nil {
			d.odd = append(d.odd, pics.Problem{Path: p, Text: err.Error()})
			continue
		}
		info, err := sub.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		d.files = append(d.files, pics.File{Name: name, Size: info.Size(), Digest: d.sums[name]})
	}
	return d, nil
}

// Day reads the day at p, without EXIF. Malformed metadata gives a read-only day, not an error.
func (l *Library) Day(p string) (pics.Day, error) {
	d, err := l.readDay(p)
	if err != nil {
		return pics.Day{}, err
	}
	day := pics.NewDay(p, d.meta, d.files)
	var problems []string
	for _, x := range slices.Concat(d.bad, d.odd) {
		problems = append(problems, path.Base(x.Path)+": "+x.Text)
	}
	day.Problems = append(problems, day.Problems...)
	day.ReadOnly = len(d.bad) > 0
	return day, nil
}

// Inventory lists the files and days of the library, also files that are recorded but missing.
func (l *Library) Inventory(ctx context.Context) ([]pics.Entry, []pics.DayState, []pics.Problem, error) {
	var files []pics.Entry
	var days []pics.DayState
	var inDays []pics.Problem
	problems, err := l.Walk(ctx, func(_ pics.Collection, p string) error {
		d, err := l.readDay(p)
		if err != nil {
			return err
		}
		days = append(days, pics.DayState{Path: p, Captures: d.meta.Captures})
		for _, f := range d.files {
			files = append(files, pics.Entry{Path: path.Join(p, f.Name), Size: f.Size, Digest: f.Digest})
			delete(d.sums, f.Name)
		}
		for _, name := range slices.Sorted(maps.Keys(d.sums)) {
			files = append(files, pics.Entry{Path: path.Join(p, name), Digest: d.sums[name], Missing: true})
		}
		inDays = slices.Concat(inDays, d.bad, d.odd)
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return files, days, append(problems, inDays...), nil
}

// dayFile finds the regular file p of a day directory, looking it up with lstat.
func (l *Library) dayFile(p string, lstat func(string) (fs.FileInfo, error)) (fs.FileInfo, error) {
	info, err := lstat(p)
	if err != nil {
		return nil, err
	}
	notFile := fmt.Errorf("%w: no archived file %q", pics.ErrNotFound, p)
	// A malformed .pics still belongs to a day, whose files stay readable.
	_, m, err := l.readMeta(path.Dir(p))
	if !info.Mode().IsRegular() || err == nil && m.Role != "day" {
		return nil, notFile
	}
	return info, nil
}

// OpenFile opens an archived file for reading.
func (l *Library) OpenFile(p string) (*os.File, error) {
	if _, err := l.dayFile(p, l.lstatEach); err != nil {
		return nil, err
	}
	return l.root.Open(p)
}
