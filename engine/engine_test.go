package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var quiet = func(int, int, string) {}

func setup(t *testing.T) *Engine {
	t.Helper()
	t.Parallel()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, apps := filepath.Join(root, "home"), filepath.Join(root, "Applications")
	os.MkdirAll(home, 0o755)
	os.MkdirAll(apps, 0o755)
	e, err := New(home, []string{apps})
	if err != nil {
		t.Fatal(err)
	}
	e.Run = func(string, ...string) (string, error) { return "", nil }
	return e
}

func put(t *testing.T, e *Engine, rel string, kb int, age time.Duration) string {
	t.Helper()
	p := rel
	if !filepath.IsAbs(p) {
		p = e.in(rel)
	}
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(strings.Repeat("x", kb*1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	w := time.Now().Add(-age)
	os.Chtimes(p, w, w)
	return p
}

func app(t *testing.T, e *Engine, name, id string) string {
	p := filepath.Join(e.AppDirs[0], name+".app")
	f := put(t, e, filepath.Join(p, "Contents/Info.plist"), 1, 0)
	os.WriteFile(f, []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>`+id+`</string></dict></plist>`), 0o644)
	return p
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func junkPaths(r *JunkResult) map[string]*Item {
	m := map[string]*Item{}
	for _, c := range r.Categories {
		for _, i := range c.Items {
			m[i.Path] = i
		}
	}
	return m
}

func TestGuard(t *testing.T) {
	e := setup(t)
	bad := []string{
		put(t, e, "Library/Keychains/login.keychain-db", 1, 0),
		put(t, e, "Library/Mail/V10/x", 1, 0),
		put(t, e, "Library/Mobile Documents/doc", 1, 0),
		put(t, e, ".ssh/id", 1, 0),
		put(t, e, ".zshrc", 1, 0),
		put(t, e, "Pictures/Photos Library.photoslibrary/originals/a.jpg", 1, 0),
		put(t, e, "Library/Application Support/Rinse/Held/1/manifest.json", 1, 0),
		filepath.Dir(put(t, e, "Documents/a", 1, 0)),
		e.in("Library/Application Support"), e.in("Library"), e.Home, "/", "/etc/passwd", "relative",
		e.Home + "/Documents/../.ssh/id",
		filepath.Join(app(t, e, "A", "com.a.a"), "Contents/Info.plist"),
		e.AppDirs[0],
	}
	os.Symlink(e.in("Library/Keychains"), e.in("Documents/link"))
	bad = append(bad, e.in("Documents/link/login.keychain-db"))
	for _, p := range bad {
		if e.guard(p) == nil {
			t.Errorf("guard allowed %s", p)
		}
	}
	for _, p := range []string{e.in("Documents/a"), put(t, e, "movie.mov", 1, 0), put(t, e, "Library/Caches/com.x.y/f", 1, 0), filepath.Join(e.AppDirs[0], "A.app")} {
		if err := e.guard(p); err != nil {
			t.Errorf("guard refused %s: %v", p, err)
		}
	}
}

func TestJunkSelection(t *testing.T) {
	e := setup(t)
	chrome := filepath.Dir(put(t, e, "Library/Caches/Google/Chrome/a", 8, 0))
	spot := filepath.Dir(put(t, e, "Library/Caches/com.spotify.client/a", 8, 0))
	put(t, e, "Library/Caches/JetBrains/IntelliJ/LocalHistory/a", 8, 0)
	put(t, e, "Library/Caches/pypoetry/virtualenvs/p/a", 8, 0)
	put(t, e, "Library/Caches/com.apple.bird/a", 8, 0)
	backup := filepath.Dir(put(t, e, "Library/Application Support/MobileSync/Backup/dev1/a", 8, 0))
	trash := put(t, e, ".Trash/old.txt", 8, 0)
	oldDmg := put(t, e, "Downloads/old.dmg", 8, 30*day)
	newDmg := put(t, e, "Downloads/new.dmg", 8, day)
	os.Symlink(e.in("Documents"), e.in("Library/Caches/com.link.x"))
	path := app(t, e, "Google Chrome", "com.google.Chrome")
	e.Run = func(n string, a ...string) (string, error) {
		if n == "ps" {
			return path + "/Contents/MacOS/Google Chrome\n", nil
		}
		return "", nil
	}
	m := junkPaths(e.Junk(nil))
	if m[chrome] == nil || m[chrome].Selected || m[chrome].Warning == "" {
		t.Error("cache of an open app must be listed, unticked, with a warning")
	}
	if m[spot] == nil || !m[spot].Selected {
		t.Error("ordinary cache should be ticked")
	}
	if m[backup] == nil || m[backup].Selected || m[oldDmg] == nil || m[oldDmg].Selected {
		t.Error("review items must be listed and unticked")
	}
	if m[trash] == nil || m[trash].Selected || !m[trash].Forever {
		t.Error("trash must be unticked and marked permanent")
	}
	if m[newDmg] != nil {
		t.Error("recent installer listed")
	}
	for p := range m {
		if strings.Contains(p, "JetBrains") || strings.Contains(p, "pypoetry") || strings.Contains(p, "com.apple.") || strings.Contains(p, "com.link") {
			t.Errorf("should not be offered: %s", p)
		}
	}
}

func TestHoldRestorePurge(t *testing.T) {
	e := setup(t)
	f := put(t, e, "Library/Caches/com.x.y/a", 8, 0)
	dir := filepath.Dir(f)
	it := junkPaths(e.Junk(nil))[dir]
	r, err := e.Remove([]string{it.ID, "nonsense"}, false)
	if err != nil || len(r.Removed) != 1 || len(r.Failed) != 1 || exists(dir) {
		t.Fatalf("hold: %+v %v", r, err)
	}
	put(t, e, "Library/Caches/com.x.y/new", 4, 0) // the app rebuilt its cache meanwhile
	if rr, err := e.Restore(r.Batch); err != nil || len(rr.Failed) != 0 {
		t.Fatal(rr, err)
	}
	if !exists(e.in("Library/Caches/com.x.y/new")) || len(e.Batches()) != 0 {
		t.Error("restore must not overwrite, and must clear the batch")
	}
	if m, _ := filepath.Glob(e.in("Library/Caches/com.x.y (restored 1)/a")); len(m) != 1 {
		t.Error("restored copy missing")
	}
	it = junkPaths(e.Junk(nil))[dir]
	r, _ = e.Remove([]string{it.ID}, false)
	e.PurgeExpired()
	if len(e.Batches()) != 1 {
		t.Fatal("purged too early")
	}
	e.Now = func() time.Time { return time.Now().Add(HoldFor + time.Hour) }
	e.PurgeExpired()
	if len(e.Batches()) != 0 {
		t.Error("expired batch kept")
	}
}

func TestDeleteNowReadOnlyTree(t *testing.T) {
	e := setup(t)
	f := put(t, e, "go/pkg/mod/pkg/a.go", 8, 0)
	os.Chmod(filepath.Dir(f), 0o555)
	it := junkPaths(e.Junk(nil))[e.in("go/pkg/mod")]
	r, err := e.Remove([]string{it.ID}, true)
	if err != nil || r.Freed == 0 || exists(e.in("go/pkg/mod")) || len(e.Batches()) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSwappedAfterScan(t *testing.T) {
	e := setup(t)
	d := filepath.Dir(put(t, e, "Library/Caches/com.x.y/a", 8, 0))
	it := junkPaths(e.Junk(nil))[d]
	keep := put(t, e, "Documents/precious/a", 8, 0)
	os.RemoveAll(d)
	os.Symlink(filepath.Dir(keep), d)
	r, _ := e.Remove([]string{it.ID}, true)
	if len(r.Failed) != 1 || !exists(keep) {
		t.Fatal("followed a swapped link")
	}
}

func TestDuplicatesKeepOne(t *testing.T) {
	e := setup(t)
	a := put(t, e, "Pictures/trip.mov", 1500, 90*day)
	b := put(t, e, "Downloads/trip.mov", 1500, day)
	c := put(t, e, "Pictures/trip (1).mov", 1500, 100*day)
	put(t, e, "Pictures/other.mov", 1501, 0)
	os.Link(a, e.in("Pictures/hardlink.mov"))
	idx, err := e.Index(context.Background(), quiet)
	if err != nil || len(idx.Dups) != 1 || len(idx.Dups[0].Items) != 3 {
		t.Fatalf("%+v %v", idx, err)
	}
	keep := idx.Dups[0].Items[0].Path
	if keep != a && keep != e.in("Pictures/hardlink.mov") {
		t.Errorf("suggested keeping %s", keep)
	}
	var ids []string
	for _, i := range idx.Dups[0].Items {
		ids = append(ids, i.ID)
	}
	if r, _ := e.Remove(ids, true); len(r.Removed) != 0 || !exists(b) || !exists(c) {
		t.Error("removed every copy")
	}
	if r, _ := e.Remove(ids[1:], true); len(r.Removed) != 2 {
		t.Errorf("%+v", r)
	}
	if r, _ := e.Remove(ids[:1], true); len(r.Removed) != 0 || !exists(keep) {
		t.Error("removed the last copy in a second pass")
	}
}

func TestIndexMapAndProjects(t *testing.T) {
	e := setup(t)
	put(t, e, "code/old/package.json", 1, 200*day)
	old := e.in("code/old/node_modules")
	put(t, e, "code/old/node_modules/x/a.js", 2000, 200*day)
	put(t, e, "code/new/package.json", 1, day)
	put(t, e, "code/new/node_modules/x/a.js", 2000, 200*day)
	put(t, e, "Movies/big.mov", 60<<10, 0)
	idx, _ := e.Index(context.Background(), quiet)
	if len(idx.Projects) != 1 || idx.Projects[0].Path != old {
		t.Errorf("projects %+v", idx.Projects)
	}
	if len(idx.Large) != 1 || len(idx.Dups) != 0 {
		t.Errorf("large %v dups %v", idx.Large, idx.Dups)
	}
	v, err := e.Map("")
	var sum int64
	for _, x := range v.Entries {
		sum += x.Size
	}
	if err != nil || sum != v.Size || v.Entries[0].Name != "Movies" {
		t.Errorf("map %+v %v", v, err)
	}
	if _, err := e.Map("../.."); err == nil {
		t.Error("map escaped")
	}
}

func TestApps(t *testing.T) {
	e := setup(t)
	app(t, e, "Chat", "com.acme.chat")
	app(t, e, "Chat Beta", "com.acme.chat.beta")
	own := put(t, e, "Library/Preferences/com.acme.chat.plist", 4, 0)
	beta := put(t, e, "Library/Preferences/com.acme.chat.beta.plist", 4, 0)
	named := filepath.Dir(put(t, e, "Library/Application Support/Chat/db", 4, 0))
	orphan := filepath.Dir(put(t, e, "Library/Application Support/com.gone.tool/db", 4, 200*day))
	put(t, e, "Library/Application Support/com.acme.helper/db", 4, 200*day)
	put(t, e, "Library/Application Support/com.recent.tool/db", 4, day)
	r := e.Apps(quiet)
	for _, a := range r.Apps {
		got := map[string]bool{}
		for _, x := range a.Extras {
			got[x.Path] = true
			if x.Path == named && x.Selected {
				t.Error("name-only match ticked")
			}
		}
		if a.Name == "Chat" && (!got[own] || got[beta] || !got[named]) {
			t.Errorf("chat extras %v", got)
		}
	}
	if len(r.Apps) != 2 || len(r.Orphans) != 1 || r.Orphans[0].Path != orphan || r.Orphans[0].Selected {
		t.Errorf("apps %d orphans %+v", len(r.Apps), r.Orphans)
	}
}

func TestSystemParsers(t *testing.T) {
	e := setup(t)
	dir := filepath.Dir(put(t, e, "la/x.plist", 1, 0))
	os.WriteFile(filepath.Join(dir, "x.plist"), []byte(`<plist version="1.0"><dict><key>Label</key><string>com.gone.up</string><key>ProgramArguments</key><array><string>/nope/up</string></array><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict></dict></plist>`), 0o644)
	e.Run = func(n string, a ...string) (string, error) {
		switch n + " " + a[0] {
		case "launchctl print-disabled":
			return "disabled services = {\n\t\"com.gone.up\" => disabled\n}", nil
		case "ioreg -rn":
			return `"CycleCount" = 212` + "\n" + `"DesignCapacity" = 5000` + "\n" + `"AppleRawMaxCapacity" = 4400`, nil
		case "ps -axo":
			return " 1.5 2048 /Applications/A B.app/Contents/MacOS/A B\n 2,5 1024 /Applications/A B.app/Contents/Frameworks/H.app/Contents/MacOS/H\n", nil
		case "sysctl -n":
			return map[string]string{"hw.memsize": "17179869184", "vm.loadavg": "{ 2.10 1.9 1.8 }", "vm.swapusage": "total = 2048.00M  used = 512.00M  free = 1M", "kern.boottime": "{ sec = 1700000000, usec = 0 } Tue"}[a[1]], nil
		}
		return "", fmt.Errorf("unexpected %s", n)
	}
	s := e.startupFrom(map[string]string{"you": dir})
	if len(s) != 1 || s[0].Enabled || !s[0].Missing || !s[0].KeepOpen {
		t.Errorf("%+v", s[0])
	}
	run := e.Run
	e.Run = func(n string, a ...string) (string, error) {
		if n == "vm_stat" {
			return "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages active:  100.\nPages wired down:  50.\nPages occupied by compressor:  10.\n", nil
		}
		return run(n, a...)
	}
	h := e.Health()
	if h.Capacity != 88 || h.Cycles != 212 || h.MemUsed != 160*16384 || h.SwapUsed != 512<<20 || h.Load != 2.1 || h.Boot.Unix() != 1700000000 {
		t.Errorf("%+v", h)
	}
	if len(h.Procs) != 1 || h.Procs[0].Name != "A B" || h.Procs[0].CPU != 4 || h.Procs[0].Mem != 3072*1024 {
		t.Errorf("%+v", h.Procs)
	}
}
