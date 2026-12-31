package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) // fails only when the client is gone
}

func (s *server) inventory(w http.ResponseWriter, r *http.Request) {
	inv, err := s.app.Inventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func (s *server) ensureDay(w http.ResponseWriter, r *http.Request) {
	var d pics.DaySpec
	if !s.readJSON(w, r, &d) {
		return
	}
	created, err := s.app.EnsureDay(r.Context(), d)
	answer := map[string]string{"path": d.Collection + "/" + d.Name}
	switch {
	case errors.Is(err, app.ErrIndex):
		answer["warning"] = err.Error()
	case err != nil:
		s.fail(w, r, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, answer)
}

func (s *server) put(w http.ResponseWriter, r *http.Request) {
	// A chunked request has no Content-Length; Go reports 0 for one without either.
	if r.Header.Get("Content-Length") == "" {
		s.failStatus(w, r, http.StatusLengthRequired, "Content-Length is required")
		return
	}
	q := r.URL.Query()
	digest, err := pics.ParseDigest(q.Get("sha256"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	at, err := time.Parse(time.RFC3339Nano, q.Get("import"))
	// Provenance without these cannot be written; refuse before the body is sent.
	if err != nil || at.IsZero() || q.Get("source") == "" {
		s.fail(w, r, fmt.Errorf("%w upload: import time and source are required", pics.ErrInvalid))
		return
	}
	res, err := s.app.Put(r.Context(), app.Upload{
		Path:   r.PathValue("path"),
		Size:   r.ContentLength,
		Digest: digest,
		Origin: pics.Origin{Import: at, Source: q.Get("source"), Device: q.Get("device")},
		Seen:   q["seen"],
	}, r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	code := http.StatusOK
	if res.Result == "stored" {
		code = http.StatusCreated
	}
	writeJSON(w, code, res)
}

// readJSON decodes a request body; false means that the request is refused.
func (s *server) readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v)
	if err != nil {
		s.fail(w, r, fmt.Errorf("%w JSON: %w", pics.ErrInvalid, err))
	}
	return err == nil
}

// answer sends what a read returned, or its error.
func (s *server) answer(w http.ResponseWriter, r *http.Request, v any, err error) {
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// read serves what get returns.
func (s *server) read(get func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := get(r)
		s.answer(w, r, v, err)
	}
}

func (s *server) apiCaptures(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rating, err := ratingFilter(q.Get("rating"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, limitErr := strconv.Atoi(cmp.Or(q.Get("limit"), "200"))
	offset, offsetErr := strconv.Atoi(cmp.Or(q.Get("offset"), "0"))
	if limitErr != nil || offsetErr != nil || limit < 1 || limit > 1000 || offset < 0 {
		s.fail(w, r, fmt.Errorf("%w limit or offset", pics.ErrInvalid))
		return
	}
	v, err := s.app.Captures(r.Context(), pics.Query{
		Collection: q.Get("collection"), Tag: q.Get("tag"), Rating: rating, Limit: limit, Offset: offset,
	})
	s.answer(w, r, v, err)
}

func (s *server) apiRating(w http.ResponseWriter, r *http.Request) {
	var body struct{ Rating *string }
	if !s.readJSON(w, r, &body) {
		return
	}
	// A missing field must not clear the rating.
	if body.Rating == nil {
		s.fail(w, r, fmt.Errorf("%w JSON: no rating", pics.ErrInvalid))
		return
	}
	rating, err := pics.ParseRating(*body.Rating)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	day, key := splitCapture(r.PathValue("path"))
	c, err := s.app.SetRating(r.Context(), day, key, rating)
	s.apiSaved(w, r, c, err)
}

func (s *server) apiEditTags(w http.ResponseWriter, r *http.Request) {
	var body struct{ Add, Remove []string }
	if !s.readJSON(w, r, &body) {
		return
	}
	day, key := splitCapture(r.PathValue("path"))
	c, err := s.app.EditTags(r.Context(), day, key, body.Add, body.Remove)
	s.apiSaved(w, r, c, err)
}

// apiSaved answers a change with the saved capture, and a warning if only the index failed.
func (s *server) apiSaved(w http.ResponseWriter, r *http.Request, c pics.Capture, err error) {
	answer := map[string]any{"capture": c}
	if errors.Is(err, app.ErrIndex) {
		answer["warning"], err = err.Error(), nil
	}
	s.answer(w, r, answer, err)
}

func (s *server) apiPreview(w http.ResponseWriter, r *http.Request) {
	max, _ := strconv.Atoi(r.URL.Query().Get("max")) // 0 is refused
	b, err := s.app.Preview(r.Context(), r.PathValue("path"), max)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b) // fails only when the client is gone
}

// verify streams one JSON line per check and {"done":true} after a complete traversal.
func (s *server) verify(w http.ResponseWriter, r *http.Request) {
	enc := json.NewEncoder(w)
	started := false
	line := func(v any) error {
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson")
			started = true
		}
		if err := enc.Encode(v); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	err := s.app.Verify(r.Context(), r.URL.Query().Get("path"), func(c pics.Check) error { return line(c) })
	switch {
	case err == nil:
		line(map[string]bool{"done": true}) // fails only when the client is gone
	case !started:
		s.fail(w, r, err)
	}
	// Else the status is sent: the missing "done" tells the client that it failed.
}
