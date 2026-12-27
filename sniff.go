package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The button on each drive opens SpaceSniffer on it, as administrator so it can see every folder.
// Windows asks first, every time. Nothing but SpaceSniffer can be opened this way.

var sniffName = regexp.MustCompile(`(?i)^spacesniffer[\w .()-]*\.exe$`)
var sniffPath = regexp.MustCompile(`(?i)[a-z]:\\[^"*?<>|\r\n]*?\\spacesniffer[\w .()-]*?\.exe`)

func baseName(p string) string { return p[strings.LastIndexAny(p, `\/`)+1:] }

func checkSniffer(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > 400 || hasControl(p) || !sniffName.MatchString(baseName(p)) || !regexp.MustCompile(`^[A-Za-z]:\\[^"*?<>|]+$`).MatchString(p) {
		return errors.New(`the SpaceSniffer location should look like C:\Tools\SpaceSniffer.exe`)
	}
	return nil
}

// searchSniffer looks a few folders deep under each place, for a limited time.
func searchSniffer(places []string, deep int, until time.Time) string {
	found := ""
	for _, root := range places {
		if root == "" {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if time.Now().After(until) {
				return filepath.SkipAll
			}
			if err != nil {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				low := strings.ToLower(d.Name())
				rel, _ := filepath.Rel(root, p)
				if p != root && (strings.HasPrefix(low, "$") || low == "windows" || low == "node_modules" || low == ".git" || strings.Count(rel, string(filepath.Separator)) >= deep) {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() && sniffName.MatchString(d.Name()) {
				found = p
				return filepath.SkipAll
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

func (a *App) sniff(drive string) error {
	drive = strings.ToLower(drive)
	a.mu.Lock()
	_, known := a.state.Metrics["disk."+drive]
	a.mu.Unlock()
	if len(drive) != 1 || drive < "a" || drive > "z" || !known {
		return errors.New("no such drive")
	}
	if !a.sniffing.TryLock() {
		return errors.New("already opening SpaceSniffer. Look for a question from Windows")
	}
	defer a.sniffing.Unlock()
	path := a.config().Sniffer
	if path == "" || !isFile(path) {
		if path = findSniffer(); path == "" || checkSniffer(path) != nil {
			return errors.New("SpaceSniffer wasn't found. Open it once yourself, or add where it is in Settings")
		}
		a.changeConfig(func(c *Config) error { c.Sniffer = path; return nil })
	}
	return openSniffer(path, strings.ToUpper(drive)+`:\`)
}
