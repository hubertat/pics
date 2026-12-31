package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
)

//go:embed templates
var templates embed.FS

// pageSet holds each page template with the layout and the shared fragments.
type pageSet map[string]*template.Template

func parsePages() (pageSet, error) {
	pages := pageSet{}
	for _, name := range []string{"collections.html", "collection.html", "day.html", "capture.html", "find.html", "error.html"} {
		t, err := template.New(name).Funcs(template.FuncMap{"count": pics.Count, "size": pics.Size, "link": link}).
			ParseFS(templates, "templates/layout.html", "templates/fragments.html", "templates/"+name)
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	return pages, nil
}

func (s *server) render(w http.ResponseWriter, code int, page string, data any) {
	s.execute(w, code, page, "layout", data)
}

func (s *server) fragment(w http.ResponseWriter, code int, name string, data any) {
	s.execute(w, code, "error.html", name, data)
}

func (s *server) execute(w http.ResponseWriter, code int, page, name string, data any) {
	var b bytes.Buffer
	if err := s.pages[page].ExecuteTemplate(&b, name, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // else Back shows ratings from before a save
	w.WriteHeader(code)
	w.Write(b.Bytes()) // fails only when the client is gone
}

// link is prefix and an archive path as a URL; names may contain "?", "#" and "%".
func link(prefix, p string) string {
	return (&url.URL{Path: prefix + p}).String()
}

type crumb struct {
	Name, URL string
	Up        bool // where Esc goes
}

// crumbs starts the trail at the home page; the last element is the current page.
func crumbs(c ...crumb) []crumb {
	all := append([]crumb{{Name: "pics"}}, c...)
	if len(c) > 0 {
		all[0].URL = "/"
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].URL != "" {
			all[i].Up = true
			break
		}
	}
	return all
}

type head struct {
	Title  string
	Crumbs []crumb
}

type errorPage struct {
	head
	Text string
}

// controls is the rating and the tags of a capture, the part that a save replaces.
type controls struct {
	ID, Key          string
	Full             bool   // with tag editing
	RateURL, TagsURL string // "": cannot be changed
	Rating           pics.Rating
	Tags             []string
}

func newControls(id, day string, c pics.Capture, readOnly bool) controls {
	v := controls{ID: id, Key: c.Key, Full: id == "controls", Rating: c.Rating, Tags: c.Tags}
	if !readOnly && c.Problem == "" && pics.CheckName(c.Key) == nil {
		v.RateURL = link("/rating/", day+"/"+c.Key)
		v.TagsURL = link("/tags/", day+"/"+c.Key)
	}
	return v
}

// tile is one capture of a grid.
type tile struct {
	Key, URL     string // URL is "" when the key cannot be in one
	Thumb, Class string // Thumb is "" for a capture without JPEG
	Kinds        string
	Day, DayURL  string // in search results only
	Problem      string
	Controls     controls
}

func newTile(i int, day string, c pics.Capture, readOnly bool, query string) tile {
	t := tile{Key: c.Key, Problem: c.Problem, Controls: newControls("c"+strconv.Itoa(i), day, c, readOnly)}
	if pics.CheckName(c.Key) == nil {
		t.URL = link("/capture/", day+"/"+c.Key) + query
	}
	var kinds []string
	for _, f := range c.Files {
		kinds = append(kinds, strings.ToUpper(strings.TrimPrefix(path.Ext(f.Name), ".")))
	}
	t.Kinds = strings.Join(kinds, "+")
	if len(c.Files) > 0 && pics.KindOf(c.Files[0].Name) == pics.JPEG {
		t.Thumb = link("/thumb/", day+"/"+c.Files[0].Name)
		if o := c.Files[0].Exif.Orientation; o >= 2 && o <= 8 {
			t.Class = "o" + strconv.Itoa(o)
		}
	}
	return t
}

// ratingFilter reads ?rating=: nil for any, and "none" for unrated.
func ratingFilter(s string) (*pics.Rating, error) {
	switch s {
	case "":
		return nil, nil
	case "none":
		r := pics.Unrated
		return &r, nil
	}
	r, err := pics.ParseRating(s)
	return &r, err
}

// filterQuery is the part of q that capture links and the way back to the day carry.
func filterQuery(q url.Values) string {
	keep := url.Values{"rating": {q.Get("rating")}, "tag": {q.Get("tag")}}
	maps.DeleteFunc(keep, func(_ string, v []string) bool { return v[0] == "" })
	if len(keep) == 0 {
		return ""
	}
	return "?" + keep.Encode()
}

func matches(c pics.Capture, rating *pics.Rating, tag string) bool {
	return (rating == nil || c.Rating == *rating) && (tag == "" || slices.Contains(c.Tags, tag))
}

// collectionOf finds the collection above a day; organizational directories may lie between.
func (s *server) collectionOf(day string) (pics.Collection, error) {
	for dir := path.Dir(day); dir != "."; dir = path.Dir(dir) {
		c, err := s.app.Collection(dir)
		if errors.Is(err, pics.ErrNotFound) {
			continue
		}
		if errors.Is(err, pics.ErrMalformed) {
			err = nil
		}
		return c, err
	}
	return pics.Collection{}, nil
}

// dayCrumbs is the trail from the home page to a day, which is a link.
func (s *server) dayCrumbs(day string) ([]crumb, error) {
	c, err := s.collectionOf(day)
	if err != nil {
		return nil, err
	}
	var trail []crumb
	if c.Path != "" {
		name := c.Title
		if name == "" {
			name = c.Path
		}
		trail = append(trail, crumb{Name: name, URL: link("/collection/", c.Path)})
	}
	return append(trail, crumb{Name: path.Base(day), URL: link("/day/", day)}), nil
}

func (s *server) collections(w http.ResponseWriter, r *http.Request) {
	list, err := s.app.Collections(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tags, err := s.app.Tags(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "collections.html", struct {
		head
		Collections []pics.CollectionInfo
		Tags        []pics.TagCount
	}{head{"Collections", crumbs()}, list, tags})
}

func (s *server) collection(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	c, err := s.app.Collection(p)
	problem := ""
	switch {
	case errors.Is(err, pics.ErrMalformed):
		problem = err.Error()
	case err != nil:
		s.fail(w, r, err)
		return
	}
	days, err := s.app.Days(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	title := c.Title
	if title == "" {
		title = p
	}
	s.render(w, http.StatusOK, "collection.html", struct {
		head
		Collection pics.Collection
		Problem    string
		Days       []pics.DayInfo
	}{head{title, crumbs(crumb{Name: title})}, c, problem, days})
}

func (s *server) day(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	q := r.URL.Query()
	want, err := ratingFilter(q.Get("rating"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.app.Day(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	trail, err := s.dayCrumbs(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	trail[len(trail)-1].URL = ""

	tag := q.Get("tag")
	var tags []string
	var tiles []tile
	unrated := 0
	for i, c := range d.Captures {
		tags = append(tags, c.Tags...)
		if c.Rating == pics.Unrated {
			unrated++
		}
		if matches(c, want, tag) {
			tiles = append(tiles, newTile(i, p, c, d.ReadOnly, filterQuery(q)))
		}
	}
	slices.Sort(tags)
	s.render(w, http.StatusOK, "day.html", struct {
		head
		Day              pics.Day
		Tiles            []tile
		Unrated          int
		Rating, Tag, URL string
		Tags             []string
	}{head{path.Base(p), crumbs(trail...)}, d, tiles, unrated, q.Get("rating"), tag, link("/day/", p), slices.Compact(tags)})
}

// splitCapture splits day + "/" + key. path.Split does not clean, so "a/../b" stays invalid.
func splitCapture(p string) (day, key string) {
	day, key = path.Split(p)
	return strings.TrimSuffix(day, "/"), key
}

type fileRow struct {
	pics.File
	URL string
}

func (s *server) capture(w http.ResponseWriter, r *http.Request) {
	day, key := splitCapture(r.PathValue("path"))
	q := r.URL.Query()
	want, err := ratingFilter(q.Get("rating"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.app.Day(r.Context(), day)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(d.Captures, func(c pics.Capture) bool { return c.Key == key })
	if i < 0 || pics.CheckName(key) != nil {
		s.fail(w, r, fmt.Errorf("%w: no capture %q in %q", pics.ErrNotFound, key, day))
		return
	}
	c := d.Captures[i]
	trail, err := s.dayCrumbs(day)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	query := filterQuery(q)
	trail[len(trail)-1].URL += query + "#k-" + url.PathEscape(key) // Esc returns to this tile
	tags, err := s.app.Tags(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}

	var jpeg string
	var exif pics.Exif
	var files []fileRow
	for _, f := range c.Files {
		u := link("/file/", day+"/"+f.Name)
		files = append(files, fileRow{f, u})
		if jpeg == "" && pics.KindOf(f.Name) == pics.JPEG {
			jpeg = u
		}
		if exif == (pics.Exif{}) {
			exif = f.Exif
		}
	}
	// The open capture may no longer match: previous and next go from its place in the day.
	neighbour := func(step int) (page, jpeg string) {
		for j := i + step; j >= 0 && j < len(d.Captures); j += step {
			if n := d.Captures[j]; pics.CheckName(n.Key) == nil && matches(n, want, q.Get("tag")) {
				if pics.KindOf(n.Files[0].Name) == pics.JPEG {
					jpeg = link("/file/", day+"/"+n.Files[0].Name)
				}
				return link("/capture/", day+"/"+n.Key) + query, jpeg
			}
		}
		return "", ""
	}
	prev, _ := neighbour(-1)
	next, preload := neighbour(1)
	s.render(w, http.StatusOK, "capture.html", struct {
		head
		Controls                  controls
		Capture                   pics.Capture
		ReadOnly                  bool
		JPEG, Prev, Next, Preload string
		Files                     []fileRow
		Exif                      pics.Exif
		Tags                      []pics.TagCount
	}{
		head{key, crumbs(append(trail, crumb{Name: key})...)},
		newControls("controls", day, c, d.ReadOnly), c, d.ReadOnly,
		jpeg, prev, next, preload, files, exif, tags,
	})
}

const perPage = 200

func (s *server) find(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rating, err := ratingFilter(q.Get("rating"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page := 1
	if v := q.Get("page"); v != "" {
		if page, err = strconv.Atoi(v); err != nil || page < 1 {
			s.fail(w, r, fmt.Errorf("%w page %q", pics.ErrInvalid, v))
			return
		}
	}
	hits, collections, tags, err := s.search(r.Context(), pics.Query{
		Collection: q.Get("collection"), Tag: q.Get("tag"), Rating: rating,
		Limit: perPage + 1, Offset: (page - 1) * perPage, // one more shows that there is a next page
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pageURL := func(n int) string {
		q.Set("page", strconv.Itoa(n))
		return "/find?" + q.Encode()
	}
	var prev, next string
	if page > 1 {
		prev = pageURL(page - 1)
	}
	if len(hits) > perPage {
		hits = hits[:perPage]
		next = pageURL(page + 1)
	}
	var tiles []tile
	for i, h := range hits {
		t := newTile(i, h.Day, h.Capture, false, filterQuery(q))
		t.Day, t.DayURL = h.Day, link("/day/", h.Day)
		tiles = append(tiles, t)
	}
	s.render(w, http.StatusOK, "find.html", struct {
		head
		Collection, Tag, Rating, Prev, Next string
		Collections                         []pics.CollectionInfo
		Tags                                []pics.TagCount
		Tiles                               []tile
		Page                                int
	}{
		head{"Find", crumbs(crumb{Name: "find"})},
		q.Get("collection"), q.Get("tag"), q.Get("rating"), prev, next, collections, tags, tiles, page,
	})
}

func (s *server) search(ctx context.Context, q pics.Query) (hits []pics.Hit, c []pics.CollectionInfo, t []pics.TagCount, err error) {
	if hits, err = s.app.Captures(ctx, q); err != nil {
		return
	}
	if c, err = s.app.Collections(ctx); err != nil {
		return
	}
	t, err = s.app.Tags(ctx)
	return
}

// file serves an original. Only JPEG is shown by the browser: anything else on a
// card, HTML included, is a download.
func (s *server) file(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	f, err := s.app.OpenFile(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if pics.KindOf(p) == pics.JPEG {
		w.Header().Set("Content-Type", "image/jpeg")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func (s *server) thumb(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	f, err := s.app.OpenFile(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := archive.Thumbnail(f)
	if err != nil { // none, or broken EXIF: the original is the preview
		http.Redirect(w, r, link("/file/", p), http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeContent(w, r, "", info.ModTime(), bytes.NewReader(b))
}

func (s *server) rating(w http.ResponseWriter, r *http.Request) {
	day, key := splitCapture(r.PathValue("path"))
	err := r.ParseForm()
	// A missing field must not clear the rating.
	if err != nil || !r.PostForm.Has("rating") {
		s.fail(w, r, fmt.Errorf("%w form: no rating", pics.ErrInvalid))
		return
	}
	rating, err := pics.ParseRating(r.PostForm.Get("rating"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.app.SetRating(r.Context(), day, key, rating)
	s.saved(w, r, day, c, nil, err)
}

func (s *server) tags(w http.ResponseWriter, r *http.Request) {
	day, key := splitCapture(r.PathValue("path"))
	err := r.ParseForm()
	add, remove := r.PostForm["add"], r.PostForm["remove"]
	if err != nil || len(add)+len(remove) == 0 {
		s.fail(w, r, fmt.Errorf("%w form: no tag to add or remove", pics.ErrInvalid))
		return
	}
	c, err := s.app.EditTags(r.Context(), day, key, add, remove)
	if err != nil && !errors.Is(err, app.ErrIndex) {
		s.fail(w, r, err)
		return
	}
	// The suggestions include a new tag at once; without them the save still stands.
	all, _ := s.app.Tags(r.Context())
	s.saved(w, r, day, c, all, err)
}

// saved answers a change with the new controls, for the element that htmx targets.
func (s *server) saved(w http.ResponseWriter, r *http.Request, day string, c pics.Capture, tags []pics.TagCount, err error) {
	var warning line
	switch {
	case errors.Is(err, app.ErrIndex) && c.Key == "":
		// What was saved is unknown: controls made from c would show it as unrated.
		s.message(w, r, http.StatusOK, "Saved, but could not be read back; reload")
		return
	case errors.Is(err, app.ErrIndex):
		warning = line{captureOf(r), err.Error()}
	case err != nil:
		s.fail(w, r, err)
		return
	}
	id := "controls"
	if _, target, ok := strings.Cut(r.Header.Get("HX-Target"), "#"); ok {
		id = target
	}
	s.fragment(w, http.StatusOK, "saved", struct {
		Controls controls
		Tags     []pics.TagCount
		Warning  line
	}{newControls(id, day, c, false), tags, warning})
}
