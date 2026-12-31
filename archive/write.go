package archive

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hubertat/pics"
)

// Tx changes metadata while the writer lock is held.
type Tx struct{ l *Library }

// Update holds the writer lock while fn runs.
func (l *Library) Update(ctx context.Context, fn func(*Tx) error) error {
	f, err := l.lock(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn(&Tx{l})
}

// EnsureDay creates the day, its collection and parents as far as they are missing, and
// removes stale temporary files. Existing metadata is not changed.
func (tx *Tx) EnsureDay(d pics.DaySpec) (created bool, err error) {
	l := tx.l
	if err := pics.CheckPath(d.Collection); err != nil {
		return false, err
	}
	if err := pics.CheckName(d.Name); err != nil {
		return false, err
	}
	if _, err := time.Parse(time.DateOnly, d.Date); d.Date != "" && err != nil {
		return false, fmt.Errorf("%w date %q", pics.ErrInvalid, d.Date)
	}
	collection, err := encodeMeta(pics.Meta{Role: "collection", Title: d.CollectionTitle})
	if err != nil {
		return false, err
	}
	day, err := encodeMeta(pics.Meta{Role: "day", Date: d.Date, Title: d.Title, Description: d.Description})
	if err != nil {
		return false, err
	}

	names := strings.Split(d.Collection+"/"+d.Name, "/")
	dir := "."
	for i, name := range names {
		parent := dir
		dir = path.Join(parent, name)
		info, err := l.lstat(dir)
		switch {
		case errors.Is(err, pics.ErrNotFound):
			if err := l.root.Mkdir(dir, 0o755); errors.Is(err, fs.ErrExist) {
				return false, fmt.Errorf("%w: %q exists", pics.ErrConflict, dir)
			} else if err != nil {
				return false, err
			}
			if err := l.step("mkdir " + dir); err != nil {
				return false, err
			}
		case err != nil:
			return false, err
		case !info.IsDir():
			return false, fmt.Errorf("%w: %q is not a directory", pics.ErrConflict, dir)
		}
		// Also for a directory that was there: an interrupted run may not have synced it.
		if err := l.sync(parent); err != nil {
			return false, err
		}

		role, text := "", []byte(nil) // above the collection
		switch len(names) - i {
		case 1:
			role, text = "day", day
		case 2:
			role, text = "collection", collection
		}
		if role != "" {
			if err := l.cleanup(dir); err != nil {
				return false, err
			}
		}
		old, m, err := l.readMeta(dir)
		if err != nil {
			return false, fmt.Errorf("%s: %w", dir, err)
		}
		if old != nil {
			if m.Role != role {
				return false, fmt.Errorf("%w: %q has role %q", pics.ErrConflict, dir, m.Role)
			}
			continue
		}
		if role == "" {
			continue
		}
		entries, err := readDir(l.root, dir)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return !pics.Ignored(e.Name()) }) {
			return false, fmt.Errorf("%w: %q has no .pics and is not empty", pics.ErrConflict, dir)
		}
		if err := l.replace(dir, metaName, text); err != nil {
			return false, err
		}
		created = role == "day"
	}
	if err := l.sync(dir); err != nil {
		return false, err
	}
	return created, nil
}

// editable reads a day for a change to the capture key.
func (tx *Tx) editable(day, key string) (*dayDir, error) {
	d, err := tx.l.readDay(day)
	if err != nil {
		return nil, err
	}
	if err := d.writable(); err != nil {
		return nil, err
	}
	captures := pics.NewDay(day, d.meta, d.files).Captures
	i := slices.IndexFunc(captures, func(c pics.Capture) bool { return c.Key == key })
	if i < 0 {
		return nil, fmt.Errorf("%w: no capture %q in %q", pics.ErrNotFound, key, day)
	}
	if problem := captures[i].Problem; problem != "" {
		return nil, fmt.Errorf("%w: capture %q: %s", pics.ErrConflict, key, problem)
	}
	return d, nil
}

// save writes a changed .pics. Without a change it still syncs the day: an earlier
// call may have renamed the file into place and then failed to make that durable.
func (tx *Tx) save(day string, old, changed []byte) error {
	if bytes.Equal(old, changed) {
		return tx.l.sync(day)
	}
	return tx.l.replace(day, metaName, changed)
}

// SetRating sets or, with Unrated, clears the rating of a capture.
func (tx *Tx) SetRating(day, key string, r pics.Rating) error {
	d, err := tx.editable(day, key)
	if err != nil {
		return err
	}
	b, err := setRating(d.text, key, r)
	if err != nil {
		return err
	}
	return tx.save(day, d.text, b)
}

// EditTags adds and removes tags of a capture.
func (tx *Tx) EditTags(day, key string, add, remove []string) error {
	d, err := tx.editable(day, key)
	if err != nil {
		return err
	}
	tags := slices.Clone(d.meta.Tags[key])
	for _, s := range add {
		tag, err := pics.CleanTag(s)
		if err != nil {
			return err
		}
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	for _, s := range remove {
		tag, err := pics.CleanTag(s)
		if err != nil {
			return err
		}
		tags = slices.DeleteFunc(tags, func(t string) bool { return t == tag })
	}
	b, err := setTags(d.text, key, tags)
	if err != nil {
		return err
	}
	return tx.save(day, d.text, b)
}

// Temp is a received and verified file that is not yet in the archive.
type Temp struct {
	l               *Library
	day, name, path string
	digest          pics.Digest
	f               *os.File // holds the flock; nil once the temporary name is given up
}

func (t *Temp) close() error {
	f := t.f
	t.f = nil
	return f.Close()
}

// Discard removes the temporary file. It does nothing after Commit.
func (t *Temp) Discard() error {
	if t.f == nil {
		return nil
	}
	// Removed before the lock on it is given up.
	err := t.l.root.Remove(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return errors.Join(err, t.close())
}

// create makes and locks the temporary file. The caller holds the writer lock, so that
// cleanup never finds the file unlocked.
func (t *Temp) create() error {
	t.path = path.Join(t.day, tempPrefix+rand.Text())
	f, err := t.l.root.OpenFile(t.path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	t.f = f
	if err := t.l.step("create temp"); err != nil {
		t.close()
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Discard()
		return err
	}
	return nil
}

// reread hashes the temporary file again, through a new open.
func (t *Temp) reread(ctx context.Context) error {
	digest, err := hashFile(ctx, t.l.root, t.path)
	if err == nil && digest != t.digest {
		err = fmt.Errorf("%w: %s was written differently", pics.ErrMismatch, t.name)
	}
	return err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// copyHash copies r to w and returns the number of bytes and their digest.
func copyHash(w io.Writer, r io.Reader) (int64, pics.Digest, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), r)
	return n, pics.Digest(hex.EncodeToString(h.Sum(nil))), err
}

func splitFile(p string, want pics.Digest) (day, name string, digest pics.Digest, err error) {
	if err := pics.CheckPath(p); err != nil {
		return "", "", "", err
	}
	digest, err = pics.ParseDigest(string(want))
	return path.Dir(p), path.Base(p), digest, err
}

// check is the check before a new file is received and again before it is published.
// The caller holds the writer lock.
func (l *Library) check(day, name string, want pics.Digest, seen []string) (*dayDir, error) {
	d, err := l.readDay(day)
	if err != nil {
		return nil, err
	}
	if err := d.writable(); err != nil {
		return nil, err
	}
	switch _, err := l.lstat(path.Join(day, name)); {
	case err == nil:
		return nil, fmt.Errorf("%w: %q exists", pics.ErrConflict, path.Join(day, name))
	case !errors.Is(err, pics.ErrNotFound):
		return nil, err
	}
	for recorded, digest := range d.sums {
		if recorded == name && digest != want || recorded != name && strings.EqualFold(recorded, name) {
			return nil, fmt.Errorf("%w: %s records %q with other content or case", pics.ErrConflict, path.Join(day, sumsName), recorded)
		}
	}

	// Group as if the new file and every [captures] member were already there.
	files := append(slices.Clone(d.files), pics.File{Name: name})
	there := map[string]bool{}
	for _, f := range files {
		there[f.Name] = true
	}
	for _, members := range d.meta.Captures {
		for _, member := range members {
			if !there[member] {
				there[member] = true
				files = append(files, pics.File{Name: member})
			}
		}
	}
	var archived []string // the files of the capture of name that are on disk
	for _, c := range pics.NewDay(day, d.meta, files).Captures {
		if !slices.ContainsFunc(c.Files, func(f pics.File) bool { return f.Name == name }) {
			continue
		}
		if c.Problem != "" {
			return nil, fmt.Errorf("%w: capture %q: %s", pics.ErrConflict, c.Key, c.Problem)
		}
		for _, f := range c.Files {
			if slices.ContainsFunc(d.files, func(on pics.File) bool { return on.Name == f.Name }) {
				archived = append(archived, f.Name)
			}
		}
	}
	slices.Sort(archived)
	if !slices.Equal(archived, slices.Compact(slices.Sorted(slices.Values(seen)))) {
		return nil, fmt.Errorf("%w: the files of the capture of %q have changed: the archive has %q, the import knows %q",
			pics.ErrConflict, name, archived, seen)
	}
	return d, nil
}

// Receive streams body into a temporary file beside path and verifies it.
func (l *Library) Receive(ctx context.Context, p string, size int64, want pics.Digest, seen []string, body io.Reader) (*Temp, error) {
	day, name, want, err := splitFile(p, want)
	if err != nil {
		return nil, err
	}
	t := &Temp{l: l, day: day, name: name, digest: want}
	err = l.Update(ctx, func(*Tx) error {
		if _, err := l.check(day, name, want, seen); err != nil {
			return err
		}
		return t.create()
	})
	if err != nil {
		return nil, err
	}
	// One byte more than announced is enough to see that the body is too long.
	n, digest, err := copyHash(t.f, ctxReader{ctx, io.LimitReader(body, size+1)})
	if crash := l.step("stream"); crash != nil {
		t.close()
		return nil, crash
	}
	if err == nil && (n != size || digest != want) {
		err = fmt.Errorf("%w: %s: received %d bytes with digest %s", pics.ErrMismatch, name, n, digest)
	}
	if err == nil {
		err = l.fsync(t.f, "temp")
	}
	if err == nil {
		err = t.reread(ctx)
	}
	if err != nil {
		t.Discard()
		return nil, err
	}
	return t, nil
}

// Commit publishes a received file under its name and records it.
func (tx *Tx) Commit(t *Temp, o pics.Origin, seen []string) error {
	l := tx.l
	if t.f == nil {
		return fmt.Errorf("%w: the temporary file of %q is gone", pics.ErrInvalid, t.name)
	}
	d, err := l.check(t.day, t.name, t.digest, seen)
	if err != nil {
		return err
	}
	// Built before the link: provenance that cannot be written publishes nothing.
	imports, err := addImport(d.imports, o, t.name)
	if err != nil {
		return err
	}
	open, err := t.f.Stat()
	if err != nil {
		return err
	}
	named, err := l.root.Lstat(t.path)
	if err != nil {
		return err
	}
	if !os.SameFile(open, named) {
		return fmt.Errorf("%w: the temporary file of %q was replaced", pics.ErrConflict, t.name)
	}
	if err := l.step("check"); err != nil {
		t.close()
		return err
	}
	// A hard link, unlike a rename, never replaces a file.
	if err := l.root.Link(t.path, path.Join(t.day, t.name)); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %q exists", pics.ErrConflict, path.Join(t.day, t.name))
	} else if err != nil {
		return err
	}
	if err := l.step("link"); err != nil {
		t.close()
		return err
	}
	if err := t.Discard(); err != nil {
		return err
	}
	if err := l.sync(t.day); err != nil {
		return err
	}
	return l.record(d, t.name, t.digest, imports)
}

// record writes the provenance and then the digest, which marks the file as complete.
func (l *Library) record(d *dayDir, name string, digest pics.Digest, imports []byte) error {
	if err := l.replace(d.path, importsName, imports); err != nil {
		return err
	}
	d.sums[name] = digest
	return l.replace(d.path, sumsName, formatSums(d.sums))
}

// Found is an archived file that has the expected content.
type Found struct {
	day, name string
	digest    pics.Digest
	recorded  bool
	f         *os.File    // the hashed file, when not recorded
	info      fs.FileInfo // of f before it was hashed
}

// Recorded reports whether the digest is on record; if not, the file needs Record.
func (f *Found) Recorded() bool { return f.recorded }

// Close closes the file.
func (f *Found) Close() error {
	if f.f == nil {
		return nil
	}
	file := f.f
	f.f = nil
	return file.Close()
}

// Existing compares an archived file with want: ErrNotFound if absent, ErrConflict if different.
func (l *Library) Existing(ctx context.Context, p string, size int64, want pics.Digest) (*Found, error) {
	day, name, want, err := splitFile(p, want)
	if err != nil {
		return nil, err
	}
	info, err := l.dayFile(p, l.lstat)
	if err != nil {
		return nil, err
	}
	differs := fmt.Errorf("%w: %q exists with other content", pics.ErrConflict, p)
	b, err := readRegular(l.root, path.Join(day, sumsName))
	var sums map[string]pics.Digest
	if err == nil {
		sums, err = parseSums(b)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", pics.ErrMalformed, path.Join(day, sumsName), err)
	}
	if info.Size() != size || sums[name] != "" && sums[name] != want {
		return nil, differs
	}
	found := &Found{day: day, name: name, digest: want, recorded: sums[name] != ""}
	if found.recorded {
		return found, nil
	}
	f, err := l.root.Open(p)
	if err != nil {
		return nil, err
	}
	found.f = f
	found.info, err = f.Stat()
	var n int64
	var digest pics.Digest
	if err == nil {
		n, digest, err = copyHash(io.Discard, ctxReader{ctx, f})
	}
	if err == nil && (n != size || digest != want) {
		err = differs
	}
	if err != nil {
		found.Close()
		return nil, err
	}
	return found, nil
}

// Record records the digest of a file that was found without one. It leaves the file as
// it is, and reports false when another writer has recorded the same digest meanwhile.
func (tx *Tx) Record(f *Found, o pics.Origin) (recorded bool, err error) {
	l := tx.l
	if f.recorded {
		return false, nil
	}
	if f.f == nil {
		return false, fmt.Errorf("%w: %q is closed", pics.ErrInvalid, f.name)
	}
	d, err := l.readDay(f.day)
	if err != nil {
		return false, err
	}
	p := path.Join(f.day, f.name)
	now, err := l.lstat(p)
	if err != nil && !errors.Is(err, pics.ErrNotFound) {
		return false, err
	}
	// f is still open, so its inode cannot have been used again.
	if err != nil || !os.SameFile(now, f.info) || now.Size() != f.info.Size() || !now.ModTime().Equal(f.info.ModTime()) {
		return false, fmt.Errorf("%w: %q changed while it was compared", pics.ErrConflict, p)
	}
	if err := d.writable(); err != nil {
		return false, err
	}
	if digest := d.sums[f.name]; digest == f.digest {
		return false, nil
	} else if digest != "" {
		return false, fmt.Errorf("%w: %q is recorded with other content", pics.ErrConflict, p)
	}
	imports, err := addImport(d.imports, o, f.name)
	if err != nil {
		return false, err
	}
	// A file that something else wrote may not be on disk yet.
	if err := l.fsync(f.f, f.name); err != nil {
		return false, err
	}
	if err := l.record(d, f.name, f.digest, imports); err != nil {
		return false, err
	}
	return true, nil
}

// replace writes dir/name atomically and durably and keeps its mode.
// The caller holds the writer lock.
func (l *Library) replace(dir, name string, data []byte) error {
	p := path.Join(dir, name)
	mode := fs.FileMode(0o644)
	if info, err := l.root.Lstat(p); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := path.Join(dir, tempPrefix+rand.Text())
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode) // whatever the umask is
	}
	if err == nil {
		err = l.fsync(f, name)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		if crash := l.step("write " + name); crash != nil {
			return crash
		}
		err = l.root.Rename(tmp, p)
	}
	if err != nil {
		l.root.Remove(tmp)
		return err
	}
	if err := l.sync(dir); err != nil {
		return err
	}
	return l.step("replace " + name)
}

// fsync makes the content of a file durable.
func (l *Library) fsync(f *os.File, name string) error {
	if err := f.Sync(); err != nil {
		return err
	}
	return l.step("fsync " + name)
}

// sync makes the entries of a directory durable.
func (l *Library) sync(dir string) error {
	f, err := l.root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return err
	}
	return l.step("sync " + dir)
}

// cleanup removes the temporary files in dir that nobody has locked.
// The caller holds the writer lock.
func (l *Library) cleanup(dir string) error {
	entries, err := readDir(l.root, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		// Only the exact form of our names: rand.Text gives 26 characters of base32.
		random, ok := strings.CutPrefix(e.Name(), tempPrefix)
		if !ok || len(random) != 26 || strings.Trim(random, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" || !e.Type().IsRegular() {
			continue
		}
		p := path.Join(dir, e.Name())
		f, err := l.root.Open(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			err = l.root.Remove(p)
		}
		f.Close()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
