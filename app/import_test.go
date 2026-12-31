package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hubertat/pics"
)

func sum(s string) pics.Digest {
	h := sha256.Sum256([]byte(s))
	return pics.Digest(hex.EncodeToString(h[:]))
}

// writeCard makes a card directory with the given files.
func writeCard(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// plan scans dir, compares it for collection "c" and selects everything.
func plan(t *testing.T, dir string, inv Inventory) (*Card, *Plan) {
	t.Helper()
	card, err := ScanCard(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Compare(context.Background(), card, inv, "c", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Select(nil, false); err != nil {
		t.Fatal(err)
	}
	return card, p
}

// fileAt finds a file of the plan by its path on the card.
func fileAt(t *testing.T, p *Plan, source string) PlanFile {
	t.Helper()
	for _, g := range p.groups() {
		for _, f := range g.files {
			if f.Source == source {
				return *f
			}
		}
	}
	t.Fatalf("%s is not in the plan", source)
	return PlanFile{}
}

func captureAt(t *testing.T, p *Plan, key string) PlanCapture {
	t.Helper()
	for _, g := range p.groups() {
		if g.capture != nil && g.capture.Key == key {
			return *g.capture
		}
	}
	t.Fatalf("no capture %s", key)
	return PlanCapture{}
}

// fakeTarget is an archive in memory.
type fakeTarget struct {
	files      map[string]string // content by path
	unrecorded map[string]bool
	calls      []string
	uploads    []Upload
	fail       map[string]error // by the last element of the day or file path
	before     func(name string)
}

func newTarget(files map[string]string) *fakeTarget {
	if files == nil {
		files = map[string]string{}
	}
	return &fakeTarget{files: files, unrecorded: map[string]bool{}, fail: map[string]error{}}
}

func (t *fakeTarget) Inventory(context.Context) (Inventory, error) {
	var inv Inventory
	days := map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(t.files)) {
		e := pics.Entry{Path: p, Size: int64(len(t.files[p])), Digest: sum(t.files[p])}
		if t.unrecorded[p] {
			e.Digest = ""
		}
		inv.Files = append(inv.Files, e)
		if !days[path.Dir(p)] {
			days[path.Dir(p)] = true
			inv.Days = append(inv.Days, pics.DayState{Path: path.Dir(p)})
		}
	}
	return inv, nil
}

func (t *fakeTarget) EnsureDay(_ context.Context, d pics.DaySpec) (bool, error) {
	t.calls = append(t.calls, "day "+d.Name)
	return true, t.fail[d.Name]
}

func (t *fakeTarget) Put(_ context.Context, u Upload, body io.Reader) (PutResult, error) {
	name := path.Base(u.Path)
	t.calls = append(t.calls, "put "+name+" "+strings.Join(u.Seen, ","))
	t.uploads = append(t.uploads, u)
	if t.before != nil {
		t.before(name)
	}
	if err := t.fail[name]; err != nil {
		return PutResult{}, err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return PutResult{}, fmt.Errorf("put %s: %w", u.Path, err)
	}
	if int64(len(data)) != u.Size || sum(string(data)) != u.Digest {
		return PutResult{}, pics.ErrMismatch
	}
	old, ok := t.files[u.Path]
	switch {
	case !ok:
		t.files[u.Path] = string(data)
		return PutResult{Result: "stored"}, nil
	case old != string(data):
		return PutResult{}, pics.ErrConflict
	case t.unrecorded[u.Path]:
		delete(t.unrecorded, u.Path)
		return PutResult{Result: "recorded"}, nil
	}
	return PutResult{Result: "present"}, nil
}

// transfer plans dir against the target and runs the import.
func transfer(t *testing.T, dir string, target *fakeTarget) *Plan {
	t.Helper()
	inv, _ := target.Inventory(context.Background())
	card, p := plan(t, dir, inv)
	if err := Transfer(context.Background(), card, target, p, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

// photo is a TIFF with a camera make, model and DateTimeOriginal.
func photo(date, maker, model string) string {
	le := binary.LittleEndian
	var ifds, data []byte
	const dataAt = 8 + (2 + 3*12 + 4) + (2 + 12 + 4)
	entry := func(tag, typ uint16, count, value uint32) {
		ifds = le.AppendUint32(le.AppendUint32(le.AppendUint16(le.AppendUint16(ifds, tag), typ), count), value)
	}
	ascii := func(tag uint16, s string) {
		entry(tag, 2, uint32(len(s)+1), uint32(dataAt+len(data)))
		data = append(append(data, s...), 0)
	}
	ifds = le.AppendUint16(ifds, 3)
	ascii(0x010F, maker)
	ascii(0x0110, model)
	entry(0x8769, 4, 1, 8+2+3*12+4)
	ifds = le.AppendUint32(ifds, 0)
	ifds = le.AppendUint16(ifds, 1)
	ascii(0x9003, date+" 12:00:00")
	ifds = le.AppendUint32(ifds, 0)
	return "II\x2a\x00\x08\x00\x00\x00" + string(ifds) + string(data)
}

func TestScanCard(t *testing.T) {
	dir := writeCard(t, map[string]string{
		"DCIM/14950121/a.JPG":      "no EXIF",
		"DCIM/14950121/b.ARW":      photo("2025:01:20", "SONY", "ILCE-7M4"),
		"DCIM/14950121/c.JPG":      photo("2025:01:21", "Canon", "EOS R5"),
		"DCIM/14950121/d.JPG":      photo("2025:01:21", "Canon", "EOS R5"),
		"DCIM/14950121/v.MP4":      "video",
		"DCIM/14950121/._a.JPG":    "ignored",
		"DCIM/14950121/bad\n.JPG":  "x",
		"DCIM/.Trashes/1/gone.JPG": "ignored",
		"PRIVATE/CLIP/C0001.MP4":   "clip",
	})
	if err := os.Symlink("a.JPG", filepath.Join(dir, "DCIM/14950121/link.JPG")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "PRIVATE/pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, p := plan(t, dir, Inventory{})

	d := p.Days[0]
	if len(p.Days) != 1 || d.Source != "DCIM/14950121" || d.Name != "14950121" || !d.New ||
		d.Date != "2025-01-21" || d.Device != "SONY ILCE-7M4" {
		t.Errorf("day %+v", d)
	}
	for _, source := range []string{"DCIM/14950121/link.JPG", "DCIM/14950121/bad\n.JPG", "PRIVATE/pipe"} {
		if f := fileAt(t, p, source); f.State != StateUnknown || f.Err == "" || f.Digest != "" {
			t.Errorf("%q: %+v", source, f)
		}
	}
	s := p.Summary()
	if s.Total != 9 || len(s.NotInArchive) != 9 || len(p.Outside) != 2 ||
		!slices.Contains(s.NotInArchive, "PRIVATE/CLIP/C0001.MP4: outside day directories") {
		t.Errorf("summary %+v, %d outside", s, len(p.Outside))
	}
}

func TestScanCardRootIsDay(t *testing.T) {
	dir := filepath.Join(writeCard(t, map[string]string{"14950121/a.JPG": "a"}), "14950121")
	target := newTarget(nil)
	p := transfer(t, dir, target)
	if d := p.Days[0]; d.Name != "14950121" || d.Source != "14950121" || fileAt(t, p, "a.JPG").Outcome != OutcomeStored {
		t.Errorf("day %+v", d)
	}
	if got := target.uploads[0].Origin.Source; got != "14950121" {
		t.Errorf("source %q", got)
	}
}

func TestScanCardSameDayName(t *testing.T) {
	dir := writeCard(t, map[string]string{"A/100/a.JPG": "a", "B/100/b.JPG": "b"})
	_, err := ScanCard(context.Background(), dir)
	if !errors.Is(err, pics.ErrConflict) || !strings.Contains(err.Error(), "A/100") || !strings.Contains(err.Error(), "B/100") {
		t.Errorf("error %v", err)
	}
}

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := writeCard(t, map[string]string{"100/a.JPG": "a", "100/a.ARW": "raw", "locked/b.JPG": "b"})
	for _, name := range []string{"100/a.ARW", "locked"} {
		if err := os.Chmod(filepath.Join(dir, name), 0); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "locked"), 0o755) })
	target := newTarget(nil)
	p := transfer(t, dir, target)

	if f := fileAt(t, p, "100/a.ARW"); f.State != StateUnknown || f.Outcome != OutcomeFailed {
		t.Errorf("unreadable file %+v", f)
	}
	if f := fileAt(t, p, "100/a.JPG"); f.Outcome != OutcomeHeld || len(target.calls) != 0 {
		t.Errorf("its JPEG %+v, calls %q", f, target.calls)
	}
	s := p.Summary()
	if !slices.Equal(s.Unread, []string{"locked"}) || s.Total != 2 || len(s.NotInArchive) != 2 {
		t.Errorf("summary %+v", s)
	}
}

func TestCompareStates(t *testing.T) {
	const data = "0123456789"
	entry := func(name, content string, size int) pics.Entry {
		e := pics.Entry{Path: "c/100/" + name, Size: int64(size)}
		if content != "" {
			e.Digest = sum(content)
		}
		return e
	}
	for _, tt := range []struct {
		name  string
		entry pics.Entry
		want  State
	}{
		{"absent", entry("other.JPG", data, 10), StateAbsent},
		{"present", entry("a.JPG", data, 10), StatePresent},
		{"missing", pics.Entry{Path: "c/100/a.JPG", Digest: sum(data), Missing: true}, StateMissing},
		{"no record, same size", entry("a.JPG", "", 10), StateUnknown},
		{"no record, other size", entry("a.JPG", "", 9), StateConflict},
		{"other digest", entry("a.JPG", "other", 10), StateConflict},
		{"missing with other digest", pics.Entry{Path: "c/100/a.JPG", Digest: sum("other"), Missing: true}, StateConflict},
		{"equal digest, damaged size", entry("a.JPG", data, 9), StateConflict},
		{"name differs in case", entry("A.jpg", data, 10), StateConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, p := plan(t, writeCard(t, map[string]string{"100/a.JPG": data}), Inventory{Files: []pics.Entry{tt.entry}})
			if f := fileAt(t, p, "100/a.JPG"); f.State != tt.want {
				t.Errorf("state %q, want %q", f.State, tt.want)
			}
		})
	}
	for _, file := range []string{".pics", "SHA256SUMS", ".pics-imports"} {
		t.Run("malformed "+file, func(t *testing.T) {
			dir := writeCard(t, map[string]string{"100/a.JPG": data})
			_, p := plan(t, dir, Inventory{Problems: []pics.Problem{{Path: "c/100/" + file, Text: "bad"}}})
			if f := fileAt(t, p, "100/a.JPG"); f.State != StateUnknown || f.Err == "" || p.Bytes() != 0 {
				t.Errorf("%+v", f)
			}
		})
	}
}

func TestCompareHashes(t *testing.T) {
	dir := writeCard(t, map[string]string{
		"100/record.JPG": "1", "100/gone.JPG": "22", "100/size.JPG": "333", "100/new.JPG": "4444",
		"100/nothing.JPG": "55555",
	})
	card, err := ScanCard(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var done, total int64
	p, err := Compare(context.Background(), card, Inventory{Files: []pics.Entry{
		{Path: "c/100/record.JPG", Size: 100, Digest: sum("x")},
		{Path: "c/100/gone.JPG", Digest: sum("y"), Missing: true},
		{Path: "z/1/unrecorded.JPG", Size: 3},
		{Path: "z/1/missing.JPG", Digest: sum("z"), Missing: true},
	}}, "c", func(_ string, d, t int64) { done, total = d, t })
	if err != nil {
		t.Fatal(err)
	}
	for name, hashed := range map[string]bool{
		"record.JPG": true, "gone.JPG": true, "size.JPG": true, "new.JPG": false, "nothing.JPG": false,
	} {
		if f := fileAt(t, p, "100/"+name); (f.Digest != "") != hashed {
			t.Errorf("%s: digest %q", name, f.Digest)
		}
	}
	if done != 6 || total != 6 {
		t.Errorf("progress %d of %d", done, total)
	}
}

func TestCompareElsewhere(t *testing.T) {
	_, p := plan(t, writeCard(t, map[string]string{"100/a.JPG": "data"}), Inventory{Files: []pics.Entry{
		{Path: "z/2/a.JPG", Size: 4, Digest: sum("data")},
		{Path: "b/1/a.JPG", Size: 4, Digest: sum("data")},
		{Path: "m/1/a.JPG", Digest: sum("data"), Missing: true},
		{Path: "s/1/a.JPG", Size: 3, Digest: sum("data")},
		{Path: "u/1/a.JPG", Size: 4},
	}})
	if got := fileAt(t, p, "100/a.JPG").Elsewhere; !slices.Equal(got, []string{"b/1/a.JPG", "z/2/a.JPG"}) {
		t.Errorf("elsewhere %q", got)
	}
}

func TestCompareDays(t *testing.T) {
	dir := writeCard(t, map[string]string{
		"100/a.ARW": "raw a", "100/m.ARW": "raw m", "100/y.ARW": "raw y", "100/w.JPG": "jpeg w",
		"200/b.JPG": "b",
	})
	card, p := plan(t, dir, Inventory{
		Files: []pics.Entry{
			{Path: "c/100/a.JPG", Size: 1}, {Path: "c/100/x.JPG", Size: 1}, {Path: "c/100/m.JPG", Size: 1},
			{Path: "c/100/m.ARW", Digest: sum("raw m"), Missing: true},
		},
		Days: []pics.DayState{
			{Path: "c/100", Captures: map[string][]string{"x": {"x.JPG", "y.ARW"}, "w": {"w.JPG", "nowhere.ARW"}}},
			{Path: "c/200"},
		},
	})
	if p.Days[0].New || p.Days[1].New {
		t.Error("an archived day is new, though it may be empty")
	}
	for key, joins := range map[string]bool{"a": true, "m": true, "x": true, "w": false, "b": false} {
		if c := captureAt(t, p, key); c.Joins != joins || c.Partial != joins || c.Held != (key == "w") || (c.Problem != "") != (key == "w") {
			t.Errorf("%s: %+v", key, c)
		}
	}
	target := newTarget(nil)
	if err := Transfer(context.Background(), card, target, p, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"day 100", "put a.ARW a.JPG", "put m.ARW m.JPG", "put y.ARW x.JPG", "day 200", "put b.JPG "}
	if !slices.Equal(target.calls, want) {
		t.Errorf("calls %q, want %q", target.calls, want)
	}
}

func TestTransfer(t *testing.T) {
	type files = map[string]string
	pair := files{"100/a.JPG": "jpeg", "100/a.ARW": "raw"}
	unknown := files{"100/a.JPG": "jpeg", "100/a.ARW": "raw", "100/v.MP4": "video"}
	settle := files{"c/100/a.ARW": "raw", "c/100/v.MP4": "video"}
	for _, tt := range []struct {
		name       string
		card, at   files
		unrecorded bool // the files at the target have no digest
		fail       map[string]error
		calls      []string
		outcomes   []Outcome // of a.JPG and a.ARW
		partial    bool
		notInCard  []string // if set, the summary also has one copied file
	}{
		{
			name: "conflict holds its capture only",
			card: files{"100/a.JPG": "jpeg", "100/a.ARW": "raw", "100/b.JPG": "b"}, at: files{"c/100/a.ARW": "another raw"},
			calls: []string{"day 100", "put b.JPG "}, outcomes: []Outcome{OutcomeHeld, OutcomeConflict},
		},
		{
			name: "unknown files first", card: unknown, at: settle, unrecorded: true,
			calls:    []string{"day 100", "put a.ARW a.ARW", "put a.JPG a.ARW", "put v.MP4 v.MP4"},
			outcomes: []Outcome{OutcomeStored, OutcomeRecorded},
		},
		{
			name: "conflict while settling", card: unknown, at: settle, unrecorded: true,
			fail:     map[string]error{"a.ARW": pics.ErrConflict},
			calls:    []string{"day 100", "put a.ARW a.ARW", "put v.MP4 v.MP4"},
			outcomes: []Outcome{OutcomeHeld, OutcomeConflict},
		},
		{
			name: "seen grows", card: pair,
			calls: []string{"day 100", "put a.JPG ", "put a.ARW a.JPG"}, outcomes: []Outcome{OutcomeStored, OutcomeStored},
		},
		{
			name: "late conflict", card: pair, fail: map[string]error{"a.ARW": pics.ErrConflict}, partial: true,
			notInCard: []string{"100/a.ARW: conflict"},
			calls:     []string{"day 100", "put a.JPG ", "put a.ARW a.JPG"}, outcomes: []Outcome{OutcomeStored, OutcomeConflict},
		},
		{
			name: "a pair stays together", card: pair, at: files{"z/1/a.JPG": "jpeg"},
			calls: []string{"day 100", "put a.JPG ", "put a.ARW a.JPG"}, outcomes: []Outcome{OutcomeStored, OutcomeStored},
		},
		{
			name: "only days written to are ensured",
			card: files{"100/a.JPG": "a", "200/b.JPG": "b", "300/c.JPG": "c"}, at: files{"c/200/b.JPG": "b", "c/300/old.JPG": "old"},
			calls: []string{"day 100", "put a.JPG ", "day 300", "put c.JPG "}, outcomes: []Outcome{OutcomeStored},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := newTarget(maps.Clone(tt.at))
			for p := range tt.at {
				target.unrecorded[p] = tt.unrecorded
			}
			maps.Copy(target.fail, tt.fail)
			p := transfer(t, writeCard(t, tt.card), target)
			if !slices.Equal(target.calls, tt.calls) {
				t.Errorf("calls %q, want %q", target.calls, tt.calls)
			}
			for i, want := range tt.outcomes {
				source := []string{"100/a.JPG", "100/a.ARW"}[i]
				if f := fileAt(t, p, source); f.Outcome != want {
					t.Errorf("%s: outcome %q, want %q", source, f.Outcome, want)
				}
			}
			if s := p.Summary(); tt.notInCard != nil && (s.Copied != 1 || !slices.Equal(s.NotInArchive, tt.notInCard)) {
				t.Errorf("summary %+v", s)
			}
			if c := captureAt(t, p, "a"); c.Partial != tt.partial {
				t.Errorf("capture %+v", c)
			}
		})
	}
}

func TestCopyExisting(t *testing.T) {
	_, p := plan(t, writeCard(t, map[string]string{"100/a.JPG": "jpeg"}),
		Inventory{Files: []pics.Entry{{Path: "z/1/a.JPG", Size: 4, Digest: sum("jpeg")}}})
	for copyExisting, want := range map[bool]int64{false: 0, true: 4} {
		if err := p.Select(nil, copyExisting); err != nil || p.Bytes() != want {
			t.Errorf("copyExisting %v selects %d bytes, %v", copyExisting, p.Bytes(), err)
		}
	}
}

func TestSelectOnly(t *testing.T) {
	dir := writeCard(t, map[string]string{"100/a.JPG": "a", "100/b.JPG": "bb", "100/v.MP4": "video", "200/c.JPG": "c"})
	_, p := plan(t, dir, Inventory{})
	for _, tt := range []struct {
		only  []string
		bytes int64
	}{
		{nil, 9},
		{[]string{"100"}, 8},
		{[]string{"100/b"}, 2},
		{[]string{"100/a", "200"}, 2},
	} {
		if err := p.Select(tt.only, false); err != nil || p.Bytes() != tt.bytes {
			t.Errorf("%q: %d bytes, %v; want %d", tt.only, p.Bytes(), err, tt.bytes)
		}
	}
	for _, name := range []string{"300", "100/x", "100/v", "a"} {
		if err := p.Select([]string{name}, false); !errors.Is(err, pics.ErrInvalid) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestLostAnswerIsNotConfirmed(t *testing.T) {
	target := newTarget(nil)
	target.fail["a.JPG"] = fmt.Errorf("%w: cut", ErrLost)
	card, p := plan(t, writeCard(t, map[string]string{"101/a.JPG": "a"}), Inventory{})
	err := Transfer(context.Background(), card, target, p, nil)
	if f := fileAt(t, p, "101/a.JPG"); !errors.Is(err, ErrLost) || !strings.HasPrefix(f.Err, "not confirmed, compare again: ") {
		t.Errorf("Transfer = %v, file %+v", err, f)
	}
}

func TestSelectNothing(t *testing.T) {
	_, p := plan(t, writeCard(t, map[string]string{"101/a.JPG": "a"}), Inventory{})
	if err := p.Select([]string{}, false); err != nil || len(p.Pending("")) != 0 {
		t.Errorf("empty list: %d pending, %v", len(p.Pending("")), err)
	}
	if err := p.Select(nil, false); err != nil || len(p.Pending("")) != 1 {
		t.Errorf("nil: %d pending, %v", len(p.Pending("")), err)
	}
}

func TestSourceChangedWhileSent(t *testing.T) {
	for _, after := range []string{"DATA", "data and more"} {
		// "hashed" was read by Compare, "new" is read just before its upload.
		for _, known := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, hashed by Compare %v", after, known), func(t *testing.T) {
				dir := writeCard(t, map[string]string{"100/a.JPG": "data", "100/b.JPG": "other"})
				var inv Inventory
				if known {
					inv.Files = []pics.Entry{{Path: "z/1/x.JPG", Size: 4}}
				}
				card, p := plan(t, dir, inv)
				target := newTarget(nil)
				target.before = func(name string) {
					if name == "a.JPG" {
						if err := os.WriteFile(filepath.Join(dir, "100/a.JPG"), []byte(after), 0o644); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := Transfer(context.Background(), card, target, p, nil); err != nil {
					t.Fatal(err)
				}
				if f := fileAt(t, p, "100/a.JPG"); f.Outcome != OutcomeFailed || !strings.HasSuffix(f.Err, "source changed") {
					t.Errorf("%+v", f)
				}
				if f := fileAt(t, p, "100/b.JPG"); f.Outcome != OutcomeStored {
					t.Errorf("the next file: %+v", f)
				}
			})
		}
	}
	t.Run("file grows while sent", func(t *testing.T) {
		dir := writeCard(t, map[string]string{"100/a.JPG": "data"})
		card, p := plan(t, dir, Inventory{})
		var read int64
		// The file grows after every read, so only refusing the first excess byte ends it early.
		err := Transfer(context.Background(), card, newTarget(nil), p, func(_ string, done, _ int64) {
			read = max(read, done)
			f, err := os.OpenFile(filepath.Join(dir, "100/a.JPG"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if done < 100 {
				f.WriteString("more")
			}
		})
		if f := fileAt(t, p, "100/a.JPG"); err != nil || f.Outcome != OutcomeFailed || !strings.HasSuffix(f.Err, "source changed") || read > 8 {
			t.Errorf("%+v, %d bytes read, %v", f, read, err)
		}
	})
}

func TestSourceChangedBeforeSent(t *testing.T) {
	edit := func(name, data string) func(string) error {
		return func(dir string) error {
			p := filepath.Join(dir, name)
			later := time.Now().Add(time.Hour)
			return errors.Join(os.WriteFile(p, []byte(data), 0o644), os.Chtimes(p, later, later))
		}
	}
	for _, tt := range []struct {
		name    string
		change  func(dir string) error
		matched int
	}{
		{"matched JPEG", edit("100/a.JPG", "JPEG"), 0},
		{"RAW not read yet", edit("100/a.ARW", "RAW"), 1},
		{"directory becomes a link", func(dir string) error {
			// The link stays on the card, and size and time are unchanged.
			return errors.Join(os.Rename(filepath.Join(dir, "100"), filepath.Join(dir, "moved")),
				os.Symlink("moved", filepath.Join(dir, "100")))
		}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeCard(t, map[string]string{"100/a.JPG": "jpeg", "100/a.ARW": "raw"})
			target := newTarget(map[string]string{"c/100/a.JPG": "jpeg"})
			inv, _ := target.Inventory(context.Background())
			card, p := plan(t, dir, inv)
			if err := tt.change(dir); err != nil {
				t.Fatal(err)
			}
			if err := Transfer(context.Background(), card, target, p, nil); err != nil {
				t.Fatal(err)
			}
			s := p.Summary()
			if len(target.calls) != 0 || s.Matched != tt.matched || len(s.NotInArchive) != 2-tt.matched ||
				!strings.Contains(strings.Join(s.NotInArchive, " "), "source changed") {
				t.Errorf("calls %q, summary %+v", target.calls, s)
			}
		})
	}
}

func TestTransferErrors(t *testing.T) {
	for _, tt := range []struct {
		name, at string
		err      error
		stops    bool
	}{
		{"day refused", "100", pics.ErrConflict, false},
		{"lost upload", "a.JPG", fmt.Errorf("upload: %w", ErrLost), true},
		{"no answer for the day", "100", errors.New("connection refused"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			card, p := plan(t, writeCard(t, map[string]string{"100/a.JPG": "a", "200/b.JPG": "b"}), Inventory{})
			target := newTarget(nil)
			target.fail[tt.at] = tt.err
			err := Transfer(context.Background(), card, target, p, nil)
			next := OutcomeStored
			if tt.stops {
				next = ""
			}
			if tt.stops != errors.Is(err, tt.err) || !tt.stops && err != nil {
				t.Errorf("Transfer: %v", err)
			}
			a, b := fileAt(t, p, "100/a.JPG"), fileAt(t, p, "200/b.JPG")
			if a.Err == "" || b.Outcome != next {
				t.Errorf("a %+v, b %+v", a, b)
			}
		})
	}
}

func TestCancelledWithNothingToSend(t *testing.T) {
	card, p := plan(t, writeCard(t, map[string]string{"100/a.JPG": "a"}),
		Inventory{Files: []pics.Entry{{Path: "c/100/a.JPG", Size: 1, Digest: sum("a")}}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Transfer(ctx, card, newTarget(nil), p, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Transfer: %v", err)
	}
}

func TestSummary(t *testing.T) {
	dir := writeCard(t, map[string]string{
		"100/copied.JPG": "1", "100/failed.JPG": "22", "100/kept.JPG": "333", "100/settled.JPG": "4444",
		"100/twice.JPG": "55555", "100/x.JPG": "666666", "100/y.JPG": "7777777", "100/z.JPG": "after",
		"other/note.txt": "88888888",
	})
	target := newTarget(map[string]string{
		"c/100/kept.JPG": "333", "c/100/settled.JPG": "4444", "c/100/x.JPG": "not this",
		"z/1/twice.JPG": "55555", "z/1/x.JPG": "666666",
	})
	target.unrecorded["c/100/settled.JPG"] = true
	target.fail["failed.JPG"] = errors.New("disk full")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target.before = func(name string) {
		if name == "y.JPG" {
			cancel()
			target.fail[name] = context.Canceled
		}
	}
	inv, _ := target.Inventory(ctx)
	card, p := plan(t, dir, inv)
	var total int64
	if err := Transfer(ctx, card, target, p, func(_ string, _, n int64) { total = n }); !errors.Is(err, context.Canceled) {
		t.Fatalf("Transfer: %v", err)
	}
	want := Summary{
		Total: 9, Copied: 1, Recorded: 1, Matched: 1, Elsewhere: 1,
		NotInArchive: []string{
			"100/failed.JPG: disk full",
			"100/x.JPG: conflict; same content at z/1/x.JPG",
			"100/y.JPG: context canceled",
			"100/z.JPG: absent",
			"other/note.txt: outside day directories",
		},
	}
	if got := p.Summary(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if total != 15 { // copied, failed, y and z; settled is only verified
		t.Errorf("progress total %d", total)
	}
	if slices.ContainsFunc(target.uploads, func(u Upload) bool { return path.Base(u.Path) == "z.JPG" }) {
		t.Error("a file was sent after the cancellation")
	}
}

func TestPendingAndPreview(t *testing.T) {
	target := newTarget(map[string]string{"c/100/old.JPG": "old", "c/100/u.JPG": "unsure", "c/100/x.ARW": "other", "z/1/e.JPG": "else"})
	target.unrecorded["c/100/u.JPG"] = true
	inv, _ := target.Inventory(context.Background())
	card, p := plan(t, writeCard(t, map[string]string{
		"100/e.JPG": "else", "100/n.JPG": "new", "100/old.JPG": "old", "100/u.JPG": "unsure",
		"100/x.ARW": "raw", "100/x.JPG": "held", "200/b.JPG": "bb", "note.txt": "outside",
	}), inv)
	names := func(day string) (s []string) {
		for _, f := range p.Pending(day) {
			s = append(s, f.Name)
		}
		return s
	}
	if all, one := names(""), names("200"); !slices.Equal(all, []string{"n.JPG", "u.JPG", "b.JPG"}) || !slices.Equal(one, []string{"b.JPG"}) {
		t.Errorf("pending %q, of day 200 %q", all, one)
	}
	if p.Bytes() != 5 { // n and b; u is there already
		t.Errorf("bytes %d", p.Bytes())
	}
	before := p.Summary()
	preview := p.Preview()
	if preview.Copied != 2 || preview.Recorded != 1 || !reflect.DeepEqual(p.Summary(), before) {
		t.Errorf("preview %+v, the plan now gives %+v", preview, p.Summary())
	}
	if err := Transfer(context.Background(), card, target, p, nil); err != nil {
		t.Fatal(err)
	}
	if got := p.Summary(); !reflect.DeepEqual(got, preview) || len(target.uploads) != 3 {
		t.Errorf("%d uploads, summary %+v\npreview %+v", len(target.uploads), got, preview)
	}
}

func TestCardNotWritten(t *testing.T) {
	dir := writeCard(t, map[string]string{"100/a.JPG": "a", "v.MP4": "v"})
	snapshot := func() (s []string) {
		filepath.WalkDir(dir, func(p string, e fs.DirEntry, _ error) error {
			info, err := e.Info()
			data, _ := os.ReadFile(p) // nothing for a directory
			s = append(s, fmt.Sprint(p, info.Mode(), info.ModTime(), string(data)))
			return err
		})
		return s
	}
	before := snapshot()
	transfer(t, dir, newTarget(nil))
	if after := snapshot(); !slices.Equal(before, after) {
		t.Errorf("card changed:\n%q\n%q", before, after)
	}
}
