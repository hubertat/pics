package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hubertat/pics"
)

var (
	sumsA = strings.Repeat("a1", 32)
	sumsB = strings.Repeat("b2", 32)
)

func TestSums(t *testing.T) {
	got, err := parseSums([]byte(strings.ToUpper(sumsB) + " *b c.NEF\n" + sumsA + "  a.JPG\n"))
	want := map[string]pics.Digest{"a.JPG": pics.Digest(sumsA), "b c.NEF": pics.Digest(sumsB)}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	text := sumsA + "  a.JPG\n" + sumsB + "  b c.NEF\n"
	if out := formatSums(got); string(out) != text {
		t.Errorf("formatted %q, want %q", out, text)
	}
}

func TestSumsMalformed(t *testing.T) {
	good := sumsA + "  a.JPG\n"
	for _, bad := range []string{
		"",
		"# comment",
		sumsA[:62] + "  b.JPG",
		sumsA + " b.JPG",
		sumsA + "\tb.JPG",
		sumsA + "  ",
		sumsA + "  dir/b.JPG",
		sumsA + "  .pics",
		sumsA + "  b.JPG\r",
		sumsB + "  a.JPG",
	} {
		_, err := parseSums([]byte(good + bad + "\n"))
		if !errors.Is(err, pics.ErrMalformed) || !strings.HasPrefix(err.Error(), "line 2:") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestSumsAcceptedByShasum(t *testing.T) {
	tool, err := exec.LookPath("sha256sum")
	args := []string{"-c", "SHA256SUMS"}
	if err != nil {
		if tool, err = exec.LookPath("shasum"); err != nil {
			t.Skip("neither sha256sum nor shasum")
		}
		args = append([]string{"-a", "256"}, args...)
	}
	dir := t.TempDir()
	m := map[string]pics.Digest{}
	for _, name := range []string{"DSC_0123.JPG", "a  b ó?%.mp4", "*star", "-dash"} {
		sum := sha256.Sum256([]byte(name))
		m[name] = pics.Digest(hex.EncodeToString(sum[:]))
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), formatSums(m), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tool, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil || strings.Count(string(out), ": OK") != len(m) {
		t.Errorf("%s: %v\n%s", tool, err, out)
	}
}
