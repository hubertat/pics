package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
	"github.com/hubertat/pics/archive"
	"github.com/hubertat/pics/index"
)

const (
	libMeta  = "version = 1\nrole = \"library\"\n"
	collMeta = "version = 1\nrole = \"collection\"\ntitle = \"Trip\"\n"
	dayMeta  = "version = 1\nrole = \"day\"\n"
)

// thumbBytes is what jpegWithThumb carries as its EXIF thumbnail.
const thumbBytes = "\xff\xd8thumb\xff\xd9"

// jpegWithThumb is a JPEG whose EXIF has orientation 6 and a thumbnail.
func jpegWithThumb() string {
	le := binary.LittleEndian
	tiff := []byte("II*\x00\x08\x00\x00\x00")
	entry := func(tag, typ uint16, value uint32) {
		tiff = le.AppendUint16(le.AppendUint16(tiff, tag), typ)
		tiff = le.AppendUint32(le.AppendUint32(tiff, 1), value)
	}
	tiff = le.AppendUint16(tiff, 1) // IFD0 at 8
	entry(0x0112, 3, 6)
	tiff = le.AppendUint32(tiff, 26)
	tiff = le.AppendUint16(tiff, 2) // IFD1 at 26
	entry(0x0201, 4, 56)
	entry(0x0202, 4, uint32(len(thumbBytes)))
	tiff = append(le.AppendUint32(tiff, 0), thumbBytes...)
	app1 := "Exif\x00\x00" + string(tiff)
	return "\xff\xd8\xff\xe1" + string(binary.BigEndian.AppendUint16(nil, uint16(len(app1)+2))) + app1 + "\xff\xd9"
}

func oneDay() map[string]string {
	return map[string]string{
		"trip/.pics":     collMeta,
		"trip/101/.pics": dayMeta,
		"trip/101/a.JPG": jpegWithThumb(),
		"trip/101/a.ARW": "raw",
		"trip/101/b.JPG": "plain",
		"trip/101/c.NEF": "raw only",
		"trip/101/x.htm": "<script>alert(1)</script>",
	}
}

// failingIndex is a real index whose day updates fail.
type failingIndex struct{ app.Index }

func (failingIndex) PutDay(context.Context, pics.Collection, pics.Day) error {
	return errors.New("index is broken")
}

// newServer makes a library with files, builds its index and returns the handler.
func newServer(t *testing.T, files map[string]string, wrap ...func(app.Index) app.Index) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{".pics": libMeta}
	maps.Copy(all, files)
	for name, data := range all {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := archive.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lib.Close() })
	sqlite, err := index.Open(filepath.Join(t.TempDir(), "index"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlite.Close() })
	var ix app.Index = sqlite
	for _, w := range wrap {
		ix = w(ix)
	}
	a := app.New(lib, ix)
	if err := a.EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	h, err := Handler(a, "127.0.0.1:8787")
	if err != nil {
		t.Fatal(err)
	}
	return h, dir
}

// do sends a request to localhost; headers are name and value pairs.
func do(h http.Handler, method, target string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8787"+target, body)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func post(h http.Handler, target string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	return do(h, "POST", target, strings.NewReader(form.Encode()),
		append(headers, "Content-Type", "application/x-www-form-urlencoded", "HX-Request", "true")...)
}

func digest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// put uploads data; sum is the announced digest.
func put(h http.Handler, path, data, sum string, seen ...string) *httptest.ResponseRecorder {
	q := url.Values{"sha256": {sum}, "import": {"2026-10-31T18:04:05Z"}, "source": {"DCIM/101"}, "seen": seen}
	return do(h, "PUT", "/api/v1/files/"+path+"?"+q.Encode(), strings.NewReader(data), "Content-Length", fmt.Sprint(len(data)))
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantAll(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("no %q in:\n%s", p, body)
		}
	}
}

func TestAPIStatus(t *testing.T) {
	files := oneDay()
	files["trip/bad/.pics"] = dayMeta
	files["trip/bad/SHA256SUMS"] = "nonsense\n"
	files["trip/odd/leftover.txt"] = "a directory without .pics that is not empty"
	files["trip/broken/.pics"] = "version = 7\n"
	h, _ := newServer(t, files)

	day := func(name string) string { return `{"collection":"trip","name":"` + name + `"}` }
	for _, c := range []struct {
		name, method, target, body string
		want                       int
	}{
		{"inventory", "GET", "/api/v1/inventory", "", 200},
		{"day created", "POST", "/api/v1/days", day("102"), 201},
		{"day existed", "POST", "/api/v1/days", day("102"), 200},
		{"day bad JSON", "POST", "/api/v1/days", "{", 400},
		{"day bad name", "POST", "/api/v1/days", day(".."), 400},
		{"day conflict", "POST", "/api/v1/days", day("odd"), 409},
		{"day malformed", "POST", "/api/v1/days", day("broken"), 500},
		{"verify", "POST", "/api/v1/verify?path=trip", "", 200},
		{"verify bad path", "POST", "/api/v1/verify?path=a//b", "", 400},
		{"verify no path", "POST", "/api/v1/verify?path=nothing", "", 404},
		{"another version", "GET", "/api/v2/inventory", "", 404},
	} {
		w := do(h, c.method, c.target, strings.NewReader(c.body))
		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
		if c.want >= 400 && c.name != "another version" {
			wantAll(t, w.Body.String(), `{"error":"`)
		}
	}

	for _, c := range []struct {
		name, path, data, sum string
		want                  int
		body                  string
	}{
		{"stored", "trip/101/new.MP4", "video", digest("video"), 201, `{"result":"stored"}`},
		{"present", "trip/101/new.MP4", "video", digest("video"), 200, `{"result":"present"}`},
		{"recorded", "trip/101/b.JPG", "plain", digest("plain"), 200, `{"result":"recorded"}`},
		{"bad digest", "trip/101/y.MP4", "y", "abc", 400, "error"},
		{"no day", "trip/999/y.MP4", "y", digest("y"), 404, "error"},
		{"conflict", "trip/101/new.MP4", "other", digest("other"), 409, "error"},
		{"mismatch", "trip/101/y.MP4", "y", digest("z"), 422, "error"},
		{"malformed", "trip/bad/y.MP4", "y", digest("y"), 500, "error"},
	} {
		var seen []string
		if c.name == "present" || c.name == "recorded" {
			seen = []string{filepath.Base(c.path)}
		}
		w := put(h, c.path, c.data, c.sum, seen...)
		if w.Code != c.want || !strings.Contains(w.Body.String(), c.body) {
			t.Errorf("%s: %d %s, want %d with %s", c.name, w.Code, w.Body, c.want, c.body)
		}
	}

	// Chunked, or with no length at all.
	if w := do(h, "PUT", "/api/v1/files/trip/101/y.MP4?sha256="+digest("y"), strings.NewReader("y")); w.Code != 411 {
		t.Errorf("no Content-Length: %d", w.Code)
	}
}

func TestAPIInventoryError(t *testing.T) {
	h, dir := newServer(t, oneDay())
	locked := filepath.Join(dir, "trip/101")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if w := do(h, "GET", "/api/v1/inventory", nil); w.Code != 500 {
		t.Errorf("status %d: %s", w.Code, w.Body)
	}
}

func TestBrowseStatus(t *testing.T) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 80, 60)), nil); err != nil {
		t.Fatal(err)
	}
	files := oneDay()
	files["trip/101/p.JPG"] = b.String()
	files["trip/101/d.ARW"], files["trip/101/d.DNG"] = "raw", "raw" // a capture problem
	files["trip/102/.pics"], files["trip/102/a.JPG"] = "version = 2\n", "a"
	h, dir := newServer(t, files)
	meta := read(t, filepath.Join(dir, "trip/101/.pics"))
	for _, tc := range []struct {
		method, target, body string
		status               int
	}{
		{"GET", "collections", "", 200},
		{"GET", "tags", "", 200},
		{"GET", "days?collection=trip", "", 200},
		{"GET", "days/trip/101", "", 200},
		{"GET", "days/trip/999", "", 404},
		{"GET", "days/a%2F..%2Fb", "", 400},
		{"GET", "captures?rating=none&limit=1000&offset=1", "", 200},
		{"GET", "captures?rating=3", "", 400},
		{"GET", "captures?limit=0", "", 400},
		{"GET", "captures?limit=1001", "", 400},
		{"GET", "captures?offset=-1", "", 400},
		{"PUT", "rating/trip/101/a", `{}`, 400},
		{"PUT", "rating/trip/101/a", `{"rating":null}`, 400},
		{"PUT", "rating/trip/101/a", `{"rating":"3"}`, 400},
		{"PUT", "rating/trip/101/a", `rating=2`, 400},
		{"PUT", "rating/trip/101/a", `{"rating":"2"` + strings.Repeat(" ", 1<<20) + `}`, 400},
		{"PUT", "rating/trip/101/none", `{"rating":"2"}`, 404},
		{"PUT", "rating/trip/101/d", `{"rating":"2"}`, 409},
		{"PUT", "rating/trip/102/a", `{"rating":"2"}`, 500},
		{"POST", "tags/trip/101/a", `{"add":["a,b"]}`, 400},
		{"POST", "tags/trip/101/none", `{"add":["forest"]}`, 404},
		{"GET", "preview/trip/101/p.JPG?max=63", "", 400},
		{"GET", "preview/trip/101/p.JPG?max=4097", "", 400},
		{"GET", "preview/trip/101/p.JPG", "", 400},
		{"GET", "preview/trip/101/none.JPG?max=480", "", 404},
		{"GET", "preview/trip/101/c.NEF?max=480", "", 404},
	} {
		w := do(h, tc.method, "/api/v1/"+tc.target, strings.NewReader(tc.body))
		if w.Code != tc.status || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %s %.30s: status %d, want %d: %.200s", tc.method, tc.target, tc.body, w.Code, tc.status, w.Body)
		}
	}
	if got := read(t, filepath.Join(dir, "trip/101/.pics")); got != meta {
		t.Errorf("a refused change wrote .pics:\n%s", got)
	}
	w := do(h, "GET", "/api/v1/preview/trip/101/p.JPG?max=480", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Cache-Control") != "no-store" || w.Body.String() != b.String() {
		t.Errorf("preview: %d %v", w.Code, w.Header())
	}
	if w := do(h, "PUT", "/api/v1/rating/trip/101/a", strings.NewReader(`{"rating":"2"}`), "Sec-Fetch-Site", "cross-site"); w.Code != 403 {
		t.Errorf("cross-site rating: %d", w.Code)
	}
	if w := do(h, "PUT", "/api/v1/rating/trip/101/a", strings.NewReader(`{"rating":"2"}`)); w.Code != 200 || !strings.Contains(w.Body.String(), `"rating":"2"`) {
		t.Errorf("rating: %d %s", w.Code, w.Body)
	}
}

func TestLockTimeoutStatus(t *testing.T) {
	h, dir := newServer(t, oneDay())
	f, err := os.OpenFile(filepath.Join(dir, ".pics-lock"), os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "POST", "/api/v1/days", strings.NewReader(`{"collection":"trip","name":"102"}`)); w.Code != 503 {
		t.Errorf("status %d: %s", w.Code, w.Body)
	}
}

func TestDiskFullStatus(t *testing.T) {
	err := &os.PathError{Op: "write", Path: "f", Err: syscall.ENOSPC}
	if got := status(err); got != 507 {
		t.Errorf("status %d", got)
	}
}

func TestVerifyStream(t *testing.T) {
	files := oneDay()
	files["trip/101/SHA256SUMS"] = digest("plain") + "  b.JPG\n"
	h, _ := newServer(t, files)
	w := do(h, "POST", "/api/v1/verify?path=trip", nil)
	if got := w.Header().Get("Content-Type"); got != "application/x-ndjson" {
		t.Errorf("Content-Type %q", got)
	}
	wantAll(t, w.Body.String(), `{"path":"trip/101/b.JPG","status":"ok"}`+"\n", `"status":"unrecorded"`)
	if !strings.HasSuffix(w.Body.String(), `{"done":true}`+"\n") {
		t.Errorf("no done at the end: %s", w.Body)
	}
}

func TestVerifyIncomplete(t *testing.T) {
	h, dir := newServer(t, oneDay())
	unlisted := filepath.Join(dir, "trip/101/sub")
	if err := os.Mkdir(unlisted, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(unlisted, 0o755)

	body := do(h, "POST", "/api/v1/verify?path=trip", nil).Body.String()
	wantAll(t, body, "trip/101/b.JPG", `"path":"trip/101/sub","status":"unreadable"`)
	if strings.Contains(body, `"done"`) {
		t.Errorf("done after a failed traversal: %s", body)
	}

	srv := httptest.NewServer(h)
	defer srv.Close()
	var checks int
	err := app.NewClient(srv.URL, srv.Client()).Verify(context.Background(), "trip", func(pics.Check) error {
		checks++
		return nil
	})
	if err == nil || checks == 0 {
		t.Errorf("client: %d findings, error %v", checks, err)
	}
}

func TestEmptyUpload(t *testing.T) {
	h, dir := newServer(t, oneDay())
	if w := put(h, "trip/101/empty.MP4", "", digest("")); w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := read(t, filepath.Join(dir, "trip/101/empty.MP4")); got != "" {
		t.Errorf("content %q", got)
	}
	wantAll(t, read(t, filepath.Join(dir, "trip/101/SHA256SUMS")), digest("")+"  empty.MP4\n")
}

func TestEncodedPath(t *testing.T) {
	h, _ := newServer(t, oneDay())
	if w := put(h, "a%2F..%2Fb", "x", digest("x")); w.Code != 400 {
		t.Errorf("PUT: %d %s", w.Code, w.Body)
	}
	for _, target := range []string{"/file/a%2F..%2Fb", "/thumb/a%2F..%2Fb", "/day/a%2F..%2Fb", "/collection/a%2F..%2Fb"} {
		if w := do(h, "GET", target, nil); w.Code != 400 {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
}

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.ErrUnexpectedEOF
}

func TestConflictBeforeBody(t *testing.T) {
	h, _ := newServer(t, oneDay())
	q := "?sha256=" + digest("other") + "&import=2026-10-31T18:04:05Z&source=DCIM"
	// b.JPG is archived with other content; new.RAF would join it without having seen it.
	for _, name := range []string{"b.JPG", "b.RAF"} {
		w := do(h, "PUT", "/api/v1/files/trip/101/"+name+q, unread{t}, "Content-Length", "5")
		if w.Code != 409 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestHost(t *testing.T) {
	for _, c := range []struct {
		listen, host string
		want         bool
	}{
		{"127.0.0.1:8787", "localhost:8787", true},
		{"127.0.0.1:8787", "LocalHost", true},
		{"127.0.0.1:8787", "127.0.0.1:1234", true},
		{"127.0.0.1:8787", "127.8.9.1", true},
		{"127.0.0.1:8787", "[::1]:8787", true},
		{"127.0.0.1:8787", "[::1]", true},
		{"127.0.0.1:8787", "192.168.1.5:8787", false},
		{"127.0.0.1:8787", "evil.example:8787", false},
		{"192.168.1.5:8787", "192.168.1.5:8787", true},
		{"192.168.1.5:8787", "localhost", true},
		{"192.168.1.5:8787", "192.168.1.6", false},
		{"nas.local:8787", "nas.local:8787", true},
		{"nas.local:8787", "other.local", false},
		{"0.0.0.0:8787", "192.168.1.6:8787", true},
		{"[::]:8787", "[fd00::2]:8787", true},
		{":8787", "10.0.0.2", true},
		{":8787", "evil.example", false},
		{"0.0.0.0:8787", "127.0.0.1.evil.example", false},
	} {
		h, err := Handler(nil, c.listen)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+c.host+"/static/app.css", nil))
		want := 200
		if !c.want {
			want = 403
		}
		if w.Code != want {
			t.Errorf("listen %s, Host %s: %d, want %d", c.listen, c.host, w.Code, want)
		}
	}
}

func TestCrossOrigin(t *testing.T) {
	h, dir := newServer(t, oneDay())
	form := url.Values{"rating": {"1"}}
	for _, c := range []struct {
		name    string
		headers []string
		want    int
	}{
		{"cross-site", []string{"Sec-Fetch-Site", "cross-site"}, 403},
		{"same-site", []string{"Sec-Fetch-Site", "same-site"}, 403},
		{"foreign Origin", []string{"Origin", "http://evil.example"}, 403},
		{"same origin", []string{"Sec-Fetch-Site", "same-origin"}, 200},
		{"own Origin", []string{"Origin", "http://localhost:8787"}, 200},
		{"no browser headers", nil, 200},
	} {
		w := post(h, "/rating/trip/101/b", form, c.headers...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
		saved := strings.Contains(read(t, filepath.Join(dir, "trip/101/.pics")), "b = 1")
		if saved != (c.want == 200) {
			t.Errorf("%s: saved %v", c.name, saved)
		}
		post(h, "/rating/trip/101/b", url.Values{"rating": {""}})
	}
	if w := do(h, "POST", "/api/v1/verify", nil, "Sec-Fetch-Site", "cross-site"); w.Code != 403 {
		t.Errorf("API: %d", w.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newServer(t, oneDay())
	for _, target := range []string{"/", "/static/app.js", "/api/v1/inventory", "/file/trip/101/a.JPG", "/nothing", "/day/none"} {
		w := do(h, "GET", target, nil)
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Security-Policy") != "default-src 'self'" {
			t.Errorf("%s: %v", target, w.Header())
		}
	}
}

func TestFiles(t *testing.T) {
	files := oneDay()
	files["trip/101/zdj ó.ARW"] = "raw"
	h, _ := newServer(t, files)

	w := do(h, "GET", "/file/trip/101/x.htm", nil)
	if got := w.Header().Get("Content-Disposition"); got != "attachment; filename=x.htm" || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("HTML file: %v", w.Header())
	}
	w = do(h, "GET", "/file/trip/101/zdj%20%C3%B3.ARW", nil)
	if got := w.Header().Get("Content-Disposition"); got != "attachment; filename*=utf-8''zdj%20%C3%B3.ARW" {
		t.Errorf("RAW: %q", got)
	}
	w = do(h, "GET", "/file/trip/101/b.JPG", nil, "Range", "bytes=1-3")
	if w.Code != 206 || w.Body.String() != "lai" || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("JPEG range: %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := do(h, "GET", "/file/trip/101/.pics", nil); w.Code != 400 {
		t.Errorf("metadata: %d", w.Code)
	}
	w = do(h, "GET", "/thumb/trip/101/a.JPG", nil)
	if w.Code != 200 || w.Body.String() != thumbBytes {
		t.Errorf("thumbnail: %d %q", w.Code, w.Body)
	}
	w = do(h, "GET", "/thumb/trip/101/b.JPG", nil)
	if w.Code != 302 || w.Header().Get("Location") != "/file/trip/101/b.JPG" {
		t.Errorf("no thumbnail: %d %v", w.Code, w.Header())
	}
}

func TestSaveReturnsControls(t *testing.T) {
	h, dir := newServer(t, oneDay())
	meta := filepath.Join(dir, "trip/101/.pics")

	w := post(h, "/rating/trip/101/a", url.Values{"rating": {"2"}})
	wantAll(t, w.Body.String(), `id="controls-r2" aria-pressed="true"`, `id="controls-rx" aria-pressed="false" aria-label="clear rating"`)
	wantAll(t, read(t, meta), "a = 2")
	// The add form is not replaced, so what is typed into it survives a save.
	if strings.Contains(w.Body.String(), "<html") || strings.Contains(w.Body.String(), `name="add"`) {
		t.Error("more than the fragment")
	}

	// Rating 0 is not unrated.
	w = post(h, "/rating/trip/101/a", url.Values{"rating": {"0"}})
	wantAll(t, w.Body.String(), `id="controls-r0" aria-pressed="true"`, `id="controls-rx" aria-pressed="false"`)
	w = post(h, "/rating/trip/101/a", url.Values{"rating": {""}})
	wantAll(t, w.Body.String(), `id="controls-r0" aria-pressed="false"`, `id="controls-rx" aria-pressed="true" title="x: clear rating">unrated</button>`)
	if strings.Contains(read(t, meta), "a =") {
		t.Errorf("not cleared: %s", read(t, meta))
	}

	// From a grid the answer is the short form, for the element that was targeted.
	w = post(h, "/rating/trip/101/a", url.Values{"rating": {"1"}}, "HX-Target", "div#c7")
	wantAll(t, w.Body.String(), `hx-target="#c7"`, `id="c7-r1" aria-pressed="true"`)
	if strings.Contains(w.Body.String(), `name="remove"`) {
		t.Error("tag editor in a tile")
	}

	w = post(h, "/tags/trip/101/a", url.Values{"add": {" forest "}})
	wantAll(t, w.Body.String(), `name="remove" value="forest"`,
		`<hx-partial hx-target="#tags"><option value="forest">`)
	wantAll(t, read(t, meta), `"forest"`)
	w = post(h, "/tags/trip/101/a", url.Values{"remove": {"forest"}})
	wantAll(t, w.Body.String(), "No tags.")
	if strings.Contains(read(t, meta), "forest") {
		t.Errorf("not removed: %s", read(t, meta))
	}
}

func TestSaveForms(t *testing.T) {
	files := oneDay()
	files["trip/101/.pics"] = dayMeta + "[tags]\na = [\"forest\"]\n"
	h, _ := newServer(t, files)
	form := regexp.MustCompile(`<form[^>]* hx-post="[^>]*>`)
	for _, c := range []struct {
		target, id string
		forms      int
	}{
		{"/capture/trip/101/a", "controls", 3}, // rating, remove a tag, add a tag
		{"/day/trip/101", "c0", 1},
	} {
		got := form.FindAllString(do(h, "GET", c.target, nil).Body.String(), -1)
		if len(got) < c.forms {
			t.Fatalf("%s: forms %q", c.target, got)
		}
		for _, f := range got[:c.forms] {
			wantAll(t, f, `hx-target="#`+c.id+`"`, `hx-sync="#`+c.id+`:queue all"`, `hx-config="keepalive:true"`)
		}
	}
}

func TestFailedSave(t *testing.T) {
	files := oneDay()
	files["trip/101/b.JPEG"] = "a second JPEG"
	h, dir := newServer(t, files)
	for _, c := range []struct {
		name, target string
		form         url.Values
		want         int
	}{
		{"capture with a problem", "/rating/trip/101/b", url.Values{"rating": {"1"}}, 409},
		{"no such capture", "/rating/trip/101/zz", url.Values{"rating": {"1"}}, 404},
		{"rating 3", "/rating/trip/101/a", url.Values{"rating": {"3"}}, 400},
		{"no rating field", "/rating/trip/101/a", url.Values{}, 400},
		{"tag with comma", "/tags/trip/101/a", url.Values{"add": {"a,b"}}, 400},
		{"no tag field", "/tags/trip/101/a", url.Values{}, 400},
	} {
		w := post(h, c.target, c.form)
		if w.Code != c.want || w.Header().Get("HX-Retarget") != "#message" || w.Header().Get("HX-Reswap") != "beforeend" {
			t.Errorf("%s: %d %v", c.name, w.Code, w.Header())
		}
		// The line names the capture, so that app.js can keep one for each.
		name := strings.SplitN(c.target, "/", 3)[2]
		wantAll(t, w.Body.String(), `<p data-for="`+name+`">`+name+": Not saved: ", `aria-label="dismiss"`)
	}
	if got := read(t, filepath.Join(dir, "trip/101/.pics")); got != dayMeta {
		t.Errorf(".pics changed: %s", got)
	}
}

func TestIndexFailureShowsSavedValue(t *testing.T) {
	h, dir := newServer(t, oneDay(), func(ix app.Index) app.Index { return failingIndex{ix} })
	for _, w := range []*httptest.ResponseRecorder{
		post(h, "/rating/trip/101/a", url.Values{"rating": {"2"}}),
		post(h, "/tags/trip/101/a", url.Values{"add": {"forest"}}),
	} {
		if w.Code != 200 || w.Header().Get("HX-Retarget") != "" {
			t.Errorf("%d %v", w.Code, w.Header())
		}
		wantAll(t, w.Body.String(), `-r2" aria-pressed="true"`,
			`<hx-partial hx-target="#message" hx-swap="beforeend"><p data-for="trip/101/a">trip/101/a: saved, index not updated`)
	}
	wantAll(t, read(t, filepath.Join(dir, "trip/101/.pics")), "a = 2", "forest")

	w := do(h, "POST", "/api/v1/days", strings.NewReader(`{"collection":"trip","name":"102"}`))
	if w.Code != 201 {
		t.Errorf("day: %d %s", w.Code, w.Body)
	}
	wantAll(t, w.Body.String(), `"warning":"saved, index not updated`)
}

// app gives a zero capture with ErrIndex when it saved and could not read the result.
func TestSavedButNotReadBack(t *testing.T) {
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	s := &server{pages: pages}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/rating/trip/101/a", nil)
	s.saved(w, r, "trip/101", pics.Capture{}, nil, fmt.Errorf("%w: unreadable", app.ErrIndex))
	if w.Code != 200 || w.Header().Get("HX-Retarget") != "#message" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	wantAll(t, w.Body.String(), "trip/101/a: Saved, but could not be read back; reload")
	if strings.Contains(w.Body.String(), "unrated") || strings.Contains(w.Body.String(), "<button name=") {
		t.Errorf("controls of an unknown capture: %s", w.Body)
	}
}

func TestEscaping(t *testing.T) {
	files := oneDay()
	files["trip/.pics"] = collMeta[:strings.Index(collMeta, "title")] + "title = \"<i>Trip</i>\"\n"
	files["trip/101/.pics"] = dayMeta + "title = \"<script>x()</script>\"\n[tags]\na = [\"\\\"><b>\"]\n"
	h, _ := newServer(t, files)
	for _, target := range []string{"/", "/collection/trip", "/day/trip/101", "/capture/trip/101/a", "/find"} {
		body := do(h, "GET", target, nil).Body.String()
		for _, raw := range []string{"<i>", "<script>x", "<b>"} {
			if strings.Contains(body, raw) {
				t.Errorf("%s: unescaped %q", target, raw)
			}
		}
		if !strings.Contains(body, "&lt;") {
			t.Errorf("%s: shows no title or tag", target)
		}
	}
}

// Every link of every page is on this server and leads somewhere, also for names
// with characters that mean something in a URL.
func TestLinks(t *testing.T) {
	files := oneDay()
	files["2026/łąka #1/.pics"] = collMeta
	files["2026/łąka #1/10 ?%/.pics"] = dayMeta + "[tags]\n\"z#?%\" = [\"a&b c\"]\n"
	files["2026/łąka #1/10 ?%/z#?%.JPG"] = jpegWithThumb()
	files["2026/łąka #1/10 ?%/z#?%.MP4"] = "v"
	h, _ := newServer(t, files)

	attribute := regexp.MustCompile(` (?:href|src|action|hx-post)="([^"]*)"`)
	seen := map[string]bool{"/": true}
	queue := []string{"/"}
	for len(queue) > 0 {
		target := queue[0]
		queue = queue[1:]
		w := do(h, "GET", target, nil)
		if w.Code != 200 && w.Code != 302 {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			continue
		}
		for _, m := range attribute.FindAllStringSubmatch(w.Body.String(), -1) {
			u, err := url.Parse(strings.ReplaceAll(m[1], "&amp;", "&"))
			if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(u.Path, "/") {
				t.Errorf("%s: link %q", target, m[1])
				continue
			}
			u.Fragment, u.RawFragment = "", ""
			next := u.String()
			post := strings.HasPrefix(next, "/rating/") || strings.HasPrefix(next, "/tags/")
			if !seen[next] && !post {
				queue = append(queue, next)
			}
			seen[next] = true
		}
	}
	for _, want := range []string{
		"/static/htmx.min.js", "/static/app.js", "/static/app.css",
		"/capture/2026/%C5%82%C4%85ka%20%231/10%20%3F%25/z%23%3F%25",
		"/thumb/2026/%C5%82%C4%85ka%20%231/10%20%3F%25/z%23%3F%25.JPG",
		"/file/2026/%C5%82%C4%85ka%20%231/10%20%3F%25/z%23%3F%25.MP4",
		"/find?tag=a%26b%20c",
	} {
		if !seen[want] {
			t.Errorf("no link to %s", want)
		}
	}
	wantAll(t, do(h, "GET", "/capture/2026/%C5%82%C4%85ka%20%231/10%20%3F%25/z%23%3F%25", nil).Body.String(),
		`href="/day/2026/%C5%82%C4%85ka%20%231/10%20%3F%25#k-z%23%3F%25" rel="up"`)
	w := post(h, "/rating/2026/%C5%82%C4%85ka%20%231/10%20%3F%25/z%23%3F%25", url.Values{"rating": {"1"}})
	if w.Code != 200 {
		t.Errorf("rate: %d %s", w.Code, w.Body)
	}
}

func TestDayPage(t *testing.T) {
	files := oneDay()
	files["trip/101/.pics"] = dayMeta + "[ratings]\na = 0\nb = 2\n[tags]\nb = [\"forest\"]\n"
	h, _ := newServer(t, files)
	keys := func(target string) string {
		var got []string
		for _, m := range regexp.MustCompile(`id="k-([^"]*)"`).FindAllStringSubmatch(do(h, "GET", target, nil).Body.String(), -1) {
			got = append(got, m[1])
		}
		return strings.Join(got, " ")
	}
	for query, want := range map[string]string{
		"": "a b c", "?rating=0": "a", "?rating=none": "c", "?rating=2&tag=forest": "b", "?tag=none": "",
	} {
		if got := keys("/day/trip/101" + query); got != want {
			t.Errorf("day %q: %q, want %q", query, got, want)
		}
		if query != "?tag=none" {
			if got := keys("/find" + query); got != want {
				t.Errorf("find %q: %q, want %q", query, got, want)
			}
		}
	}
	body := do(h, "GET", "/day/trip/101", nil).Body.String()
	wantAll(t, body,
		`src="/thumb/trip/101/a.JPG" alt="" loading="lazy" class="o6"`,
		`<span class="noimg">NEF<br>no preview</span>`,
		"<li>forest</li>", `id="c0-r0" aria-pressed="true"`, ">unrated</button>", ">x.htm</a>", ">Trip</a>")
	if strings.Contains(body, `class="rating`) {
		t.Error("a badge beside the buttons")
	}
	wantAll(t, do(h, "GET", "/day/trip/101?tag=none", nil).Body.String(), "No captures match")
	if w := do(h, "GET", "/day/trip/101?rating=5", nil); w.Code != 400 {
		t.Errorf("rating=5: %d", w.Code)
	}
}

func TestCapturePage(t *testing.T) {
	h, _ := newServer(t, oneDay())
	body := do(h, "GET", "/capture/trip/101/b", nil).Body.String()
	wantAll(t, body,
		`<img src="/file/trip/101/b.JPG"`,
		`href="/capture/trip/101/a" rel="prev"`, `href="/capture/trip/101/c" rel="next"`,
		`href="/day/trip/101#k-b" rel="up"`, "no recorded digest")
	wantAll(t, do(h, "GET", "/capture/trip/101/c", nil).Body.String(), "no preview")
	if w := do(h, "GET", "/capture/trip/101/zz", nil); w.Code != 404 {
		t.Errorf("unknown capture: %d", w.Code)
	}
}

func TestReadOnlyBadge(t *testing.T) {
	files := oneDay()
	files["trip/101/.pics"] = dayMeta + "[ratings]\na = 0\n"
	files["trip/101/SHA256SUMS"] = "nonsense\n"
	h, _ := newServer(t, files)
	body := do(h, "GET", "/day/trip/101", nil).Body.String()
	wantAll(t, body, `<p class="rating">rating 0</p>`, `<p class="rating none">unrated</p>`)
	if strings.Contains(body, `name="rating" value=`) {
		t.Error("rating buttons on a read-only day")
	}
}

// Capture links, previous, next and the way back keep the filter of the grid. Previous
// and next go from the place of the open capture, also when it no longer matches.
func TestFilteredWalk(t *testing.T) {
	files := oneDay()
	files["trip/101/d.JPG"] = "d"
	files["trip/101/.pics"] = dayMeta + "[ratings]\nb = 1\n[tags]\na = [\"x y\"]\nc = [\"x y\"]\n"
	h, _ := newServer(t, files)
	get := func(target string) string { return do(h, "GET", target, nil).Body.String() }

	wantAll(t, get("/day/trip/101?rating=none"), `href="/capture/trip/101/a?rating=none"`)
	wantAll(t, get("/find?tag=x+y"), `href="/capture/trip/101/a?tag=x&#43;y"`)
	// b is rated, as after rating it on its page under ?rating=none.
	wantAll(t, get("/capture/trip/101/b?rating=none"),
		`href="/capture/trip/101/a?rating=none" rel="prev"`, `href="/capture/trip/101/c?rating=none" rel="next"`,
		`href="/day/trip/101?rating=none#k-b" rel="up"`)
	// c has no JPEG to fetch ahead.
	if body := get("/capture/trip/101/b?rating=none"); strings.Contains(body, "prefetch") {
		t.Error("prefetch without a JPEG")
	}
	body := get("/capture/trip/101/c?rating=none")
	wantAll(t, body, `href="/capture/trip/101/d?rating=none" rel="next"`, `<link rel="prefetch" href="/file/trip/101/d.JPG">`)
	wantAll(t, get("/capture/trip/101/a?tag=x+y"), `href="/capture/trip/101/c?tag=x&#43;y" rel="next"`,
		`href="/day/trip/101?tag=x&#43;y#k-a" rel="up"`)
	if w := do(h, "GET", "/capture/trip/101/a?rating=5", nil); w.Code != 400 {
		t.Errorf("rating=5: %d", w.Code)
	}
}

func TestFindPages(t *testing.T) {
	files := map[string]string{"trip/.pics": collMeta, "trip/101/.pics": dayMeta}
	for i := range perPage + 1 {
		files[fmt.Sprintf("trip/101/p%03d.JPG", i)] = ""
	}
	h, _ := newServer(t, files)
	first := do(h, "GET", "/find?collection=trip", nil).Body.String()
	wantAll(t, first, `id="k-p199"`, `href="/find?collection=trip&amp;page=2" rel="next"`)
	if strings.Contains(first, `id="k-p200"`) {
		t.Error("more than 200 on a page")
	}
	second := do(h, "GET", "/find?collection=trip&page=2", nil).Body.String()
	wantAll(t, second, `id="k-p200"`, `rel="prev"`)
	if strings.Contains(second, `rel="next"`) || strings.Contains(second, `id="k-p199"`) {
		t.Error("wrong second page")
	}
}

func TestEmptyLibrary(t *testing.T) {
	h, _ := newServer(t, nil)
	wantAll(t, do(h, "GET", "/", nil).Body.String(), "No collections yet", "pics import", "No tags yet")
	wantAll(t, do(h, "GET", "/find", nil).Body.String(), "Nothing found")
}

// htmx.min.js is the file of plan section 4.
func TestVendoredHtmx(t *testing.T) {
	h, err := Handler(nil, "127.0.0.1:8787")
	if err != nil {
		t.Fatal(err)
	}
	body := do(h, "GET", "/static/htmx.min.js", nil).Body.Bytes()
	const want = "fd25ba3fe5e44768756f23862a6daa4f928192199a121e825e882e719bc8aabd"
	if got := digest(string(body)); got != want {
		t.Errorf("htmx.min.js: %d bytes, %s", len(body), got)
	}
}
