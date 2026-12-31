// Package engine finds removable files on a Mac and removes them reversibly.
// It never uses the network, and never acts on a path that a scan did not list.
package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type Engine struct {
	Home    string
	AppDirs []string
	DataDir string
	Now     func() time.Time
	Run     func(name string, args ...string) (string, error)

	mu    sync.Mutex
	items map[string]*Item
	files *Index
	opMu  sync.Mutex // one removal, restore or purge at a time
}

// Item is one thing the person can choose to remove.
type Item struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Files    int       `json:"files"`
	Modified time.Time `json:"modified"`
	Selected bool      `json:"selected"`          // ticked by default: only things that rebuild themselves
	Note     string    `json:"note,omitempty"`    // what it is
	Warning  string    `json:"warning,omitempty"` // why to think twice
	Forever  bool      `json:"forever,omitempty"` // cannot be held (already in the Trash)

	Group string `json:"group,omitempty"` // duplicate set; one copy must survive
	inode uint64
	dev   uint64
	mtime time.Time
	isDir bool
}

func New(home string, appDirs []string) (*Engine, error) {
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	e := &Engine{
		Home: real, AppDirs: appDirs, Now: time.Now,
		DataDir: filepath.Join(real, "Library/Application Support/Rinse"),
		items:   map[string]*Item{},
		Run: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).Output()
			return string(out), err
		},
	}
	return e, os.MkdirAll(e.heldDir(), 0o700)
}

func (e *Engine) in(rel string) string { return filepath.Join(e.Home, rel) }

func idFor(path string) string {
	h := sha256.Sum256([]byte(path))
	return hex.EncodeToString(h[:10])
}

// register records an item so that it can later be removed by ID.
// It returns nil if the path is gone, is a symlink, or is off limits.
func (e *Engine) register(it Item) *Item {
	st, err := os.Lstat(it.Path)
	if err != nil || st.Mode()&fs.ModeSymlink != 0 || e.guard(it.Path) != nil {
		return nil
	}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		it.inode, it.dev = uint64(s.Ino), uint64(s.Dev)
	}
	it.isDir, it.mtime = st.IsDir(), st.ModTime()
	if it.Modified.IsZero() {
		it.Modified = st.ModTime()
	}
	if it.Name == "" {
		it.Name = filepath.Base(it.Path)
	}
	it.ID = idFor(it.Path)
	e.mu.Lock()
	e.items[it.ID] = &it
	e.mu.Unlock()
	return &it
}

func (e *Engine) lookup(id string) *Item {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.items[id]
}

type usage struct {
	size   int64
	files  int
	newest time.Time
	denied int
}

// measure sums the disk blocks really used, counting hard links once.
func measure(root string) usage {
	var u usage
	seen := map[[2]uint64]bool{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			u.denied++
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		s, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if d.IsDir() && dataless(s) {
			return fs.SkipDir
		}
		if s.Nlink > 1 && !d.IsDir() {
			k := [2]uint64{uint64(s.Dev), uint64(s.Ino)}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		u.size += int64(s.Blocks) * 512
		if !d.IsDir() {
			u.files++
			if info.ModTime().After(u.newest) {
				u.newest = info.ModTime()
			}
		}
		return nil
	})
	return u
}
