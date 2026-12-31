package archive

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"

	"github.com/hubertat/pics"
)

// Verify checks every file below dir, which needs no library above it, against the
// SHA256SUMS files. Nil means that the traversal was complete.
func Verify(ctx context.Context, dir string, report func(pics.Check) error) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return verify(ctx, root, ".", report)
}

// Verify checks every file below the library path p, or the whole library for "".
func (l *Library) Verify(ctx context.Context, p string, report func(pics.Check) error) error {
	if p == "" {
		return verify(ctx, l.root, ".", report)
	}
	info, err := l.lstat(p)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w path %q: not a directory", pics.ErrInvalid, p)
	}
	return verify(ctx, l.root, p, report)
}

func verify(ctx context.Context, root *os.Root, start string, report func(pics.Check) error) error {
	var unlisted error // the traversal goes on, and fails at the end
	var visit func(dir string) error
	visit = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Read before the listing: a file published meanwhile is then unrecorded, not missing.
		sumsPath := path.Join(dir, sumsName)
		status := "unreadable"
		var sums map[string]pics.Digest
		b, sumsErr := readRegular(root, sumsPath)
		if sumsErr == nil {
			status = "malformed"
			sums, sumsErr = parseSums(b)
		}
		entries, err := readDir(root, dir)
		if err != nil {
			unlisted = fmt.Errorf("not all directories were listed: %w", err)
			return report(pics.Check{Path: dir, Status: "unreadable", Text: err.Error()})
		}
		if sumsErr != nil {
			if err := report(pics.Check{Path: sumsPath, Status: status, Text: sumsErr.Error()}); err != nil {
				return err
			}
		}

		names := map[string]fs.DirEntry{} // nil for a name that only SHA256SUMS has
		for name := range sums {
			names[name] = nil
		}
		for _, e := range entries {
			names[e.Name()] = e
		}
		var dirs []string
		for _, name := range slices.Sorted(maps.Keys(names)) {
			if skipped(name) {
				continue
			}
			e, recorded := names[name], sums[name]
			c := pics.Check{Path: path.Join(dir, name)}
			if e != nil && e.IsDir() {
				dirs = append(dirs, c.Path)
				e = nil
			}
			switch {
			case e == nil && recorded == "":
				continue
			case e == nil:
				c.Status = "missing"
			case !e.Type().IsRegular():
				c.Status, c.Text = "unreadable", notFollowed
			case recorded == "":
				c.Status = "unrecorded"
			default:
				digest, err := hashFile(ctx, root, c.Path)
				switch {
				case ctx.Err() != nil:
					return ctx.Err()
				case err != nil:
					c.Status, c.Text = "unreadable", err.Error()
				case digest != recorded:
					c.Status = "changed"
				default:
					c.Status = "ok"
				}
			}
			if err := report(c); err != nil {
				return err
			}
		}
		for _, sub := range dirs {
			if err := visit(sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(start); err != nil {
		return err
	}
	// Cancelled during the last file, nothing above has noticed.
	if err := ctx.Err(); err != nil {
		return err
	}
	return unlisted
}

func hashFile(ctx context.Context, root *os.Root, p string) (pics.Digest, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, digest, err := copyHash(io.Discard, ctxReader{ctx, f})
	return digest, err
}
