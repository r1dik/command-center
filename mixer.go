package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Channel is one slider: the overall volume, or one program's.
type Channel struct {
	ID     string `json:"id"` // "" for the overall volume, otherwise the program's file name
	Name   string `json:"name"`
	Volume int    `json:"volume"` // 0 to 100
	Muted  bool   `json:"muted"`
	Active bool   `json:"active"` // making sound now
	Game   bool   `json:"game,omitempty"`
}

type mixerOrder struct {
	ID     string `json:"id"`
	Volume *int   `json:"volume"`
	Muted  *bool  `json:"muted"`
}

// soundSeen is one sound stream. A program can have several.
type soundSeen struct {
	exe    string
	volume float32
	muted  bool
	active bool
}

func percent(v float32) int { return int(math.Round(float64(min(1, max(0, v))) * 100)) }

func programName(exe string, games []Game) (string, bool) {
	low := strings.ToLower(exe)
	for _, g := range games {
		for _, e := range g.Exes {
			if strings.ToLower(e) == low {
				return g.Name, true
			}
		}
	}
	base := strings.TrimSuffix(low, ".exe")
	known := map[string]string{"msedge": "Edge", "chrome": "Chrome", "firefox": "Firefox", "brave": "Brave", "opera": "Opera", "vlc": "VLC", "obs64": "OBS", "steamwebhelper": "Steam", "": "System sounds"}
	if n, ok := known[base]; ok {
		return n, false
	}
	if n := appName(exe); n != "" {
		return n, false
	}
	if len(exe) > 4 && strings.EqualFold(exe[len(exe)-4:], ".exe") {
		exe = exe[:len(exe)-4]
	}
	if r := []rune(exe); len(r) > 0 {
		exe = strings.ToUpper(string(r[:1])) + string(r[1:])
	}
	return exe, false
}

// channels merges sound streams into one slider per program: games first, then by name, so
// sliders don't jump around while you reach for them.
func channels(seen []soundSeen, games []Game) []Channel {
	byID := map[string]*Channel{}
	for _, s := range seen {
		id := strings.ToLower(s.exe)
		if id == "" {
			id = "system"
		}
		c := byID[id]
		if c == nil {
			name, game := programName(s.exe, games)
			c = &Channel{ID: id, Name: name, Game: game, Muted: true}
			byID[id] = c
		}
		c.Volume = max(c.Volume, percent(s.volume))
		c.Muted = c.Muted && s.muted
		c.Active = c.Active || s.active
	}
	out := []Channel{}
	for _, c := range byID {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Game != b.Game {
			return a.Game
		}
		if (a.ID == "system") != (b.ID == "system") {
			return b.ID == "system"
		}
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
	return out
}

// firstTry remembers that something risky is about to run for the first time. If this version
// crashed during it last time, the note is still there and it reports false.
func firstTry(name string) (ok bool, done func()) {
	path := filepath.Join(dataDir(), name)
	if b, err := os.ReadFile(path); err == nil && string(b) == version {
		return false, func() {}
	}
	os.WriteFile(path, []byte(version), 0o600)
	return true, func() { os.Remove(path) }
}

func (a *App) setMixer(c []Channel) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if reflect.DeepEqual(c, a.state.Mixer) {
		return
	}
	a.state.Mixer = c
	a.send(event("mixer", c))
}

func (a *App) hasPanel(kind string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.cfg.Panels {
		if p.Type == kind {
			return true
		}
	}
	return false
}

func (a *App) mixerDo(o mixerOrder) error {
	if (o.Volume == nil) == (o.Muted == nil) {
		return errors.New("send a volume or a mute")
	}
	if o.Volume != nil && (*o.Volume < 0 || *o.Volume > 100) {
		return errors.New("volume goes from 0 to 100")
	}
	select {
	case a.mixerCmd <- o:
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("Windows sound isn't answering")
	}
}
