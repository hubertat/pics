package archive

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/hubertat/pics"
)

const (
	testDay  = "2026/kampinos/14950121"
	dayHead  = "version = 1\nrole = \"day\"\n"
	childDir = "PICS_TEST_CHILD_LIBRARY" // set in the second process of a test
	stale    = tempPrefix + "AAAAAAAAAAAAAAAAAAAAAAAAAA"
)

var (
	ctx      = context.Background()
	errCrash = errors.New("crash")
	origin   = pics.Origin{Import: time.Date(2026, 10, 31, 18, 4, 5, 0, time.UTC), Source: "DCIM/14950121"}
)

// newLibrary makes a library with the empty day testDay.
func newLibrary(t *testing.T) (*Library, string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, ".pics", "version = 1\nrole = \"library\"\n")
	l := reopen(t, dir)
	if err := ensure(l, "2026/kampinos", "14950121"); err != nil {
		t.Fatal(err)
	}
	return l, dir
}

func reopen(t *testing.T, dir string) *Library {
	t.Helper()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func ensure(l *Library, collection, name string) error {
	return l.Update(ctx, func(tx *Tx) error {
		_, err := tx.EnsureDay(pics.DaySpec{Collection: collection, Name: name})
		return err
	})
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// read returns "<absent>" for a file that is not there.
func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "<absent>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func temps(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, testDay, tempPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func digestOf(s string) pics.Digest {
	sum := sha256.Sum256([]byte(s))
	return pics.Digest(hex.EncodeToString(sum[:]))
}

func receive(l *Library, name, data string, seen ...string) (*Temp, error) {
	return l.Receive(ctx, testDay+"/"+name, int64(len(data)), digestOf(data), seen, strings.NewReader(data))
}

func commit(l *Library, temp *Temp, seen ...string) error {
	return l.Update(ctx, func(tx *Tx) error { return tx.Commit(temp, origin, seen) })
}

// put receives and commits one file.
func put(l *Library, name, data string, seen ...string) error {
	temp, err := receive(l, name, data, seen...)
	if err != nil {
		return err
	}
	defer temp.Discard()
	return commit(l, temp, seen...)
}

func existing(l *Library, name, data string) (*Found, error) {
	return l.Existing(ctx, testDay+"/"+name, int64(len(data)), digestOf(data))
}

func record(l *Library, f *Found, o pics.Origin) (recorded bool, err error) {
	err = l.Update(ctx, func(tx *Tx) error {
		recorded, err = tx.Record(f, o)
		return err
	})
	return recorded, err
}

func crashAt(l *Library, step string) {
	l.after = func(s string) error {
		if s == step {
			return errCrash
		}
		return nil
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// unread is a body that has to be refused before it is read.
func unread(t *testing.T) io.Reader {
	return readerFunc(func([]byte) (int, error) {
		t.Error("the body was read")
		return 0, io.ErrUnexpectedEOF
	})
}

func TestCrashDuringReceive(t *testing.T) {
	for _, step := range []string{"create temp", "stream"} {
		l, dir := newLibrary(t)
		crashAt(l, step)
		if _, err := receive(l, "A.JPG", "data"); !errors.Is(err, errCrash) {
			t.Fatalf("%s: %v", step, err)
		}
		if read(t, dir, testDay+"/A.JPG") != "<absent>" || len(temps(t, dir)) != 1 {
			t.Fatalf("%s: want no final name and one temporary file, got %q", step, temps(t, dir))
		}
		if err := ensure(reopen(t, dir), "2026/kampinos", "14950121"); err != nil || len(temps(t, dir)) != 0 {
			t.Errorf("%s: after the next import: %v, %q", step, err, temps(t, dir))
		}
	}
}

func TestBodyError(t *testing.T) {
	l, dir := newLibrary(t)
	lost := errors.New("connection lost")
	body := io.MultiReader(strings.NewReader("da"), iotest.ErrReader(lost))
	if _, err := l.Receive(ctx, testDay+"/A.JPG", 4, digestOf("data"), nil, body); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if read(t, dir, testDay+"/A.JPG") != "<absent>" || len(temps(t, dir)) != 0 {
		t.Error("something was left behind")
	}
}

func TestCrashAfterLink(t *testing.T) {
	l, dir := newLibrary(t)
	crashAt(l, "link")
	if err := put(l, "A.JPG", "data"); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if read(t, dir, testDay+"/A.JPG") != "data" || len(temps(t, dir)) != 1 {
		t.Fatalf("want the final file and the temporary name, got %q", temps(t, dir))
	}

	l = reopen(t, dir)
	if err := ensure(l, "2026/kampinos", "14950121"); err != nil {
		t.Fatal(err)
	}
	found, err := existing(l, "A.JPG", "data")
	if err != nil || found.Recorded() {
		t.Fatal(found, err)
	}
	defer found.Close()
	if recorded, err := record(l, found, origin); !recorded || err != nil {
		t.Fatal(recorded, err)
	}
	if len(temps(t, dir)) != 0 || read(t, dir, testDay+"/A.JPG") != "data" {
		t.Error("the leftover name stayed or the file changed:", temps(t, dir))
	}
}

func TestCrashBeforeSums(t *testing.T) {
	for _, step := range []string{"link", "replace .pics-imports"} {
		l, dir := newLibrary(t)
		crashAt(l, step)
		if err := put(l, "A.JPG", "data"); !errors.Is(err, errCrash) {
			t.Fatalf("%s: %v", step, err)
		}
		l = reopen(t, dir)
		status := ""
		l.Verify(ctx, "", func(c pics.Check) error { status = c.Status; return nil })
		if status != "unrecorded" {
			t.Fatalf("%s: status %q", step, status)
		}

		later := origin
		later.Import = origin.Import.Add(time.Hour)
		found, err := existing(l, "A.JPG", "data")
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		defer found.Close()
		if recorded, err := record(l, found, later); !recorded || err != nil {
			t.Fatal(step, recorded, err)
		}
		imports, err := parseImports([]byte(read(t, dir, testDay+"/.pics-imports")))
		if err != nil || len(imports.Import) != 1 || !imports.Import[0].Time.Equal(later.Import) || !slices.Equal(imports.Import[0].Files, []string{"A.JPG"}) {
			t.Errorf("%s: imports %+v, %v", step, imports, err)
		}
		if got, want := read(t, dir, testDay+"/SHA256SUMS"), string(digestOf("data"))+"  A.JPG\n"; got != want {
			t.Errorf("%s: sums %q", step, got)
		}
	}
}

func TestUnrecordedDifferent(t *testing.T) {
	l, dir := newLibrary(t)
	crashAt(l, "link")
	if err := put(l, "A.JPG", "data"); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	l = reopen(t, dir)
	for _, damaged := range []string{"dat?", "da"} {
		write(t, dir, testDay+"/A.JPG", damaged)
		if _, err := existing(l, "A.JPG", "data"); !errors.Is(err, pics.ErrConflict) {
			t.Errorf("%q: %v", damaged, err)
		}
	}
	if got := read(t, dir, testDay+"/SHA256SUMS"); got != "<absent>" {
		t.Errorf("a digest was recorded: %q", got)
	}
}

func TestReplacedBeforeRecord(t *testing.T) {
	for _, inPlace := range []bool{false, true} {
		l, dir := newLibrary(t)
		write(t, dir, testDay+"/A.JPG", "data")
		found, err := existing(l, "A.JPG", "data")
		if err != nil {
			t.Fatal(err)
		}
		defer found.Close()
		file := filepath.Join(dir, testDay, "A.JPG")
		before, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		// Another file keeps the time; the same file written again gets a new one.
		changed, mtime := filepath.Join(dir, "other"), before.ModTime()
		if inPlace {
			changed, mtime = file, mtime.Add(time.Second)
		}
		if err := os.WriteFile(changed, []byte("DATA"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(changed, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(changed, file); err != nil {
			t.Fatal(err)
		}
		if _, err := record(l, found, origin); !errors.Is(err, pics.ErrConflict) {
			t.Fatal(inPlace, err)
		}
		if got := read(t, dir, testDay+"/SHA256SUMS"); got != "<absent>" {
			t.Errorf("%v: a digest was recorded: %q", inPlace, got)
		}
	}
}

func TestRecordRace(t *testing.T) {
	const provenance = "version = 1\n# theirs\n"
	for _, c := range []struct {
		other string
		want  error
	}{{"data", nil}, {"DATA", pics.ErrConflict}} {
		l, dir := newLibrary(t)
		write(t, dir, testDay+"/A.JPG", "data")
		found, err := existing(l, "A.JPG", "data")
		if err != nil {
			t.Fatal(err)
		}
		defer found.Close()
		sums := string(digestOf(c.other)) + "  A.JPG\n"
		write(t, dir, testDay+"/SHA256SUMS", sums)
		write(t, dir, testDay+"/.pics-imports", provenance)
		if recorded, err := record(l, found, origin); recorded || !errors.Is(err, c.want) {
			t.Errorf("%s: %v, %v", c.other, recorded, err)
		}
		if read(t, dir, testDay+"/SHA256SUMS") != sums || read(t, dir, testDay+"/.pics-imports") != provenance {
			t.Errorf("%s: a record changed", c.other)
		}
	}
}

func TestUnknownVanished(t *testing.T) {
	l, dir := newLibrary(t)
	for _, name := range []string{"A.JPG", "CLIP.MP4"} {
		// The import knows the file as archived, but it is gone.
		_, err := l.Receive(ctx, testDay+"/"+name, 4, digestOf("data"), []string{name}, unread(t))
		if !errors.Is(err, pics.ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
		if read(t, dir, testDay+"/"+name) != "<absent>" || len(temps(t, dir)) != 0 {
			t.Errorf("%s: something was stored", name)
		}
	}
}

func TestPairingRace(t *testing.T) {
	l, dir := newLibrary(t)
	raw, err := receive(l, "A.ARW", "raw")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Discard()
	if err := put(l, "A.JPG", "another photo"); err != nil {
		t.Fatal(err)
	}
	if err := commit(l, raw); !errors.Is(err, pics.ErrConflict) {
		t.Error("commit:", err)
	}
	if _, err := receive(l, "A.ARW", "raw"); !errors.Is(err, pics.ErrConflict) {
		t.Error("receive:", err)
	}
	if got := read(t, dir, testDay+"/A.ARW"); got != "<absent>" {
		t.Error("a pair was made")
	}
	// Even an import that knows the other RAW cannot add a second one.
	if err := put(l, "B.DNG", "raw"); err != nil {
		t.Fatal(err)
	}
	if _, err := receive(l, "B.ARW", "raw", "B.DNG"); !errors.Is(err, pics.ErrConflict) {
		t.Error("two RAWs:", err)
	}
}

func TestOverrideNewFiles(t *testing.T) {
	l, dir := newLibrary(t)
	write(t, dir, testDay+"/.pics", dayHead+"[captures]\n\"A-b\" = [\"A.DNG\", \"A-edit.JPG\"]\n")
	if err := put(l, "A.DNG", "raw"); err != nil {
		t.Fatal(err)
	}
	if err := put(l, "A-edit.JPG", "jpeg", "A.DNG"); err != nil {
		t.Fatal(err)
	}
}

func TestCrashDuringEnsureDay(t *testing.T) {
	spec := pics.DaySpec{Collection: "2027/tatry", Name: "d1", CollectionTitle: "Tatry", Date: "2027-01-02"}
	day := spec.Collection + "/" + spec.Name
	// run creates the day, crashing before step number crash, and returns the steps taken.
	run := func(l *Library, crash int) (steps []string, err error) {
		l.after = func(s string) error {
			steps = append(steps, s)
			if len(steps) == crash {
				return errCrash
			}
			return nil
		}
		err = l.Update(ctx, func(tx *Tx) error {
			_, err := tx.EnsureDay(spec)
			return err
		})
		return steps, err
	}
	l, _ := newLibrary(t)
	all, err := run(l, 0)
	if err != nil {
		t.Fatal(err)
	}
	for crash, step := range all {
		l, dir := newLibrary(t)
		if _, err := run(l, crash+1); !errors.Is(err, errCrash) {
			t.Fatalf("crash after %q: %v", step, err)
		}
		steps, err := run(reopen(t, dir), 0)
		if err != nil {
			t.Fatalf("retry after %q: %v", step, err)
		}
		for _, synced := range []string{".", "2027", "2027/tatry", day} {
			if !slices.Contains(steps, "sync "+synced) {
				t.Errorf("retry after %q did not sync %q: %q", step, synced, steps)
			}
		}
		for name, want := range map[string]string{
			"2027/tatry/.pics": "version = 1\nrole = \"collection\"\ntitle = \"Tatry\"\n",
			day + "/.pics":     "version = 1\nrole = \"day\"\ndate = 2027-01-02\n",
		} {
			if got := read(t, dir, name); got != want {
				t.Errorf("after %q: %s = %q", step, name, got)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "2027/tatry/d1", tempPrefix+"*")); len(left) != 0 {
			t.Errorf("after %q: %q", step, left)
		}
	}
}

func TestEnsureDayRefuses(t *testing.T) {
	l, dir := newLibrary(t)
	if err := os.Mkdir(filepath.Join(dir, "full"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "full/A.JPG", "data")
	for _, c := range [][2]string{
		{"full", "d"},                   // not empty and without .pics
		{"2026/kampinos/14950121", "d"}, // below a day
		{"2026/kampinos/sub", "d"},      // nested collection
		{"2026", "kampinos"},            // a collection is not a day
	} {
		if err := ensure(l, c[0], c[1]); !errors.Is(err, pics.ErrConflict) {
			t.Errorf("%q: %v", c, err)
		}
	}
}

func TestCrashDuringReplace(t *testing.T) {
	const old, changed = dayHead + "[ratings]\nA = 1\n", dayHead + "[ratings]\nA = 2\n"
	for step, want := range map[string]string{"write .pics": old, "replace .pics": changed} {
		l, dir := newLibrary(t)
		write(t, dir, testDay+"/A.JPG", "data")
		write(t, dir, testDay+"/.pics", old)
		crashAt(l, step)
		file := filepath.Join(dir, testDay, ".pics")
		before, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		err = l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "A", "2") })
		if got := read(t, dir, testDay+"/.pics"); !errors.Is(err, errCrash) || got != want {
			t.Errorf("%s: %q, %v", step, got, err)
		}
		// New content only ever comes as another file, never by writing into the old one.
		if after, err := os.Stat(file); err != nil || os.SameFile(before, after) != (want == old) {
			t.Errorf("%s: written in place, %v", step, err)
		}
	}
}

func TestDestinationAppears(t *testing.T) {
	// After the plan, and after the last check: only the link can see the second one.
	for _, late := range []bool{false, true} {
		l, dir := newLibrary(t)
		temp, err := receive(l, "A.JPG", "data")
		if err != nil {
			t.Fatal(err)
		}
		defer temp.Discard()
		if late {
			l.after = func(s string) error {
				if s == "check" {
					write(t, dir, testDay+"/A.JPG", "theirs")
				}
				return nil
			}
		} else {
			write(t, dir, testDay+"/A.JPG", "theirs")
		}
		if err := commit(l, temp); !errors.Is(err, pics.ErrConflict) {
			t.Error(late, err)
		}
		if read(t, dir, testDay+"/A.JPG") != "theirs" || read(t, dir, testDay+"/SHA256SUMS") != "<absent>" {
			t.Error(late, "the existing file was touched or recorded")
		}
	}

	// Commit publishes nothing without provenance, or when another file has taken the temporary name.
	l, dir := newLibrary(t)
	temp, err := receive(l, "A.JPG", "data")
	if err != nil {
		t.Fatal(err)
	}
	defer temp.Discard()
	if err := l.Update(ctx, func(tx *Tx) error { return tx.Commit(temp, pics.Origin{}, nil) }); !errors.Is(err, pics.ErrInvalid) {
		t.Error("no origin:", err)
	}
	write(t, dir, "other", "theirs")
	if err := os.Rename(filepath.Join(dir, "other"), filepath.Join(dir, temp.path)); err != nil {
		t.Fatal(err)
	}
	if err := commit(l, temp); !errors.Is(err, pics.ErrConflict) {
		t.Error("replaced temporary file:", err)
	}
	if got := read(t, dir, testDay+"/A.JPG"); got != "<absent>" {
		t.Error("published:", got)
	}
}

// What is durable after a crash depends on these steps and their order.
func TestDurabilitySteps(t *testing.T) {
	l, dir := newLibrary(t)
	var steps []string
	l.after = func(s string) error { steps = append(steps, s); return nil }
	replaced := func(name string) []string {
		return []string{"fsync " + name, "write " + name, "sync " + testDay, "replace " + name}
	}
	recording := slices.Concat(replaced(".pics-imports"), replaced("SHA256SUMS"))

	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	want := slices.Concat([]string{"create temp", "stream", "fsync temp", "check", "link", "sync " + testDay}, recording)
	if !slices.Equal(steps, want) {
		t.Errorf("put: %q", steps)
	}

	write(t, dir, testDay+"/B.JPG", "b")
	found, err := existing(l, "B.JPG", "b")
	if err != nil {
		t.Fatal(err)
	}
	defer found.Close()
	steps = nil
	if _, err := record(l, found, origin); err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat([]string{"fsync B.JPG"}, recording); !slices.Equal(steps, want) {
		t.Errorf("record: %q", steps)
	}
}

func TestAliasCollision(t *testing.T) {
	l, dir := newLibrary(t)
	if err := put(l, "Zdj\u00f3.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	aliases := []string{"ZDJ\u00d3.jpg"}
	// A file system that takes both Unicode forms as one name, like APFS.
	if _, err := os.Lstat(filepath.Join(dir, testDay, "Zdjo\u0301.JPG")); err == nil {
		aliases = append(aliases, "Zdjo\u0301.JPG")
	}
	for _, name := range aliases {
		if _, err := receive(l, name, "data"); !errors.Is(err, pics.ErrConflict) {
			t.Errorf("receive %+q: %v", name, err)
		}
		if _, err := existing(l, name, "data"); !errors.Is(err, pics.ErrConflict) {
			t.Errorf("existing %+q: %v", name, err)
		}
	}
	// A record counts even when its file is missing.
	write(t, dir, testDay+"/SHA256SUMS", string(digestOf("data"))+"  GONE.JPG\n")
	if _, err := receive(l, "gone.jpg", "data"); !errors.Is(err, pics.ErrConflict) {
		t.Error("record:", err)
	}
	if err := ensure(l, "2026/kampinos", "Day"); err != nil {
		t.Fatal(err)
	}
	if err := ensure(l, "2026/kampinos", "day"); !errors.Is(err, pics.ErrConflict) {
		t.Error("day:", err)
	}
	if err := ensure(l, "2026/Kampinos", "other"); !errors.Is(err, pics.ErrConflict) {
		t.Error("collection:", err)
	}
}

func TestConcurrentReceive(t *testing.T) {
	for _, second := range []string{"data", "DATA"} {
		l, dir := newLibrary(t)
		results := make(chan error, 2)
		for _, data := range []string{"data", second} {
			go func() { results <- put(l, "A.JPG", data) }()
		}
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, pics.ErrConflict) {
			t.Fatal(second, a, b)
		}
		stored := read(t, dir, testDay+"/A.JPG")
		if got, want := read(t, dir, testDay+"/SHA256SUMS"), string(digestOf(stored))+"  A.JPG\n"; got != want {
			t.Errorf("%s: sums %q", second, got)
		}
		if len(temps(t, dir)) != 0 {
			t.Error(second, temps(t, dir))
		}
	}
}

// rate rates the captures prefix0 to prefix19, one Update each.
func rate(l *Library, prefix string) error {
	for i := range 20 {
		err := l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, prefix+strconv.Itoa(i), "2") })
		if err != nil {
			return err
		}
	}
	return nil
}

// child starts the test again as a second process and waits for its first line.
func child(t *testing.T, dir string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), childDir+"="+dir)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("child: %q, %v", line, err)
	}
	return cmd, in
}

func TestTwoWriters(t *testing.T) {
	if dir := os.Getenv(childDir); dir != "" {
		l := reopen(t, dir)
		fmt.Println("ready")
		bufio.NewReader(os.Stdin).ReadString('\n')
		if err := rate(l, "B"); err != nil {
			t.Fatal(err)
		}
		return
	}
	l, dir := newLibrary(t)
	for i := range 20 {
		write(t, dir, fmt.Sprintf("%s/A%d.JPG", testDay, i), "a")
		write(t, dir, fmt.Sprintf("%s/B%d.JPG", testDay, i), "b")
	}
	cmd, in := child(t, dir)
	fmt.Fprintln(in, "go")
	if err := rate(l, "A"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	m, err := decodeMeta([]byte(read(t, dir, testDay+"/.pics")))
	if err != nil || len(m.Ratings) != 40 {
		t.Errorf("%d ratings survived, %v", len(m.Ratings), err)
	}
}

func TestEditorSavedBefore(t *testing.T) {
	l, dir := newLibrary(t)
	write(t, dir, testDay+"/A.JPG", "a")
	write(t, dir, testDay+"/B.JPG", "b")
	rateA := func(tx *Tx) error { return tx.SetRating(testDay, "A", "1") }
	if err := l.Update(ctx, rateA); err != nil {
		t.Fatal(err)
	}
	edited := read(t, dir, testDay+"/.pics") + "B = 0 # by hand\n"
	write(t, dir, testDay+"/.pics", edited)
	// A mode that the usual umask would not give, to be kept.
	file := filepath.Join(dir, testDay, ".pics")
	if err := os.Chmod(file, 0o660); err != nil {
		t.Fatal(err)
	}
	if err := l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "A", "2") }); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, dir, testDay+"/.pics"), strings.Replace(edited, "A = 1", "A = 2", 1); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o660 {
		t.Error("mode:", info.Mode(), err)
	}
}

func TestEditCapture(t *testing.T) {
	l, dir := newLibrary(t)
	write(t, dir, testDay+"/A.JPG", "a")
	write(t, dir, testDay+"/B.JPG", "b")
	write(t, dir, testDay+"/B.jpeg", "b")
	edit := func(key string, add, remove []string) error {
		return l.Update(ctx, func(tx *Tx) error { return tx.EditTags(testDay, key, add, remove) })
	}
	if err := edit("A", []string{" forest ", "family", "forest"}, nil); err != nil {
		t.Fatal(err)
	}
	want := dayHead + "\n[tags]\nA = [\"forest\", \"family\"]\n"
	if got := read(t, dir, testDay+"/.pics"); got != want {
		t.Fatalf("add: %q", got)
	}
	// Nothing to change: no write, but the day is synced, for a call that failed there before.
	var steps []string
	l.after = func(s string) error { steps = append(steps, s); return nil }
	if err := edit("A", []string{"family"}, []string{"absent"}); err != nil {
		t.Error(err)
	}
	if err := l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "A", pics.Unrated) }); err != nil {
		t.Error(err)
	}
	if !slices.Equal(steps, []string{"sync " + testDay, "sync " + testDay}) {
		t.Errorf("nothing to change: %q", steps)
	}
	if err := edit("A", nil, []string{"forest", "family"}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, testDay+"/.pics"); got != dayHead+"\n[tags]\n" {
		t.Errorf("remove: %q", got)
	}
	if err := edit("B", []string{"x"}, nil); !errors.Is(err, pics.ErrConflict) {
		t.Error("problem capture:", err)
	}
	if err := edit("C", []string{"x"}, nil); !errors.Is(err, pics.ErrNotFound) {
		t.Error("unknown capture:", err)
	}
}

func TestLockTimeout(t *testing.T) {
	l, dir := newLibrary(t)
	write(t, dir, testDay+"/A.JPG", "a")
	before := read(t, dir, testDay+"/.pics")
	defer func(d time.Duration) { lockTimeout = d }(lockTimeout)
	lockTimeout = 150 * time.Millisecond
	other := reopen(t, dir)
	err := l.Update(ctx, func(*Tx) error {
		start := time.Now()
		err := other.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "A", "1") })
		if !errors.Is(err, pics.ErrLocked) || time.Since(start) < lockTimeout {
			t.Error("rating:", err, time.Since(start))
		}
		if _, err := other.Receive(ctx, testDay+"/B.JPG", 1, digestOf("b"), nil, unread(t)); !errors.Is(err, pics.ErrLocked) {
			t.Error("receive:", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if read(t, dir, testDay+"/.pics") != before || len(temps(t, dir)) != 0 {
		t.Error("something changed")
	}
}

func TestLockHolderKilled(t *testing.T) {
	if dir := os.Getenv(childDir); dir != "" {
		reopen(t, dir).Update(ctx, func(*Tx) error {
			fmt.Println("ready")
			time.Sleep(time.Minute)
			return nil
		})
		return
	}
	l, dir := newLibrary(t)
	defer func(d time.Duration) { lockTimeout = d }(lockTimeout)
	lockTimeout = 150 * time.Millisecond
	cmd, _ := child(t, dir)
	free := func(*Tx) error { return nil }
	if err := l.Update(ctx, free); !errors.Is(err, pics.ErrLocked) {
		t.Fatal("while held:", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
	if err := l.Update(ctx, free); err != nil {
		t.Error("after the holder was killed:", err)
	}
}

func TestCleanupSkipsLive(t *testing.T) {
	l, dir := newLibrary(t)
	other := reopen(t, dir)
	write(t, dir, testDay+"/"+stale, "old")
	// Not files that pics makes: too short, a character that rand.Text does not use, a directory.
	write(t, dir, testDay+"/"+stale[:len(stale)-1], "keep")
	write(t, dir, testDay+"/"+stale[:len(stale)-1]+"1", "keep")
	if err := os.Mkdir(filepath.Join(dir, testDay, stale[:len(stale)-1]+"D"), 0o755); err != nil {
		t.Fatal(err)
	}
	cleaned := false
	data := strings.NewReader("data")
	body := readerFunc(func(p []byte) (int, error) {
		if !cleaned { // while the upload streams
			cleaned = true
			if err := ensure(other, "2026/kampinos", "14950121"); err != nil {
				t.Error(err)
			}
			if left := temps(t, dir); len(left) != 4 || read(t, dir, testDay+"/"+stale) != "<absent>" {
				t.Errorf("want the live file and the three others, got %q", left)
			}
		}
		return data.Read(p)
	})
	temp, err := l.Receive(ctx, testDay+"/A.JPG", 4, digestOf("data"), nil, body)
	if err != nil {
		t.Fatal(err)
	}
	// And between receive and commit.
	if err := ensure(other, "2026/kampinos", "14950121"); err != nil {
		t.Fatal(err)
	}
	if err := commit(l, temp); err != nil || !cleaned {
		t.Fatal(cleaned, err)
	}
}

func TestCleanupDuringCreate(t *testing.T) {
	l, dir := newLibrary(t)
	other := reopen(t, dir)
	done := make(chan error, 1)
	l.after = func(s string) error {
		if s != "create temp" { // the file exists and is not locked yet
			return nil
		}
		go func() { done <- ensure(other, "2026/kampinos", "14950121") }()
		select {
		case err := <-done:
			t.Error("cleanup did not wait for the lock:", err)
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}
	temp, err := receive(l, "A.JPG", "data")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := commit(l, temp); err != nil {
		t.Error(err)
	}
}

func TestMalformedUntouched(t *testing.T) {
	for _, c := range []struct{ name, content string }{
		{".pics", "version = \n"},
		{".pics", "version = 2\nrole = \"day\"\n"},
		{"SHA256SUMS", "junk\n"},
		{".pics-imports", "version = 2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, dir := newLibrary(t)
			// Both are prepared while the day is still fine.
			temp, err := receive(l, "A.JPG", "data")
			if err != nil {
				t.Fatal(err)
			}
			defer temp.Discard()
			write(t, dir, testDay+"/B.JPG", "b")
			found, err := existing(l, "B.JPG", "b")
			if err != nil {
				t.Fatal(err)
			}
			defer found.Close()
			write(t, dir, testDay+"/"+c.name, c.content)
			before := snapshot(t, filepath.Join(dir, testDay))

			if _, err := l.Receive(ctx, testDay+"/C.JPG", 1, digestOf("c"), nil, unread(t)); !errors.Is(err, pics.ErrMalformed) {
				t.Error("receive:", err)
			}
			if err := commit(l, temp); !errors.Is(err, pics.ErrMalformed) {
				t.Error("commit:", err)
			}
			if _, err := record(l, found, origin); !errors.Is(err, pics.ErrMalformed) {
				t.Error("record:", err)
			}
			err = l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "B", "1") })
			if !errors.Is(err, pics.ErrMalformed) {
				t.Error("rate:", err)
			}
			if day, err := l.Day(testDay); err != nil || !day.ReadOnly || len(day.Problems) != 1 || !strings.HasPrefix(day.Problems[0], c.name+": ") {
				t.Errorf("day: %+v, %v", day, err)
			}
			if f, err := l.OpenFile(testDay + "/B.JPG"); err != nil {
				t.Error("the photo cannot be opened:", err)
			} else {
				f.Close()
			}
			if after := snapshot(t, filepath.Join(dir, testDay)); after != before {
				t.Errorf("the day changed:\n%s\n%s", before, after)
			}
		})
	}
}

func TestDigestMismatch(t *testing.T) {
	for _, c := range []struct {
		name   string
		body   io.Reader
		size   int64
		damage bool // the bytes on disk differ from those received
	}{
		{"other bytes", strings.NewReader("DATA"), 4, false},
		{"short", strings.NewReader("dat"), 4, false},
		// Nothing may be read beyond the one byte that shows the excess.
		{"long", io.MultiReader(strings.NewReader("data+"), unread(t)), 4, false},
		{"less than announced", strings.NewReader("data"), 5, false},
		{"more than announced", strings.NewReader("data"), 3, false},
		{"written differently", strings.NewReader("data"), 4, true},
	} {
		l, dir := newLibrary(t)
		l.after = func(s string) error {
			if s == "stream" && c.damage {
				if err := os.WriteFile(temps(t, dir)[0], []byte("dat?"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			return nil
		}
		_, err := l.Receive(ctx, testDay+"/A.JPG", c.size, digestOf("data"), nil, c.body)
		if !errors.Is(err, pics.ErrMismatch) {
			t.Error(c.name, err)
		}
		if read(t, dir, testDay+"/A.JPG") != "<absent>" || len(temps(t, dir)) != 0 {
			t.Error(c.name, "something was left behind")
		}
	}
}

func TestExistingRecorded(t *testing.T) {
	l, dir := newLibrary(t)
	if _, err := existing(l, "A.JPG", "data"); !errors.Is(err, pics.ErrNotFound) {
		t.Error("absent:", err)
	}
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	found, err := existing(l, "A.JPG", "data")
	if err != nil || !found.Recorded() {
		t.Fatal(found, err)
	}
	if recorded, err := record(l, found, origin); recorded || err != nil {
		t.Error("present:", recorded, err)
	}
	// The record still matches, but the file has lost a byte.
	write(t, dir, testDay+"/A.JPG", "dat")
	if _, err := existing(l, "A.JPG", "data"); !errors.Is(err, pics.ErrConflict) {
		t.Error("damaged:", err)
	}
}

func TestMissingWithOtherDigest(t *testing.T) {
	l, dir := newLibrary(t)
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, testDay, "A.JPG")); err != nil {
		t.Fatal(err)
	}
	sums := read(t, dir, testDay+"/SHA256SUMS")
	if _, err := l.Receive(ctx, testDay+"/A.JPG", 4, digestOf("DATA"), nil, unread(t)); !errors.Is(err, pics.ErrConflict) {
		t.Fatal(err)
	}
	if got := read(t, dir, testDay+"/SHA256SUMS"); got != sums {
		t.Errorf("the record changed: %q", got)
	}
	if err := put(l, "A.JPG", "data"); err != nil || read(t, dir, testDay+"/A.JPG") != "data" {
		t.Error("restore:", err)
	}
}

// The file size limit holds for a whole process, so the test has one of its own:
// the test log of the main one would hit it.
func TestWriteError(t *testing.T) {
	if os.Getenv(childDir) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWriteError$")
		cmd.Env = append(os.Environ(), childDir+"=-")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	l, dir := newLibrary(t)
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	// Larger than the limit, so that writing it again fails too.
	write(t, dir, testDay+"/.pics", dayHead+"# "+strings.Repeat("x", 1<<20)+"\n")
	before := snapshot(t, filepath.Join(dir, testDay))
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	// A file size limit makes a write fail part way, as a full disk does.
	limit.Cur = 1 << 20
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if _, err := receive(l, "B.JPG", strings.Repeat("x", 2<<20)); !errors.Is(err, syscall.EFBIG) {
		t.Fatal("upload:", err)
	}
	if err := l.Update(ctx, func(tx *Tx) error { return tx.SetRating(testDay, "A", "1") }); !errors.Is(err, syscall.EFBIG) {
		t.Fatal("rating:", err)
	}
	if after := snapshot(t, filepath.Join(dir, testDay)); after != before {
		t.Errorf("the day changed:\n%.2000s\n%.2000s", before, after)
	}
}

func TestPathEscape(t *testing.T) {
	l, dir := newLibrary(t)
	data := digestOf("data")
	for _, p := range []string{"../x.JPG", "/etc/x.JPG", testDay + "/../../../../x.JPG", testDay + "/.pics", testDay + "/SHA256SUMS", testDay + `/a\b.JPG`} {
		if _, err := l.Receive(ctx, p, 4, data, nil, unread(t)); !errors.Is(err, pics.ErrInvalid) {
			t.Error("receive", p, err)
		}
		if _, err := l.Existing(ctx, p, 4, data); !errors.Is(err, pics.ErrInvalid) {
			t.Error("existing", p, err)
		}
		if _, err := l.OpenFile(p); !errors.Is(err, pics.ErrInvalid) {
			t.Error("open", p, err)
		}
	}
	for _, p := range []string{"..", "../x", "/tmp"} {
		if _, err := l.Day(p); !errors.Is(err, pics.ErrInvalid) {
			t.Error("day", p, err)
		}
		if err := l.Verify(ctx, p, nil); !errors.Is(err, pics.ErrInvalid) {
			t.Error("verify", p, err)
		}
		if err := ensure(l, p, "d"); !errors.Is(err, pics.ErrInvalid) {
			t.Error("collection", p, err)
		}
		if err := ensure(l, "c", p); !errors.Is(err, pics.ErrInvalid) {
			t.Error("day name", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "c")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("something was created", err)
	}
}

// The links stay inside the library, so os.Root alone would follow them.
func TestSymlinkParent(t *testing.T) {
	l, dir := newLibrary(t)
	if err := put(l, "A.JPG", "data"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, testDay+"/"+stale, "old")
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	link("kampinos", "2026/linked")           // a parent
	link("14950121", "2026/kampinos/day")     // the day
	link("A.JPG", testDay+"/B.JPG")           // the file
	link("kampinos/14950121", "2026/nowhere") // a parent of nothing yet
	before := snapshot(t, filepath.Join(dir, testDay))
	for _, p := range []string{"2026/linked/14950121/A.JPG", "2026/kampinos/day/A.JPG", testDay + "/B.JPG"} {
		if _, err := l.OpenFile(p); !errors.Is(err, pics.ErrInvalid) {
			t.Error("open", p, err)
		}
		if _, err := l.Existing(ctx, p, 4, digestOf("data")); !errors.Is(err, pics.ErrInvalid) {
			t.Error("existing", p, err)
		}
		if _, err := l.Receive(ctx, p, 4, digestOf("data"), nil, unread(t)); !errors.Is(err, pics.ErrInvalid) {
			t.Error("receive", p, err)
		}
	}
	for _, c := range [][2]string{{"2026/linked", "14950121"}, {"2026/kampinos", "day"}, {"2026/nowhere/c", "d"}} {
		if err := ensure(l, c[0], c[1]); !errors.Is(err, pics.ErrInvalid) {
			t.Error("ensure", c, err)
		}
	}
	if after := snapshot(t, filepath.Join(dir, testDay)); after != before {
		t.Errorf("the day changed:\n%s\n%s", before, after)
	}
}
