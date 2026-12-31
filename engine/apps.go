package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"howett.net/plist"
)

type App struct {
	Item
	BundleID string     `json:"bundleId"`
	Version  string     `json:"version"`
	Icon     string     `json:"icon,omitempty"`
	Running  bool       `json:"running"`
	LastUsed *time.Time `json:"lastUsed"`
	Extras   []*Item    `json:"extras"`
	Total    int64      `json:"total"`
}

type AppsResult struct {
	Apps    []*App  `json:"apps"`
	Orphans []*Item `json:"orphans"`
}

type bundleInfo struct {
	ID    string `plist:"CFBundleIdentifier"`
	Name  string `plist:"CFBundleName"`
	Disp  string `plist:"CFBundleDisplayName"`
	Short string `plist:"CFBundleShortVersionString"`
	Icon  string `plist:"CFBundleIconFile"`
}

func readInfo(app string) (bundleInfo, bool) {
	var b bundleInfo
	data, err := os.ReadFile(filepath.Join(app, "Contents/Info.plist"))
	if err != nil {
		return b, false
	}
	_, err = plist.Unmarshal(data, &b)
	return b, err == nil && validBundleID.MatchString(b.ID)
}

var validBundleID = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)+$`)

// appPaths lists installed apps, looking one folder deep as in /Applications/Utilities.
func (e *Engine) appPaths() []string {
	var out []string
	for _, dir := range e.AppDirs {
		for _, pat := range []string{"*.app", "*/*.app"} {
			m, _ := filepath.Glob(filepath.Join(dir, pat))
			for _, p := range m {
				if !strings.Contains(strings.TrimSuffix(p, ".app"), ".app/") {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// appNames maps lower-case bundle IDs to the names people know.
func (e *Engine) appNames() map[string]string {
	m := map[string]string{}
	for _, p := range e.appPaths() {
		if b, ok := readInfo(p); ok {
			m[strings.ToLower(b.ID)] = strings.TrimSuffix(filepath.Base(p), ".app")
		}
	}
	return m
}

// runningApps holds the lower-case bundle ID and name of every open app.
func (e *Engine) runningApps() map[string]bool {
	m := map[string]bool{}
	out, _ := e.Run("ps", "-axo", "comm=")
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, ".app/")
		if i < 0 {
			continue
		}
		app := strings.TrimSpace(line[:i+4])
		name := strings.ToLower(strings.TrimSuffix(filepath.Base(app), ".app"))
		if m[name] {
			continue
		}
		m[name] = true
		if b, ok := readInfo(app); ok {
			m[strings.ToLower(b.ID)] = true
		}
	}
	return m
}

// Where apps leave files. %s is the bundle ID.
var idPlaces = []string{
	"Library/Application Support/%s", "Library/Caches/%s", "Library/Containers/%s", "Library/Preferences/%s.plist",
	"Library/Saved Application State/%s.savedState", "Library/HTTPStorages/%s", "Library/HTTPStorages/%s.binarycookies",
	"Library/WebKit/%s", "Library/Logs/%s", "Library/Application Scripts/%s", "Library/Cookies/%s.binarycookies",
	"Library/LaunchAgents/%s.plist",
}

func (e *Engine) extras(id, name string, sharedName bool) []*Item {
	out := []*Item{}
	add := func(path string, exact bool) {
		if _, err := os.Lstat(path); err != nil {
			return
		}
		u := measure(path)
		it := Item{Path: path, Size: u.size, Files: u.files, Modified: u.newest, Selected: exact}
		if !exact {
			it.Warning = "Matched by name only. Check that it belongs to this app."
		}
		if r := e.register(it); r != nil {
			out = append(out, r)
		}
	}
	for _, p := range idPlaces {
		add(e.in(strings.Replace(p, "%s", id, 1)), true)
	}
	// Group containers look like TEAMID.bundle.id or group.bundle.id.
	groups, _ := os.ReadDir(e.in("Library/Group Containers"))
	for _, g := range groups {
		if strings.HasSuffix(strings.ToLower(g.Name()), "."+strings.ToLower(id)) {
			add(e.in("Library/Group Containers/"+g.Name()), true)
		}
	}
	if !sharedName && name != "" && name != id && !strings.ContainsAny(name, "/*") && name != "Rinse" {
		for _, d := range []string{"Application Support", "Caches", "Logs"} {
			add(e.in("Library/"+d+"/"+name), false)
		}
	}
	return out
}

func (e *Engine) Apps(progress func(done, total int, label string)) *AppsResult {
	paths := e.appPaths()
	open := e.runningApps()
	res := &AppsResult{Apps: []*App{}, Orphans: []*Item{}}
	installed := map[string]bool{}
	nameCount := map[string]int{}
	for _, p := range paths {
		nameCount[filepath.Base(p)]++
		if b, ok := readInfo(p); ok {
			installed[strings.ToLower(b.ID)] = true
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	done := 0
	for _, p := range paths {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			base := strings.TrimSuffix(filepath.Base(p), ".app")
			mu.Lock()
			done++
			progress(done, len(paths), base)
			mu.Unlock()
			b, ok := readInfo(p)
			if !ok || strings.HasPrefix(strings.ToLower(b.ID), "com.apple.") || base == "Rinse" {
				return
			}
			u := measure(p)
			it := e.register(Item{Path: p, Name: base, Size: u.size, Files: u.files})
			if it == nil {
				return
			}
			a := &App{Item: *it, BundleID: b.ID, Version: b.Short, Icon: iconFor(p, b.Icon)}
			a.Running = open[strings.ToLower(b.ID)]
			a.LastUsed = e.lastUsed(p)
			a.Extras = e.extras(b.ID, base, nameCount[filepath.Base(p)] > 1)
			a.Total = a.Size
			for _, x := range a.Extras {
				if x.Selected {
					a.Total += x.Size
				}
			}
			mu.Lock()
			res.Apps = append(res.Apps, a)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Slice(res.Apps, func(i, j int) bool { return res.Apps[i].Total > res.Apps[j].Total })
	res.Orphans = e.orphans(installed)
	return res
}

func (e *Engine) lastUsed(app string) *time.Time {
	out, err := e.Run("mdls", "-raw", "-name", "kMDItemLastUsedDate", app)
	if err != nil {
		return nil
	}
	t, err := time.Parse("2006-01-02 15:04:05 -0700", strings.TrimSpace(out))
	if err != nil {
		return nil
	}
	return &t
}

func vendor(id string) string {
	p := strings.SplitN(strings.ToLower(id), ".", 3)
	if len(p) < 3 {
		return strings.ToLower(id)
	}
	return p[0] + "." + p[1]
}

// orphans finds files named after a bundle ID when no app from that maker is installed
// and nothing in them has changed for 90 days. They are never ticked by default.
func (e *Engine) orphans(installed map[string]bool) []*Item {
	vendors := map[string]bool{"com.apple": true, "group.com": true}
	for id := range installed {
		vendors[vendor(id)] = true
	}
	out := []*Item{}
	for _, place := range []struct{ dir, suffix string }{
		{"Application Support", ""}, {"Containers", ""}, {"Caches", ""}, {"HTTPStorages", ""},
		{"WebKit", ""}, {"Saved Application State", ".savedState"},
	} {
		ents, _ := os.ReadDir(e.in("Library/" + place.dir))
		for _, d := range ents {
			if !strings.HasSuffix(d.Name(), place.suffix) {
				continue
			}
			id := strings.TrimSuffix(d.Name(), place.suffix)
			if !d.IsDir() || !validBundleID.MatchString(id) || strings.Count(id, ".") < 2 || vendors[vendor(id)] {
				continue
			}
			p := e.in("Library/" + place.dir + "/" + d.Name())
			u := measure(p)
			if u.size == 0 || e.Now().Sub(u.newest) < 90*day {
				continue
			}
			if it := e.register(Item{Path: p, Name: id, Size: u.size, Files: u.files, Modified: u.newest, Note: place.dir}); it != nil {
				out = append(out, it)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// iconFor pulls a ready-made PNG out of an app's .icns file.
func iconFor(app, name string) string {
	if name == "" {
		name = "AppIcon"
	}
	name = filepath.Base(name)
	if filepath.Ext(name) != ".icns" {
		name += ".icns"
	}
	f := filepath.Join(app, "Contents/Resources", name)
	if st, err := os.Stat(f); err != nil || st.Size() > 8<<20 {
		return ""
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return ""
	}
	if img := icnsPNG(data); img != nil {
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)
	}
	return ""
}

func icnsPNG(data []byte) []byte {
	if len(data) < 8 || string(data[:4]) != "icns" {
		return nil
	}
	found := map[string][]byte{}
	for p := 8; p+8 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[p+4:]))
		if n < 8 || p+n > len(data) {
			break
		}
		if body := data[p+8 : p+n]; bytes.HasPrefix(body, []byte("\x89PNG")) {
			found[string(data[p:p+4])] = body
		}
		p += n
	}
	for _, t := range []string{"ic12", "ic07", "ic13", "ic08", "ic11", "ic09", "ic14"} {
		if found[t] != nil {
			return found[t]
		}
	}
	return nil
}
