package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"howett.net/plist"
)

// ---- Startup items ----

type Startup struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Path     string `json:"path"`
	Program  string `json:"program"`
	Scope    string `json:"scope"` // you, everyone, system
	Enabled  bool   `json:"enabled"`
	Missing  bool   `json:"missing"`
	Signer   string `json:"signer"`
	CanSet   bool   `json:"canSet"`
	KeepOpen bool   `json:"keepAlive"`
}

type launchPlist struct {
	Label     string   `plist:"Label"`
	Program   string   `plist:"Program"`
	Args      []string `plist:"ProgramArguments"`
	KeepAlive any      `plist:"KeepAlive"`
	Disabled  bool     `plist:"Disabled"`
}

var disabledLine = regexp.MustCompile(`"([^"]+)"\s*=>\s*(\w+)`)

func (e *Engine) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (e *Engine) disabledLabels() map[string]bool {
	m := map[string]bool{}
	out, _ := e.Run("launchctl", "print-disabled", e.domain())
	for _, x := range disabledLine.FindAllStringSubmatch(out, -1) {
		m[x[1]] = x[2] == "disabled" || x[2] == "true"
	}
	return m
}

func (e *Engine) StartupItems() []*Startup {
	return e.startupFrom(map[string]string{"you": e.in("Library/LaunchAgents"), "everyone": "/Library/LaunchAgents", "system": "/Library/LaunchDaemons"})
}

func (e *Engine) startupFrom(dirs map[string]string) []*Startup {
	off := e.disabledLabels()
	out := []*Startup{}
	for scope, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.plist"))
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var p launchPlist
			if _, err := plist.Unmarshal(data, &p); err != nil || p.Label == "" || strings.HasPrefix(p.Label, "com.apple.") {
				continue
			}
			s := &Startup{ID: idFor(f), Label: p.Label, Path: f, Program: p.Program, Scope: scope, CanSet: scope != "system"}
			if s.Program == "" && len(p.Args) > 0 {
				s.Program = p.Args[0]
			}
			if b, ok := p.KeepAlive.(bool); ok {
				s.KeepOpen = b
			} else {
				s.KeepOpen = p.KeepAlive != nil
			}
			d, known := off[p.Label]
			s.Enabled = !d && (known || !p.Disabled)
			if filepath.IsAbs(s.Program) {
				if _, err := os.Stat(s.Program); errors.Is(err, os.ErrNotExist) {
					s.Missing = true
				} else {
					s.Signer = e.signer(s.Program)
				}
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Missing != out[j].Missing {
			return out[i].Missing
		}
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out
}

func (e *Engine) signer(path string) string {
	// codesign prints details on stderr, so ask sh to merge the streams. The path is an argument, not script text.
	out, err := e.Run("sh", "-c", `codesign -dvv -- "$1" 2>&1`, "sh", path)
	for _, line := range strings.Split(out, "\n") {
		if a, ok := strings.CutPrefix(line, "Authority="); ok {
			a = strings.TrimPrefix(a, "Developer ID Application: ")
			if a == "Software Signing" {
				a = "Apple"
			}
			return a
		}
	}
	if strings.Contains(out, "not signed") || (err == nil && strings.Contains(out, "Signature=adhoc")) {
		return "none"
	}
	return ""
}

func (e *Engine) SetStartup(id string, on bool) error {
	for _, s := range e.StartupItems() {
		if s.ID != id {
			continue
		}
		if !s.CanSet {
			return errors.New("this one needs an administrator; use System Settings, Login Items")
		}
		target := e.domain() + "/" + s.Label
		verb := "disable"
		if on {
			verb = "enable"
		}
		if _, err := e.Run("launchctl", verb, target); err != nil {
			return errors.New("macOS refused the change")
		}
		// These fail harmlessly when the job is already in the wanted state.
		if on {
			e.Run("launchctl", "bootstrap", e.domain(), s.Path)
		} else {
			e.Run("launchctl", "bootout", target)
		}
		return nil
	}
	return errors.New("no such startup item")
}

// ---- Health ----

type Disk struct {
	Total int64 `json:"total"`
	Free  int64 `json:"free"`
}

type Proc struct {
	Name string  `json:"name"`
	CPU  float64 `json:"cpu"`
	Mem  int64   `json:"mem"`
}

type Health struct {
	Disk       Disk      `json:"disk"`
	MemTotal   int64     `json:"memTotal"`
	MemUsed    int64     `json:"memUsed"`
	Pressure   int       `json:"pressure"` // 1 normal, 2 warning, 4 critical, 0 unknown
	SwapUsed   int64     `json:"swapUsed"`
	Load       float64   `json:"load"`
	Cores      int       `json:"cores"`
	Boot       time.Time `json:"boot"`
	HasBattery bool      `json:"hasBattery"`
	Cycles     int       `json:"cycles"`
	Capacity   int       `json:"capacity"` // percent of design capacity
	Procs      []Proc    `json:"procs"`
}

func (e *Engine) DiskSpace() Disk {
	var s syscall.Statfs_t
	if syscall.Statfs(e.Home, &s) != nil {
		return Disk{}
	}
	return Disk{int64(s.Blocks) * int64(s.Bsize), int64(s.Bavail) * int64(s.Bsize)}
}

func num(re, text string) float64 {
	m := regexp.MustCompile(re).FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64)
	return f
}

func (e *Engine) Health() *Health {
	h := &Health{Disk: e.DiskSpace()}
	run := func(n string, a ...string) string { s, _ := e.Run(n, a...); return s }
	one := func(key string) string { return strings.TrimSpace(run("sysctl", "-n", key)) }
	i := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }

	h.MemTotal = i(one("hw.memsize"))
	h.Cores = int(i(one("hw.logicalcpu")))
	h.Pressure = int(i(one("kern.memorystatus_vm_pressure_level")))
	h.Load = num(`([\d.,]+)`, one("vm.loadavg"))
	h.SwapUsed = int64(num(`used = ([\d.,]+)M`, one("vm.swapusage")) * (1 << 20))
	if s := num(`sec = (\d+)`, one("kern.boottime")); s > 0 {
		h.Boot = time.Unix(int64(s), 0)
	}
	vm := run("vm_stat")
	page := num(`page size of (\d+)`, vm)
	h.MemUsed = int64(page * (num(`Pages active:\s+(\d+)`, vm) + num(`Pages wired down:\s+(\d+)`, vm) + num(`Pages occupied by compressor:\s+(\d+)`, vm)))

	bat := run("ioreg", "-rn", "AppleSmartBattery")
	if design := num(`"DesignCapacity" = (\d+)`, bat); design > 0 {
		h.HasBattery = true
		h.Cycles = int(num(`"CycleCount" = (\d+)`, bat))
		full := num(`"AppleRawMaxCapacity" = (\d+)`, bat)
		if full == 0 {
			if full = num(`"MaxCapacity" = (\d+)`, bat); full <= 100 {
				full = 0 // already a percentage on Apple silicon, and not of design capacity
			}
		}
		h.Capacity = min(100, int(full*100/design+0.5))
	}
	h.Procs = parseProcs(run("ps", "-axo", "pcpu=,rss=,comm="))
	return h
}

// parseProcs groups helper processes under the app they belong to.
func parseProcs(out string) []Proc {
	by := map[string]*Proc{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		cpu, err1 := strconv.ParseFloat(strings.Replace(f[0], ",", ".", 1), 64)
		rss, err2 := strconv.ParseInt(f[1], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		cmd := strings.Join(f[2:], " ")
		if i := strings.Index(cmd, ".app/"); i >= 0 {
			cmd = cmd[:i]
		}
		name := filepath.Base(cmd)
		if by[name] == nil {
			by[name] = &Proc{Name: name}
		}
		by[name].CPU += cpu
		by[name].Mem += rss * 1024
	}
	out2 := []Proc{}
	for _, p := range by {
		out2 = append(out2, *p)
	}
	sort.Slice(out2, func(i, j int) bool { return out2[i].Mem > out2[j].Mem })
	if len(out2) > 12 {
		out2 = out2[:12]
	}
	return out2
}

// FullDiskAccess reports whether macOS lets us read protected folders such as the Trash.
func (e *Engine) FullDiskAccess() bool {
	f, err := os.Open(e.in("Library/Application Support/com.apple.TCC/TCC.db"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	f.Close()
	return true
}
