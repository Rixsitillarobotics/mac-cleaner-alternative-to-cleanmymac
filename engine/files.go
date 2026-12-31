package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	mapFileMin   = 1 << 20
	largeMin     = 50 << 20
	duplicateMin = 1 << 20
	staleProject = 60 * day
)

type Node struct {
	Name  string
	Size  int64
	Files int
	Dirs  []*Node
	Big   []MapEntry
}

type MapEntry struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Files int    `json:"files"`
	Kind  string `json:"kind"` // dir, file, rest
}

type MapView struct {
	Path    string     `json:"path"`
	Size    int64      `json:"size"`
	Files   int        `json:"files"`
	Entries []MapEntry `json:"entries"`
}

type found struct {
	path   string
	size   int64 // length
	blocks int64 // space used
	mtime  time.Time
}

type DupGroup struct {
	Size  int64   `json:"size"`
	Items []*Item `json:"items"`
}

type Index struct {
	root     *Node
	Large    []*Item    `json:"large"`
	Dups     []DupGroup `json:"duplicates"`
	Projects []*Item    `json:"projects"`
	Files    int64      `json:"files"`
	Size     int64      `json:"size"`
	Denied   int64      `json:"denied"`
}

type walker struct {
	e      *Engine
	ctx    context.Context
	sem    chan struct{}
	files  atomic.Int64
	bytes  atomic.Int64
	denied atomic.Int64
	mu     sync.Mutex
	links  map[uint64]bool
	cand   []found
	proj   []found
	dev    uint64
	label  atomic.Value
}

// Folders that are really one document or app. They count towards the map,
// but nothing inside them is offered on its own.
func isPackage(name string) bool {
	low := strings.ToLower(name)
	for _, s := range append([]string{".app", ".bundle", ".framework", ".pages", ".numbers", ".key", ".xcodeproj", ".band", ".sparsebundle", ".rtfd", ".download", ".pvm", ".utm", ".vmwarevm"}, libraryPackages...) {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}

var projectDirs = map[string][]string{
	"node_modules": {"package.json"}, "target": {"Cargo.toml"}, "Pods": {"Podfile"},
	".venv": {"pyproject.toml", "requirements.txt"}, "venv": {"pyproject.toml", "requirements.txt"},
}

func (w *walker) walk(dir, rel string, mine bool) *Node {
	n := &Node{Name: filepath.Base(dir)}
	if w.ctx.Err() != nil {
		return n
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		w.denied.Add(1)
		return n
	}
	w.label.Store(rel)
	names := map[string]bool{}
	var newest time.Time // most recent change to a file beside a dependency folder
	for _, d := range ents {
		names[d.Name()] = true
	}
	var wg sync.WaitGroup
	var pending []string
	for _, d := range ents {
		name := d.Name()
		p := filepath.Join(dir, name)
		info, err := d.Info()
		if err != nil {
			continue
		}
		s, ok := info.Sys().(*syscall.Stat_t)
		if !ok || uint64(s.Dev) != w.dev {
			continue
		}
		if d.IsDir() {
			sub := filepath.Join(rel, name)
			if sub == "Library/CloudStorage" || sub == "Library/Mobile Documents" || dataless(s) {
				continue
			}
			keep := mine && !strings.HasPrefix(name, ".") && !isPackage(name) && !(rel == "" && name == "Library") && name != "node_modules"
			for _, marker := range projectDirs[name] {
				if mine && names[marker] {
					keep = false
					pending = append(pending, p)
					break
				}
			}
			child := &Node{Name: name}
			n.Dirs = append(n.Dirs, child)
			run := func() { *child = *w.walk(p, sub, keep) }
			select {
			case w.sem <- struct{}{}:
				wg.Add(1)
				go func() { defer func() { <-w.sem; wg.Done() }(); run() }()
			default:
				run()
			}
			// A source folder's own date moves when files are added or removed.
			if keep && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		used := int64(s.Blocks) * 512
		if s.Nlink > 1 {
			w.mu.Lock()
			dup := w.links[uint64(s.Ino)]
			w.links[uint64(s.Ino)] = true
			w.mu.Unlock()
			if dup {
				continue
			}
		}
		n.Size += used
		n.Files++
		w.files.Add(1)
		w.bytes.Add(used)
		if used >= mapFileMin {
			n.Big = append(n.Big, MapEntry{name, used, 1, "file"})
		}
		if mine && !strings.HasPrefix(name, ".") && info.Size() >= duplicateMin && used > 0 && !dataless(s) {
			w.mu.Lock()
			w.cand = append(w.cand, found{p, info.Size(), used, info.ModTime()})
			w.mu.Unlock()
		}
	}
	wg.Wait()
	for _, c := range n.Dirs {
		n.Size += c.Size
		n.Files += c.Files
	}
	for _, p := range pending {
		if w.e.Now().Sub(newest) > staleProject {
			w.mu.Lock()
			w.proj = append(w.proj, found{path: p, mtime: newest})
			w.mu.Unlock()
		}
	}
	return n
}

func hashFile(ctx context.Context, path string, size int64, full bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	const edge = 64 << 10
	if !full {
		io.CopyN(h, f, edge)
		if size > 2*edge {
			f.Seek(-edge, io.SeekEnd)
			io.Copy(h, f)
		}
	} else {
		buf := make([]byte, 1<<20)
		for {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			n, err := f.Read(buf)
			h.Write(buf[:n])
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
		}
	}
	return string(h.Sum(nil)), nil
}

// copyScore: the lowest scoring file in a set is the one suggested to keep.
func copyScore(e *Engine, path string) int {
	rel, _ := filepath.Rel(e.Home, path)
	low := strings.ToLower(rel)
	base := strings.TrimSuffix(filepath.Base(low), filepath.Ext(low))
	s := strings.Count(rel, "/")
	if strings.HasPrefix(low, "downloads/") {
		s += 100
	}
	if strings.HasPrefix(low, "desktop/") {
		s += 40
	}
	if strings.HasSuffix(base, " copy") || strings.Contains(base, " copy ") || strings.HasSuffix(base, ")") {
		s += 200
	}
	return s
}

func (e *Engine) duplicates(ctx context.Context, cand []found, progress func(done, total int, label string)) []DupGroup {
	split := func(groups [][]found, full bool) [][]found {
		total, done := 0, 0
		for _, g := range groups {
			total += len(g)
		}
		var out [][]found
		for _, g := range groups {
			by := map[string][]found{}
			for _, f := range g {
				if ctx.Err() != nil {
					return nil
				}
				done++
				progress(done, total, filepath.Base(f.path))
				if h, err := hashFile(ctx, f.path, f.size, full); err == nil {
					by[h] = append(by[h], f)
				}
			}
			for _, m := range by {
				if len(m) > 1 {
					out = append(out, m)
				}
			}
		}
		return out
	}
	bySize := map[int64][]found{}
	for _, f := range cand {
		bySize[f.size] = append(bySize[f.size], f)
	}
	var groups [][]found
	for _, g := range bySize {
		if len(g) > 1 {
			groups = append(groups, g)
		}
	}
	out := []DupGroup{}
	for _, g := range split(split(groups, false), true) {
		sort.Slice(g, func(i, j int) bool {
			a, b := copyScore(e, g[i].path), copyScore(e, g[j].path)
			if a != b {
				return a < b
			}
			if !g[i].mtime.Equal(g[j].mtime) {
				return g[i].mtime.Before(g[j].mtime)
			}
			return g[i].path < g[j].path
		})
		dg := DupGroup{Size: g[0].blocks}
		for _, f := range g {
			if it := e.register(Item{Path: f.path, Size: f.blocks, Files: 1, Group: idFor(g[0].path)}); it != nil {
				dg.Items = append(dg.Items, it)
			}
		}
		if len(dg.Items) > 1 {
			out = append(out, dg)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Size*int64(len(out[i].Items)-1) > out[j].Size*int64(len(out[j].Items)-1)
	})
	return out
}

// Index walks the home folder once and derives the map, large files, duplicates and old projects from it.
func (e *Engine) Index(ctx context.Context, progress func(done, total int, label string)) (*Index, error) {
	st, err := os.Stat(e.Home)
	if err != nil {
		return nil, err
	}
	w := &walker{e: e, ctx: ctx, sem: make(chan struct{}, 16), links: map[uint64]bool{}, dev: uint64(st.Sys().(*syscall.Stat_t).Dev)}
	w.label.Store("")
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(150 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				progress(int(w.files.Load()), 0, w.label.Load().(string))
			}
		}
	}()
	root := w.walk(e.Home, "", true)
	close(stop)
	<-stopped
	idx := &Index{root: root, Files: w.files.Load(), Size: w.bytes.Load(), Denied: w.denied.Load(), Large: []*Item{}, Projects: []*Item{}}

	// Duplicates first: registering a large file afterwards must keep its group.
	idx.Dups = e.duplicates(ctx, w.cand, progress)
	group := map[string]string{}
	for _, g := range idx.Dups {
		for _, it := range g.Items {
			group[it.Path] = it.Group
		}
	}
	for _, f := range w.cand {
		if f.blocks >= largeMin {
			if it := e.register(Item{Path: f.path, Size: f.blocks, Files: 1, Group: group[f.path]}); it != nil {
				idx.Large = append(idx.Large, it)
			}
		}
	}
	for _, f := range w.proj {
		u := measure(f.path)
		if u.size < mapFileMin {
			continue
		}
		note := "Reinstall from the project's own list of packages."
		if filepath.Base(f.path) == "target" {
			note = "Rebuilt the next time you compile."
		}
		if it := e.register(Item{Path: f.path, Name: filepath.Base(filepath.Dir(f.path)) + "/" + filepath.Base(f.path), Size: u.size, Files: u.files, Modified: f.mtime, Note: note}); it != nil {
			idx.Projects = append(idx.Projects, it)
		}
	}
	for _, l := range [][]*Item{idx.Large, idx.Projects} {
		sort.Slice(l, func(i, j int) bool { return l[i].Size > l[j].Size })
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	e.mu.Lock()
	e.files = idx
	e.mu.Unlock()
	return idx, nil
}

func (e *Engine) Map(rel string) (*MapView, error) {
	e.mu.Lock()
	idx := e.files
	e.mu.Unlock()
	if idx == nil {
		return nil, errors.New("scan first")
	}
	n := idx.root
	for _, part := range strings.Split(rel, "/") {
		if part == "" {
			continue
		}
		var next *Node
		for _, d := range n.Dirs {
			if d.Name == part {
				next = d
			}
		}
		if next == nil {
			return nil, errors.New("no such folder in the last scan")
		}
		n = next
	}
	v := &MapView{Path: rel, Size: n.Size, Files: n.Files, Entries: append([]MapEntry{}, n.Big...)}
	for _, d := range n.Dirs {
		if d.Size > 0 {
			v.Entries = append(v.Entries, MapEntry{d.Name, d.Size, d.Files, "dir"})
		}
	}
	sort.Slice(v.Entries, func(i, j int) bool { return v.Entries[i].Size > v.Entries[j].Size })
	if len(v.Entries) > 60 {
		v.Entries = v.Entries[:60]
	}
	rest := MapEntry{Name: "Everything smaller", Size: n.Size, Files: n.Files, Kind: "rest"}
	for _, m := range v.Entries {
		rest.Size -= m.Size
		rest.Files -= m.Files
	}
	if rest.Size > 0 {
		v.Entries = append(v.Entries, rest)
	}
	return v, nil
}
