package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const HoldFor = 7 * 24 * time.Hour

// Never touched, nor anything inside them, nor any folder that contains them.
var protected = []string{
	"Library/Keychains", "Library/Mail", "Library/Messages", "Library/Mobile Documents",
	"Library/CloudStorage", "Library/Photos", "Library/Calendars", "Library/Accounts",
	"Library/Application Support/AddressBook", "Library/Application Support/com.apple.TCC",
	"Library/Application Support/Rinse",
	".ssh", ".gnupg", ".aws", ".kube", ".config",
}

var libraryPackages = []string{".photoslibrary", ".musiclibrary", ".tvlibrary", ".imovielibrary", ".fcpbundle", ".logicx", ".aplibrary"}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// guard is the last line of defence. Every removal passes through it, whatever a scan said.
func (e *Engine) guard(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("not a clean absolute path")
	}
	parent := filepath.Dir(path)
	if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
		return errors.New("reached through a link")
	}
	for _, d := range e.AppDirs {
		if within(path, d) && path != d {
			if strings.HasSuffix(path, ".app") && !strings.Contains(strings.TrimSuffix(path, ".app"), ".app/") {
				return nil
			}
			return errors.New("only whole apps can be removed from the Applications folder")
		}
	}
	if !within(path, e.Home) || path == e.Home {
		return errors.New("outside your home folder")
	}
	for _, p := range protected {
		full := e.in(p)
		if within(path, full) || within(full, path) {
			return errors.New("protected location")
		}
	}
	rel, _ := filepath.Rel(e.Home, path)
	low := strings.ToLower(rel)
	for _, s := range libraryPackages {
		if strings.Contains(low+"/", s+"/") {
			return errors.New("part of a media library")
		}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if len(parts) == 1 && (st.IsDir() || strings.HasPrefix(rel, ".")) {
		return errors.New("top-level folder")
	}
	if parts[0] == "Library" && len(parts) < 3 {
		return errors.New("top-level Library folder")
	}
	return nil
}

type Entry struct {
	Name     string `json:"name"`
	Original string `json:"original"`
	Held     string `json:"held"`
	Size     int64  `json:"size"`
}

type Batch struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Expires time.Time `json:"expires"`
	Size    int64     `json:"size"`
	Entries []Entry   `json:"entries"`
}

type Failure struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Result struct {
	Batch   string    `json:"batch,omitempty"`
	Removed []string  `json:"removed"`
	Freed   int64     `json:"freed"`
	Held    int64     `json:"held"`
	Failed  []Failure `json:"failed"`
}

func (e *Engine) heldDir() string { return filepath.Join(e.DataDir, "Held") }

func (e *Engine) saveBatch(b *Batch) error {
	data, _ := json.MarshalIndent(b, "", " ")
	f := filepath.Join(e.heldDir(), b.ID, "manifest.json")
	if err := os.WriteFile(f+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".tmp", f)
}

func (e *Engine) unchanged(it *Item) error {
	st, err := os.Lstat(it.Path)
	if err != nil {
		return errors.New("already gone")
	}
	s := st.Sys().(*syscall.Stat_t)
	// Inode numbers get reused, so check the kind of file as well.
	if st.Mode()&fs.ModeSymlink != 0 || st.IsDir() != it.isDir {
		return errors.New("replaced since the scan; scan again")
	}
	if uint64(s.Ino) != it.inode || uint64(s.Dev) != it.dev {
		return errors.New("replaced since the scan; scan again")
	}
	if !it.isDir && !st.ModTime().Equal(it.mtime) {
		return errors.New("changed since the scan; scan again")
	}
	return nil
}

// survivors refuses to remove the last copy in any set of duplicates.
func (e *Engine) survivors(ids map[string]bool) map[string]bool {
	left := map[string]int{}
	e.mu.Lock()
	var all []*Item
	for _, it := range e.items {
		if it.Group != "" {
			all = append(all, it)
		}
	}
	e.mu.Unlock()
	for _, it := range all {
		if !ids[it.ID] && e.unchanged(it) == nil {
			left[it.Group]++
		}
	}
	blocked := map[string]bool{}
	for _, it := range all {
		if ids[it.ID] && left[it.Group] == 0 {
			blocked[it.ID] = true
		}
	}
	return blocked
}

// Remove moves items into the holding area, or deletes them if now is set.
// Even then each item is first renamed out of place, so nothing is left half deleted.
func (e *Engine) Remove(ids []string, now bool) (*Result, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	res := &Result{Removed: []string{}, Failed: []Failure{}}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	blocked := e.survivors(set)
	b := &Batch{ID: fmt.Sprintf("%d", e.Now().UnixNano()), At: e.Now(), Expires: e.Now().Add(HoldFor)}
	dir := filepath.Join(e.heldDir(), b.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	var todo []*Item
	for id := range set {
		if it := e.lookup(id); it != nil {
			todo = append(todo, it)
		} else {
			res.Failed = append(res.Failed, Failure{ID: id, Name: "Unknown item", Reason: "not in the latest scan"})
		}
	}
	// Parents first, so a nested pick is simply already gone.
	sort.Slice(todo, func(i, j int) bool { return todo[i].Path < todo[j].Path })

	var moved []string
	for i, it := range todo {
		fail := func(err error) {
			res.Failed = append(res.Failed, Failure{it.ID, it.Name, it.Path, explain(err)})
		}
		if blocked[it.ID] {
			fail(errors.New("kept: it is the last copy"))
			continue
		}
		if len(moved) > 0 && within(it.Path, moved[len(moved)-1]) {
			res.Removed = append(res.Removed, it.ID)
			continue
		}
		if err := e.guard(it.Path); err != nil {
			fail(err)
			continue
		}
		if err := e.unchanged(it); err != nil {
			fail(err)
			continue
		}
		if it.Forever {
			if err := removeAll(it.Path); err != nil {
				fail(err)
				continue
			}
			res.Freed += it.Size
		} else {
			ent := Entry{it.Name, it.Path, fmt.Sprintf("%04d", i), it.Size}
			// Record the move before making it: a crash in between loses nothing.
			b.Entries = append(b.Entries, ent)
			b.Size += it.Size
			err := e.saveBatch(b)
			if err == nil {
				err = os.Rename(it.Path, filepath.Join(dir, ent.Held))
			}
			if err != nil {
				b.Entries = b.Entries[:len(b.Entries)-1]
				b.Size -= it.Size
				fail(err)
				continue
			}
		}
		moved = append(moved, it.Path)
		res.Removed = append(res.Removed, it.ID)
		e.mu.Lock()
		delete(e.items, it.ID)
		e.mu.Unlock()
	}
	if len(b.Entries) == 0 {
		os.RemoveAll(dir)
		return res, nil
	}
	if err := e.saveBatch(b); err != nil {
		return res, err
	}
	if now {
		if err := removeAll(dir); err != nil {
			return res, fmt.Errorf("some files could not be deleted and are still held: %w", err)
		}
		res.Freed += b.Size
	} else {
		res.Batch, res.Held = b.ID, b.Size
	}
	return res, nil
}

func explain(err error) string {
	switch {
	case errors.Is(err, syscall.EXDEV):
		return "on another disk; use Finder to remove it"
	case errors.Is(err, fs.ErrPermission):
		return "macOS denied access; allow Rinse in Privacy & Security, or remove it in Finder"
	}
	return err.Error()
}

// removeAll also handles read-only folders, which Go's module cache is full of.
func removeAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	// WalkDir reads a folder after visiting it, so the chmod above takes effect in time.
	return os.RemoveAll(path)
}

func validBatch(id string) bool {
	return id != "" && strings.Trim(id, "0123456789") == ""
}

func (e *Engine) loadBatch(id string) (*Batch, error) {
	if !validBatch(id) {
		return nil, errors.New("bad batch")
	}
	data, err := os.ReadFile(filepath.Join(e.heldDir(), id, "manifest.json"))
	if err != nil {
		return nil, err
	}
	b := &Batch{}
	if err := json.Unmarshal(data, b); err != nil {
		return nil, err
	}
	// Drop entries whose move never happened or that were already put back.
	kept := []Entry{}
	b.Size = 0
	for _, en := range b.Entries {
		if _, err := os.Lstat(filepath.Join(e.heldDir(), id, filepath.Base(en.Held))); err == nil {
			kept = append(kept, en)
			b.Size += en.Size
		}
	}
	b.ID, b.Entries = id, kept
	return b, nil
}

func (e *Engine) Batches() []*Batch {
	out := []*Batch{}
	dirs, _ := os.ReadDir(e.heldDir())
	for _, d := range dirs {
		if b, err := e.loadBatch(d.Name()); err == nil && len(b.Entries) > 0 {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// Restore puts a batch back. If something new now stands at the original path,
// the old copy goes beside it rather than over it.
func (e *Engine) Restore(id string) (*Result, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	b, err := e.loadBatch(id)
	if err != nil {
		return nil, err
	}
	res := &Result{Removed: []string{}, Failed: []Failure{}}
	for _, en := range b.Entries {
		err := os.MkdirAll(filepath.Dir(en.Original), 0o755)
		dst := en.Original
		held := filepath.Join(e.heldDir(), id, filepath.Base(en.Held))
		ext := filepath.Ext(dst)
		if st, e := os.Lstat(held); e == nil && st.IsDir() && ext != ".app" {
			ext = "" // com.example.app is a folder name, not a file with an extension
		}
		for n := 1; err == nil; n++ {
			if _, e := os.Lstat(dst); errors.Is(e, fs.ErrNotExist) {
				break
			}
			dst = fmt.Sprintf("%s (restored %d)%s", strings.TrimSuffix(en.Original, ext), n, ext)
		}
		if err == nil {
			err = os.Rename(held, dst)
		}
		if err != nil {
			res.Failed = append(res.Failed, Failure{"", en.Name, en.Original, explain(err)})
			continue
		}
		res.Removed = append(res.Removed, dst)
		res.Held += en.Size
	}
	if len(res.Failed) == 0 {
		os.RemoveAll(filepath.Join(e.heldDir(), id))
	}
	return res, nil
}

// Purge deletes a held batch for good.
func (e *Engine) Purge(id string) (int64, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	b, err := e.loadBatch(id)
	if err != nil {
		return 0, err
	}
	return b.Size, removeAll(filepath.Join(e.heldDir(), id))
}

func (e *Engine) PurgeExpired() {
	for _, b := range e.Batches() {
		if e.Now().After(b.Expires) {
			e.Purge(b.ID)
		}
	}
}
