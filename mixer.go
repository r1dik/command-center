package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
	Recent bool   `json:"recent"` // made sound, or was adjusted, in the last few minutes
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
	known := map[string]string{"msedge": "Edge", "chrome": "Chrome", "firefox": "Firefox", "brave": "Brave", "opera": "Opera", "vlc": "VLC", "obs64": "OBS", "steam": "Steam", "cs2": "CS2", "wallpaper64": "Wallpaper Engine", "wallpaper32": "Wallpaper Engine", "": "System sounds"}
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

// soundID is what a slider goes by. Programs that play through a helper share one.
func soundID(exe string) string {
	switch id := strings.ToLower(exe); id {
	case "":
		return "system"
	case "steamwebhelper.exe":
		return "steam.exe"
	case "wallpaper32.exe":
		return "wallpaper64.exe"
	default:
		return id
	}
}

// channels merges sound streams into one slider per program: games first, then by name, so
// sliders don't jump around while you reach for them.
func channels(seen []soundSeen, games []Game) []Channel {
	byID := map[string]*Channel{}
	for _, s := range seen {
		id := soundID(s.exe)
		c := byID[id]
		if c == nil {
			name, game := programName(s.exe, games)
			c = &Channel{ID: id, Name: name, Game: game, Muted: true, Volume: percent(s.volume)}
			byID[id] = c
		}
		// Show the level of whatever is making sound; if nothing is, the lowest one.
		switch v := percent(s.volume); {
		case s.active && !c.Active:
			c.Volume = v
		case s.active:
			c.Volume = max(c.Volume, v)
		case !c.Active:
			c.Volume = min(c.Volume, v)
		}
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

const recentFor = 10 * time.Minute

// markRecent notes who is making sound. heard remembers when each slider last mattered.
func markRecent(list []Channel, heard map[string]time.Time, now time.Time) {
	for i := range list {
		c := &list[i]
		if c.Active {
			heard[c.ID] = now
		}
		at, ok := heard[c.ID]
		c.Recent = c.ID == "" || c.Game || (ok && now.Sub(at) < recentFor)
	}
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

// keepMuted takes the always muted programs off the list and says which of them need muting.
func keepMuted(seen []soundSeen, muted []string) (rest []soundSeen, mute []string) {
	for _, s := range seen {
		id := soundID(s.exe)
		if !slices.Contains(muted, id) {
			rest = append(rest, s)
		} else if !s.muted && !slices.Contains(mute, id) {
			mute = append(mute, id)
		}
	}
	return rest, mute
}

func setAlwaysMuted(c *Config, programs []string) error {
	out := []string{}
	for _, p := range programs {
		if p = soundID(strings.TrimSpace(p)); p == "system" || len(p) > 200 || hasControl(p) || !strings.HasSuffix(p, ".exe") {
			return errors.New("name programs by their file, such as player.exe")
		} else if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) > 40 {
		return errors.New("too many muted programs")
	}
	c.AlwaysMuted = out
	return nil
}

type mutedProgram struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func mutedPrograms(c Config) []mutedProgram {
	out := []mutedProgram{}
	for _, id := range c.AlwaysMuted {
		name, _ := programName(id, c.Games)
		out = append(out, mutedProgram{id, name})
	}
	return out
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
