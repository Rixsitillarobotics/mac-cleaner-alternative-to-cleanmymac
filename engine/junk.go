package engine

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Category struct {
	ID    string  `json:"id"`
	Title string  `json:"title"`
	About string  `json:"about"`
	Items []*Item `json:"items"`
}

type rule struct {
	cat, glob, name, note, warning string
	app                            string // bundle ID or app name; if it is open, the item is left unticked
	review                         bool
	older                          time.Duration
}

const day = 24 * time.Hour

var categories = []Category{
	{ID: "apps", Title: "App caches", About: "Copies apps keep to load faster. They are rebuilt when the app next needs them, so the first launch afterwards may be slower."},
	{ID: "browsers", Title: "Browser caches", About: "Saved copies of web pages and images. Your history, passwords, bookmarks and logins are not touched."},
	{ID: "logs", Title: "Logs", About: "Diagnostic text that apps write. Useful only if you are chasing a problem with one of them."},
	{ID: "dev", Title: "Developer files", About: "Build output and downloaded packages. Tools rebuild or download them again, which needs time and a connection."},
	{ID: "review", Title: "Worth a look", About: "These can be large, but some may not be replaceable. Nothing here is ticked for you."},
	{ID: "trash", Title: "Trash", About: "Already in your Trash. Removing these is final and they cannot be held for undo."},
}

var rules = []rule{
	{cat: "browsers", glob: "Library/Caches/com.apple.Safari", name: "Safari", app: "com.apple.Safari"},
	{cat: "browsers", glob: "Library/Caches/Google/Chrome", name: "Google Chrome", app: "com.google.Chrome"},
	{cat: "browsers", glob: "Library/Caches/Firefox", name: "Firefox", app: "org.mozilla.firefox"},
	{cat: "browsers", glob: "Library/Caches/BraveSoftware", name: "Brave", app: "com.brave.Browser"},
	{cat: "browsers", glob: "Library/Caches/Microsoft Edge", name: "Microsoft Edge", app: "com.microsoft.edgemac"},
	{cat: "browsers", glob: "Library/Caches/Arc", name: "Arc", app: "company.thebrowser.Browser"},
	{cat: "browsers", glob: "Library/Caches/com.operasoftware.Opera", name: "Opera", app: "com.operasoftware.Opera"},
	{cat: "browsers", glob: "Library/Caches/Vivaldi", name: "Vivaldi", app: "com.vivaldi.Vivaldi"},

	{cat: "dev", glob: "Library/Developer/Xcode/DerivedData", name: "Xcode build data", note: "The next build of each project will be a full one.", app: "com.apple.dt.Xcode"},
	{cat: "dev", glob: "Library/Developer/Xcode/*DeviceSupport", note: "Debug symbols for devices you connected. Xcode copies them again on the next connection.", app: "com.apple.dt.Xcode"},
	{cat: "dev", glob: "Library/Developer/CoreSimulator/Caches", name: "Simulator caches", app: "com.apple.iphonesimulator"},
	{cat: "dev", glob: "Library/Caches/com.apple.dt.Xcode", name: "Xcode cache", app: "com.apple.dt.Xcode"},
	{cat: "dev", glob: "Library/Caches/org.swift.swiftpm", name: "Swift packages"},
	{cat: "dev", glob: "Library/Caches/Homebrew", name: "Homebrew downloads"},
	{cat: "dev", glob: "Library/Caches/CocoaPods", name: "CocoaPods cache"},
	{cat: "dev", glob: "Library/Caches/pip", name: "pip cache"},
	{cat: "dev", glob: "Library/Caches/pypoetry/cache", name: "Poetry cache"},
	{cat: "dev", glob: "Library/Caches/pypoetry/artifacts", name: "Poetry downloads"},
	{cat: "dev", glob: "Library/Caches/Yarn", name: "Yarn cache"},
	{cat: "dev", glob: "Library/Caches/go-build", name: "Go build cache"},
	{cat: "dev", glob: "Library/Caches/node-gyp", name: "node-gyp cache"},
	{cat: "dev", glob: "Library/Caches/electron", name: "Electron downloads"},
	{cat: "dev", glob: "Library/Caches/ms-playwright", name: "Playwright browsers", note: "Run “playwright install” to get them back.", review: true},
	{cat: "dev", glob: "Library/Caches/Cypress", name: "Cypress", note: "Run “cypress install” to get it back.", review: true},
	{cat: "dev", glob: ".npm/_cacache", name: "npm cache"},
	{cat: "dev", glob: ".cache/uv", name: "uv cache"},
	{cat: "dev", glob: ".cache/pip", name: "pip cache"},
	{cat: "dev", glob: ".gradle/caches", name: "Gradle caches"},
	{cat: "dev", glob: ".cargo/registry/cache", name: "Cargo downloads"},
	{cat: "dev", glob: ".cargo/registry/src", name: "Cargo sources"},
	{cat: "dev", glob: "go/pkg/mod", name: "Go modules", review: true, note: "Every Go project downloads its modules again."},
	{cat: "dev", glob: ".m2/repository", name: "Maven repository", review: true, warning: "May hold packages you installed locally that exist nowhere else."},

	{cat: "review", glob: "Library/Application Support/MobileSync/Backup/*", name: "iPhone or iPad backup", warning: "This may be your only backup of that device.", review: true},
	{cat: "review", glob: "Library/Developer/Xcode/Archives/*", warning: "Archives are needed to read crash reports from versions you shipped.", review: true},
	{cat: "review", glob: ".cache/huggingface", name: "Hugging Face models", note: "Models download again when used.", review: true},
	{cat: "review", glob: "Downloads/*.dmg", note: "Installer older than two weeks.", review: true, older: 14 * day},
	{cat: "review", glob: "Downloads/*.pkg", note: "Installer older than two weeks.", review: true, older: 14 * day},
	{cat: "review", glob: "Downloads/*.iso", note: "Disk image older than two weeks.", review: true, older: 14 * day},
	{cat: "review", glob: "Downloads/*.crdownload", note: "Unfinished Chrome download.", review: true, older: 7 * day},
	{cat: "review", glob: "Downloads/*.part", note: "Unfinished Firefox download.", review: true, older: 7 * day},
	{cat: "review", glob: "Downloads/*.download", note: "Unfinished Safari download.", review: true, older: 7 * day},
}

// Folders in ~/Library/Caches the general rule must leave alone.
// JetBrains keeps Local History there, and Poetry keeps live virtualenvs.
var cacheSkip = map[string]bool{"JetBrains": true, "pypoetry": true, "Google": true, "CloudKit": true, "FamilyCircle": true, "GeoServices": true, "PassKit": true}

var electronCaches = []string{"Cache", "Code Cache", "GPUCache", "DawnCache", "CachedData", "CachedExtensionVSIXs"}

type JunkResult struct {
	Categories []Category `json:"categories"`
	Denied     int        `json:"denied"`
}

func (e *Engine) Junk(progress func(done, total int, label string)) *JunkResult {
	type job struct {
		cat  string
		item Item
		app  string
	}
	var jobs []job
	taken := map[string]bool{}
	denied := 0
	add := func(cat string, it Item, app string) {
		if !taken[it.Path] {
			taken[it.Path] = true
			jobs = append(jobs, job{cat, it, app})
		}
	}
	for _, r := range rules {
		paths, _ := filepath.Glob(e.in(r.glob))
		for _, p := range paths {
			if r.older > 0 {
				st, err := os.Lstat(p)
				if err != nil || e.Now().Sub(st.ModTime()) < r.older {
					continue
				}
			}
			add(r.cat, Item{Path: p, Name: r.name, Note: r.note, Warning: r.warning, Selected: !r.review}, r.app)
		}
	}
	list := func(dir string) []os.DirEntry {
		ents, err := os.ReadDir(dir)
		if os.IsPermission(err) {
			denied++
		}
		return ents
	}
	for _, d := range list(e.in("Library/Caches")) {
		n := d.Name()
		if d.IsDir() && !cacheSkip[n] && !strings.HasPrefix(n, "com.apple.") && !strings.HasPrefix(n, ".") && !strings.HasPrefix(n, "rinse") {
			add("apps", Item{Path: e.in("Library/Caches/" + n), Selected: true}, n)
		}
	}
	for _, c := range list(e.in("Library/Containers")) {
		if strings.HasPrefix(c.Name(), "com.apple.") {
			continue
		}
		dir := e.in("Library/Containers/" + c.Name() + "/Data/Library/Caches")
		for _, d := range list(dir) {
			if d.IsDir() {
				add("apps", Item{Path: filepath.Join(dir, d.Name()), Name: c.Name(), Selected: true}, c.Name())
			}
		}
	}
	for _, d := range list(e.in("Library/Application Support")) {
		for _, c := range electronCaches {
			p := e.in("Library/Application Support/" + d.Name() + "/" + c)
			if st, err := os.Lstat(p); err == nil && st.IsDir() {
				add("apps", Item{Path: p, Name: d.Name() + ", " + strings.ToLower(c), Selected: true}, d.Name())
			}
		}
	}
	for _, d := range list(e.in("Library/Logs")) {
		if !strings.HasPrefix(d.Name(), ".") {
			add("logs", Item{Path: e.in("Library/Logs/" + d.Name()), Selected: true}, "")
		}
	}
	for _, d := range list(e.in(".Trash")) {
		if d.Name() != ".DS_Store" {
			add("trash", Item{Path: e.in(".Trash/" + d.Name()), Forever: true}, "")
		}
	}

	open := e.runningApps()
	names := e.appNames()
	out := make([]*Item, len(jobs))
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	sem := make(chan struct{}, 8)
	for i, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			u := measure(j.item.Path)
			mu.Lock()
			done++
			if u.denied > 0 {
				denied++
			}
			if progress != nil {
				progress(done, len(jobs), filepath.Base(j.item.Path))
			}
			mu.Unlock()
			if u.size < 4096 || u.files == 0 {
				return
			}
			it := j.item
			it.Size, it.Files, it.Modified = u.size, u.files, u.newest
			if j.app != "" && open[strings.ToLower(j.app)] {
				it.Selected = false
				it.Warning = "This app is open. Quit it before removing its cache."
			}
			if it.Name == "" {
				it.Name = names[strings.ToLower(filepath.Base(it.Path))]
			} else if n := names[strings.ToLower(it.Name)]; n != "" {
				it.Name = n
			}
			out[i] = e.register(it)
		}()
	}
	wg.Wait()

	res := &JunkResult{Denied: denied}
	for _, c := range categories {
		c.Items = []*Item{}
		for i, j := range jobs {
			if j.cat == c.ID && out[i] != nil {
				c.Items = append(c.Items, out[i])
			}
		}
		sort.SliceStable(c.Items, func(a, b int) bool { return c.Items[a].Size > c.Items[b].Size })
		if len(c.Items) > 0 {
			res.Categories = append(res.Categories, c)
		}
	}
	return res
}
