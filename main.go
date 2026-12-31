// Rinse frees disk space on a Mac and lets you change your mind.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"rinse/engine"
)

var version = "0.2.0"

func init() { runtime.LockOSThread() } // AppKit must run on the first thread

func main() {
	userHome, _ := os.UserHomeDir()
	home := flag.String("home", userHome, "home folder to work on")
	apps := flag.String("apps", "", "applications folder (default /Applications and ~/Applications)")
	port := flag.Int("port", 0, "port to serve on (default: any free one)")
	browser := flag.Bool("browser", false, "open in the default browser instead of a window")
	serve := flag.Bool("serve", false, "only print the address; open nothing")
	report := flag.Bool("report", false, "print what could be cleaned, change nothing, and exit")
	flag.Parse()

	dirs := []string{"/Applications", filepath.Join(*home, "Applications")}
	if *apps != "" {
		dirs = []string{*apps}
	}
	e, err := engine.New(*home, dirs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Rinse could not start:", err)
		os.Exit(1)
	}
	if *report {
		printReport(e)
		return
	}
	go e.PurgeExpired()
	s := newServer(e)
	if err := s.listen(*port); err != nil {
		fmt.Fprintln(os.Stderr, "Rinse could not start:", err)
		os.Exit(1)
	}
	if *serve {
		fmt.Println(s.url())
		select {}
	}

	// If this version's window once failed to load the interface, use the browser
	// from then on rather than crashing at every launch.
	marker := filepath.Join(e.DataDir, "window-pending-"+version)
	if _, stuck := os.Stat(marker); !*browser && stuck != nil {
		s.onReady = func() { os.Remove(marker) }
		os.WriteFile(marker, nil, 0o600)
		if err := openWindow(s.url()); err == nil {
			return
		}
		s.onReady = nil
	}
	exec.Command("open", s.url()).Run()
	for {
		time.Sleep(30 * time.Second)
		if time.Now().Unix()-s.lastSeen.Load() > 300 {
			return
		}
	}
}

func size(n int64) string {
	if n >= 1e9 {
		return fmt.Sprintf("%.2f GB", float64(n)/1e9)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1e6)
}

func printReport(e *engine.Engine) {
	var ticked int64
	for _, c := range e.Junk(nil).Categories {
		fmt.Printf("\n%s\n", c.Title)
		for _, it := range c.Items {
			mark := " "
			if it.Selected {
				mark = "x"
				ticked += it.Size
			}
			fmt.Printf("  [%s] %10s  %s\n", mark, size(it.Size), it.Name)
		}
	}
	fmt.Printf("\n%s can be removed safely. Nothing was changed.\n", size(ticked))
}
