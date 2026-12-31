package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/hubertat/pics"
	_ "modernc.org/sqlite"
)

// schemaVersion is stored in user_version. Any other value fails SchemaOK; there are no migrations.
const schemaVersion = 1

const schema = `
CREATE TABLE collections (path TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT NOT NULL);
CREATE TABLE days (path TEXT PRIMARY KEY, collection TEXT NOT NULL, date TEXT NOT NULL,
	title TEXT NOT NULL, problems TEXT NOT NULL);
CREATE TABLE captures (day TEXT NOT NULL, key TEXT NOT NULL, rating TEXT, problem TEXT NOT NULL,
	PRIMARY KEY (day, key));
CREATE TABLE files (day TEXT NOT NULL, name TEXT NOT NULL, capture TEXT, seq INTEGER,
	size INTEGER NOT NULL, digest TEXT NOT NULL, taken TEXT NOT NULL, make TEXT NOT NULL,
	model TEXT NOT NULL, orientation INTEGER NOT NULL, PRIMARY KEY (day, name));
CREATE INDEX files_by_capture ON files (day, capture, seq);
CREATE TABLE tags (day TEXT NOT NULL, capture TEXT NOT NULL, seq INTEGER NOT NULL, tag TEXT NOT NULL,
	PRIMARY KEY (day, capture, seq));`

// fileJSON is a files row (alias f) as the JSON object that pics.File decodes from.
const fileJSON = `json_object('Name', f.name, 'Size', f.size, 'Digest', f.digest,
	'Exif', json_object('Taken', f.taken, 'Make', f.make, 'Model', f.model, 'Orientation', f.orientation))`

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type Index struct {
	db *sql.DB
}

// Open opens the index file at path, creating it if needed. The schema is not checked; see SchemaOK.
func Open(path string) (*Index, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: abs, RawQuery: "_txlock=immediate&_busy_timeout=5000&_journal_mode=WAL"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Index{db: db}, nil
}

func (x *Index) Close() error {
	return x.db.Close()
}

// SchemaOK reports whether user_version matches this version of the schema. It says nothing about freshness.
func (x *Index) SchemaOK(ctx context.Context) (bool, error) {
	var v int
	err := x.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v)
	return v == schemaVersion, err
}

// Rebuild drops every table, recreates the schema and puts what fill gives, in one transaction.
func (x *Index) Rebuild(ctx context.Context, fill func(put func(pics.Collection, pics.Day) error) error) error {
	return x.write(ctx, func(tx *sql.Tx) error {
		names, err := queryAll(ctx, tx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT GLOB 'sqlite_*'",
			func(r *sql.Rows) (string, error) {
				var name string
				err := r.Scan(&name)
				return name, err
			})
		if err != nil {
			return err
		}
		for _, name := range names {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE "%s"`, strings.ReplaceAll(name, `"`, `""`))); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, schema+fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion)); err != nil {
			return err
		}
		return fill(func(c pics.Collection, d pics.Day) error { return putDay(ctx, tx, c, d) })
	})
}

// PutDay replaces the day with d, so its captures, files and tags that are gone are removed.
func (x *Index) PutDay(ctx context.Context, c pics.Collection, d pics.Day) error {
	return x.write(ctx, func(tx *sql.Tx) error { return putDay(ctx, tx, c, d) })
}

// Exif returns the files of a day by name, with their stored EXIF.
func (x *Index) Exif(ctx context.Context, day string) (map[string]pics.File, error) {
	files, err := queryAll(ctx, x.db, "SELECT "+fileJSON+" FROM files f WHERE f.day = ?", scanFile, day)
	if err != nil {
		return nil, err
	}
	byName := map[string]pics.File{}
	for _, f := range files {
		byName[f.Name] = f
	}
	return byName, nil
}

func (x *Index) Collections(ctx context.Context) ([]pics.CollectionInfo, error) {
	return queryAll(ctx, x.db, `SELECT co.path, co.title, co.description,
		COALESCE(MIN(NULLIF(d.date, '')), ''), COALESCE(MAX(NULLIF(d.date, '')), ''),
		COUNT(DISTINCT d.path), COUNT(c.key), COUNT(CASE WHEN c.key IS NOT NULL AND c.rating IS NULL THEN 1 END)
		FROM collections co
		LEFT JOIN days d ON d.collection = co.path
		LEFT JOIN captures c ON c.day = d.path
		GROUP BY co.path ORDER BY co.path`,
		func(r *sql.Rows) (pics.CollectionInfo, error) {
			var ci pics.CollectionInfo
			err := r.Scan(&ci.Path, &ci.Title, &ci.Description, &ci.First, &ci.Last, &ci.Days, &ci.Captures, &ci.Unrated)
			return ci, err
		})
}

// Days lists the days of a collection, or of all collections when collection is "", sorted by path.
func (x *Index) Days(ctx context.Context, collection string) ([]pics.DayInfo, error) {
	return queryAll(ctx, x.db, `SELECT d.path, d.date, d.title, d.problems,
		(SELECT COUNT(*) FROM captures c WHERE c.day = d.path),
		(SELECT COUNT(*) FROM captures c WHERE c.day = d.path AND c.rating IS NULL),
		(SELECT COUNT(*) FROM files f WHERE f.day = d.path AND f.capture IS NULL)
		FROM days d WHERE ? = '' OR d.collection = ? ORDER BY d.path`,
		func(r *sql.Rows) (pics.DayInfo, error) {
			var di pics.DayInfo
			var problems string
			if err := r.Scan(&di.Path, &di.Date, &di.Title, &problems, &di.Captures, &di.Unrated, &di.Others); err != nil {
				return di, err
			}
			err := json.Unmarshal([]byte(problems), &di.Problems)
			return di, err
		}, collection, collection)
}

// Captures returns the captures that match q, sorted by day path and then key. Limit 0 means no limit.
func (x *Index) Captures(ctx context.Context, q pics.Query) ([]pics.Hit, error) {
	var where []string
	var args []any
	if q.Collection != "" {
		where = append(where, "d.collection = ?")
		args = append(args, q.Collection)
	}
	if q.Tag != "" {
		where = append(where, "EXISTS (SELECT 1 FROM tags t WHERE t.day = c.day AND t.capture = c.key AND t.tag = ?)")
		args = append(args, q.Tag)
	}
	if q.Rating != nil {
		if *q.Rating == pics.Unrated {
			where = append(where, "c.rating IS NULL")
		} else {
			where = append(where, "c.rating = ?")
			args = append(args, string(*q.Rating))
		}
	}
	// One statement, so the files and tags come from the same snapshot as the captures.
	query := `SELECT c.day, c.key, c.rating, c.problem,
		(SELECT json_group_array(` + fileJSON + `) FROM (SELECT * FROM files WHERE day = c.day AND capture = c.key ORDER BY seq) f),
		(SELECT json_group_array(tag) FROM (SELECT tag FROM tags WHERE day = c.day AND capture = c.key ORDER BY seq))
		FROM captures c JOIN days d ON d.path = c.day`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	limit := -1 // a negative LIMIT means no limit in SQLite
	if q.Limit > 0 {
		limit = q.Limit
	}
	query += " ORDER BY c.day, c.key LIMIT ? OFFSET ?"
	args = append(args, limit, q.Offset)
	return queryAll(ctx, x.db, query, func(r *sql.Rows) (pics.Hit, error) {
		var h pics.Hit
		var rating sql.NullString
		var files, tags string
		if err := r.Scan(&h.Day, &h.Capture.Key, &rating, &h.Capture.Problem, &files, &tags); err != nil {
			return h, err
		}
		h.Capture.Rating = pics.Rating(rating.String)
		if err := json.Unmarshal([]byte(files), &h.Capture.Files); err != nil {
			return h, err
		}
		if err := json.Unmarshal([]byte(tags), &h.Capture.Tags); err != nil {
			return h, err
		}
		if len(h.Capture.Tags) == 0 {
			h.Capture.Tags = nil // "[]" decodes to an empty slice
		}
		return h, nil
	}, args...)
}

func (x *Index) Tags(ctx context.Context) ([]pics.TagCount, error) {
	return queryAll(ctx, x.db,
		"SELECT tag, COUNT(*) FROM (SELECT DISTINCT day, capture, tag FROM tags) GROUP BY tag ORDER BY tag",
		func(r *sql.Rows) (pics.TagCount, error) {
			var tc pics.TagCount
			err := r.Scan(&tc.Tag, &tc.Count)
			return tc, err
		})
}

// write runs fn in one transaction, which takes the write lock when it begins.
func (x *Index) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// putDay replaces the rows of day d.Path and writes the collection c. After the first failing statement the rest are skipped.
func putDay(ctx context.Context, tx *sql.Tx, c pics.Collection, d pics.Day) error {
	problems, err := json.Marshal(d.Problems)
	if err != nil {
		return err
	}
	exec := func(query string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, query, args...)
		}
	}
	file := func(f pics.File, key, seq any) {
		exec(`INSERT INTO files (day, name, capture, seq, size, digest, taken, make, model, orientation)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.Path, f.Name, key, seq, f.Size, f.Digest, f.Exif.Taken.UTC().Format(time.RFC3339Nano),
			f.Exif.Make, f.Exif.Model, f.Exif.Orientation)
	}
	exec(`INSERT INTO collections (path, title, description) VALUES (?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET title = excluded.title, description = excluded.description`,
		c.Path, c.Title, c.Description)
	for _, t := range []string{"tags", "files", "captures"} {
		exec("DELETE FROM "+t+" WHERE day = ?", d.Path)
	}
	exec("DELETE FROM days WHERE path = ?", d.Path)
	exec("INSERT INTO days (path, collection, date, title, problems) VALUES (?, ?, ?, ?, ?)",
		d.Path, c.Path, d.Date, d.Title, problems)
	for _, f := range d.Others {
		file(f, nil, nil)
	}
	for _, cp := range d.Captures {
		var rating any // NULL when unrated
		if cp.Rating != pics.Unrated {
			rating = string(cp.Rating)
		}
		exec("INSERT INTO captures (day, key, rating, problem) VALUES (?, ?, ?, ?)", d.Path, cp.Key, rating, cp.Problem)
		for i, f := range cp.Files {
			file(f, cp.Key, i)
		}
		for i, tag := range cp.Tags {
			exec("INSERT INTO tags (day, capture, seq, tag) VALUES (?, ?, ?, ?)", d.Path, cp.Key, i, tag)
		}
	}
	return err
}

// queryAll runs query and returns what scan makes of each row.
func queryAll[T any](ctx context.Context, q querier, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// scanFile decodes one row selected as fileJSON.
func scanFile(r *sql.Rows) (pics.File, error) {
	var f pics.File
	var obj string
	if err := r.Scan(&obj); err != nil {
		return f, err
	}
	err := json.Unmarshal([]byte(obj), &f)
	return f, err
}
