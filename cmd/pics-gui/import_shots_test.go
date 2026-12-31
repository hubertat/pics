package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/hubertat/pics"
	"github.com/hubertat/pics/app"
)

// slowVerify reports the first results and then waits.
type slowVerify struct {
	*testTarget
	hold chan struct{}
}

func (v slowVerify) Verify(ctx context.Context, path string, report func(pics.Check) error) error {
	for _, c := range []pics.Check{{Path: path + "/14950121/DSC_0143.ARW", Status: "ok"},
		{Path: path + "/14950121/DSC_0131.JPG", Status: "changed"}, {Path: path + "/14950121/DSC_0144.ARW", Status: "ok"}} {
		report(c)
	}
	waitFor(ctx, v.hold)
	report(pics.Check{Path: path + "/14950122/DSC_0302.JPG", Status: "missing"})
	return nil
}

// TestImportShots renders each step into the directory that PICS_SHOTS names.
func TestImportShots(t *testing.T) {
	out := os.Getenv("PICS_SHOTS")
	if out == "" {
		t.Skip("PICS_SHOTS names no directory")
	}
	there := map[string]string{"14950121/DSC_0001.JPG": "one", "14950122/DSC_0302.JPG": "theirs",
		"14950122/DSC_0303.JPG": "jpeg303", "14950122/DSC_0304.JPG": "four", "other/X.JPG": "elsewhere"}
	card := map[string]string{"DCIM/14950121/DSC_0001.JPG": "one", "DCIM/14950122/DSC_0302.JPG": "mine",
		"DCIM/14950122/DSC_0302.ARW": "raw302", "DCIM/14950122/DSC_0303.JPG": "jpeg303",
		"DCIM/14950122/DSC_0303.ARW": "raw303", "DCIM/14950122/DSC_0304.JPG": "four",
		"DCIM/14950122/DSC_0305.JPG": "elsewhere", "DCIM/14950122/DSC_0306.ARW": strings.Repeat("x", 9000),
		"DCIM/14950122/C0001.MP4": "video", "PRIVATE/M4ROOT/CLIP/C0002.MP4": "clip"}
	for _, n := range []string{"10", "11", "12", "13", "14"} {
		card["DCIM/14950121/DSC_00"+n+".ARW"] = strings.Repeat(n, 4000)
	}
	tg := testLibrary(t, there)
	tg.inventory, tg.before = make(chan struct{}), make(chan struct{})
	w, s, sc := importing(t, tg, card)
	sc.card, sc.path, sc.name = "/Volumes/CAMERA", "2025-01-kampinos", "Kampinos"
	real := filepath.Join(t.TempDir(), "CAMERA")
	writeTree(t, real, card)
	shoot(t, w, out, "import-form", 1)

	sc.card, sc.collection = real, "trip"
	sc.lists = []pics.CollectionInfo{{Path: "trip", Title: "Kampinos"}}
	press(w, gui.KeyEnter)
	until(t, w, func() bool { return sc.prog.what == "reading the inventory" })
	sc.card, sc.prog = "/Volumes/CAMERA", progress{"comparing", "DCIM/14950121/DSC_0014.ARW", 12_100_000_000, 34_000_000_000}
	s.job.done, s.job.total = sc.prog.done, sc.prog.total
	shoot(t, w, out, "import-comparing", 1)
	close(tg.inventory)
	until(t, w, func() bool { return sc.step == stepPlan })
	sc.card, sc.dir = "/Volumes/CAMERA", "/Volumes/CAMERA"
	sc.sel = len(sc.rows) - 1
	shoot(t, w, out, "import-plan", 1)

	clickID(t, w, "import-copy")
	until(t, w, func() bool { return sc.prog.what == "sending" })
	sc.prog = progress{"sending", "DCIM/14950121/DSC_0012.ARW", 3_100_000_000, 7_900_000_000}
	shoot(t, w, out, "import-copying", 1)
	close(tg.before)
	until(t, w, func() bool { return sc.step == stepDone })
	shoot(t, w, out, "import-end-missing", 1)

	tg.before = nil
	w, _, sc = importing(t, tg, map[string]string{"14950123/A.JPG": "a", "14950123/B.ARW": "bb"})
	compared(t, w, sc)
	copied(t, w, sc)
	shoot(t, w, out, "import-end-good", 1)

	// The smallest window, a long card path, and every kind of count.
	tg = testLibrary(t, map[string]string{"d1/SAME.JPG": "theirs", "d1/OLD.JPG": "old", "d2/R.JPG": "r", "x/E.JPG": "elsewhere"})
	writeTree(t, filepath.Dir(filepath.Dir(filepath.Dir(fileOf(t, tg, "trip/d1/OLD.JPG")))), map[string]string{"trip/d2/SHA256SUMS": ""})
	long := filepath.Join(t.TempDir(), strings.Repeat("Backup of the second camera card/", 4))
	writeTree(t, long, map[string]string{"d1/SAME.JPG": "mine", "d1/OLD.JPG": "old", "d1/E.JPG": "elsewhere",
		"d1/N.JPG": "n", "d2/R.JPG": "r", "MISC/X.MP4": "video"})
	w, _, sc = importing(t, tg, nil)
	w.EventFn(&gui.Event{Type: gui.EventResized, WindowWidth: 900, WindowHeight: 600})
	sc.card, sc.collection = long, "trip"
	shoot(t, w, out, "import-narrow-form", 1)
	compared(t, w, sc)
	shoot(t, w, out, "import-narrow-plan", 1)
	copied(t, w, sc)
	shoot(t, w, out, "import-narrow-end", 1)

	hold := make(chan struct{})
	w, s, _ = importing(t, tg, nil)
	s.dial = func() (app.Importer, func() error, error) {
		return slowVerify{tg, hold}, func() error { return nil }, nil
	}
	s.screens = []screen{&below{path: "trip"}}
	press(w, gui.KeyV)
	v := s.screens[len(s.screens)-1].(*verifyScreen)
	until(t, w, func() bool { return v.got.total == 3 })
	shoot(t, w, out, "verify-running", 1)
	shoot(t, w, out, "verify-quit", 1, func() { // a dialog keeps its colours
		w.DialogDismiss()
		gui.DispatchCloseRequest(w)
	})
	press(w, gui.KeyEscape)
	close(hold)
	until(t, w, func() bool { return !v.running })
	shoot(t, w, out, "verify-end", 1)
}
