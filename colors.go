package main

import (
	"encoding/binary"
	"errors"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// Colors picks a Windows color profile for a screen while a game runs, and another the rest of the
// time. It only changes Windows' own setting for the screen; games are never touched.
type Colors struct {
	Screen string            `json:"screen"` // Windows' name for the screen, or empty for the main one
	Normal string            `json:"normal"` // profile file outside games
	Games  map[string]string `json:"games"`  // game name to profile file
}

type colorProfile struct {
	File string `json:"file"`
	Name string `json:"name"`
}

type colorScreen struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Main bool   `json:"main"`

	device  string // \\.\DISPLAY1
	adapter uint64
	source  uint32
	hdr     bool
}

var profileName = regexp.MustCompile(`(?i)^[^\\/:*?"<>|\x00-\x1f]{1,150}\.(icc|icm)$`)

func checkColors(c *Colors) error {
	for g, p := range c.Games {
		if p == "" {
			delete(c.Games, g)
		} else if !profileName.MatchString(p) || len(g) > 40 {
			return errors.New("that isn't a color profile")
		}
	}
	if c.Normal != "" && !profileName.MatchString(c.Normal) || len(c.Screen) > 300 || hasControl(c.Screen) {
		return errors.New("that isn't a color profile")
	}
	if len(c.Games) > 0 && c.Normal == "" {
		return errors.New("choose the color profile to go back to after a game")
	}
	return nil
}

// wantedProfile is the profile for right now.
func (c Colors) wantedProfile(games []Game, running map[string]bool) string {
	for _, g := range games {
		p := c.Games[g.Name]
		for _, e := range g.Exes {
			if p != "" && running[strings.ToLower(e)] {
				return p
			}
		}
	}
	return c.Normal
}

// ---- reading profile files ----

func iccTag(b []byte, sig string) []byte {
	if len(b) < 132 || string(b[36:40]) != "acsp" {
		return nil
	}
	n := int(binary.BigEndian.Uint32(b[128:]))
	for i := 0; i < min(n, 200) && 132+i*12+12 <= len(b); i++ {
		e := b[132+i*12:]
		off, size := uint64(binary.BigEndian.Uint32(e[4:])), uint64(binary.BigEndian.Uint32(e[8:]))
		if string(e[:4]) == sig && off+size <= uint64(len(b)) && size >= 12 {
			return b[off : off+size]
		}
	}
	return nil
}

func iccName(b []byte) string {
	t := iccTag(b, "desc")
	if t == nil {
		return ""
	}
	switch string(t[:4]) {
	case "desc":
		if n := int(binary.BigEndian.Uint32(t[8:])); n > 0 && n <= len(t)-12 {
			return strings.TrimSpace(strings.TrimRight(string(t[12:12+n]), "\x00"))
		}
	case "mluc":
		if len(t) >= 28 {
			n, off := uint64(binary.BigEndian.Uint32(t[20:])), uint64(binary.BigEndian.Uint32(t[24:]))
			if off+n <= uint64(len(t)) {
				u := make([]uint16, n/2)
				for i := range u {
					u[i] = binary.BigEndian.Uint16(t[off+uint64(i)*2:])
				}
				return strings.TrimSpace(strings.TrimRight(string(utf16.Decode(u)), "\x00"))
			}
		}
	}
	return ""
}

type gammaRamp [3][256]uint16

func plainRamp() (r gammaRamp) {
	for c := range 3 {
		for i := range 256 {
			r[c][i] = uint16(i * 257)
		}
	}
	return r
}

// iccRamp reads the brightness curves some profiles load into the graphics card.
func iccRamp(b []byte) (r gammaRamp, ok bool) {
	t := iccTag(b, "vcgt")
	if t == nil || len(t) < 18 {
		return r, false
	}
	if binary.BigEndian.Uint32(t[8:]) == 1 { // a formula for each color: gamma, lowest, highest
		if len(t) < 48 {
			return r, false
		}
		for c := range 3 {
			num := func(i int) float64 {
				return float64(int32(binary.BigEndian.Uint32(t[12+c*12+i*4:]))) / 65536
			}
			for i := range 256 {
				v := num(1) + (num(2)-num(1))*math.Pow(float64(i)/255, num(0))
				r[c][i] = uint16(min(1, max(0, v))*65535 + .5)
			}
		}
		return r, true
	}
	chans, n, size := int(binary.BigEndian.Uint16(t[12:])), int(binary.BigEndian.Uint16(t[14:])), int(binary.BigEndian.Uint16(t[16:]))
	if chans != 1 && chans != 3 || n < 2 || size != 1 && size != 2 || len(t) < 18+chans*n*size {
		return r, false
	}
	at := func(c, i int) float64 {
		p := 18 + (c%chans*n+i)*size
		if size == 1 {
			return float64(t[p]) * 257
		}
		return float64(binary.BigEndian.Uint16(t[p:]))
	}
	for c := range 3 {
		for i := range 256 {
			x := float64(i) / 255 * float64(n-1)
			k := min(int(x), n-2)
			r[c][i] = uint16(at(c, k) + (at(c, k+1)-at(c, k))*(x-float64(k)) + .5)
		}
	}
	return r, true
}

func sameRamp(a, b gammaRamp) bool {
	for c := range 3 {
		for i := range 256 {
			if d := int(a[c][i]) - int(b[c][i]); max(d, -d) > 600 {
				return false
			}
		}
	}
	return true
}

func sortProfiles(ps []colorProfile) []colorProfile {
	sort.Slice(ps, func(i, j int) bool { return strings.ToLower(ps[i].File) < strings.ToLower(ps[j].File) })
	return ps
}

// findProfile accepts a file name or the name Windows shows.
func findProfile(ps []colorProfile, s string) (string, error) {
	flat := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == ' ' || r == ',' || r == '-' || r == '_' {
				return -1
			}
			return r
		}, strings.ToLower(strings.TrimSpace(s)))
	}
	for _, p := range ps {
		if strings.EqualFold(p.File, s) || p.Name != "" && flat(p.Name) == flat(s) || flat(strings.TrimSuffix(p.File, filepath.Ext(p.File))) == flat(s) {
			return p.File, nil
		}
	}
	names := []string{}
	for _, p := range ps {
		names = append(names, p.Name+" ("+p.File+")")
	}
	return "", errors.New("no such color profile. Installed: " + strings.Join(names, "; "))
}

func (a *App) setColorNote(s string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.ColorNote = s
}

// colorLoop switches when a game starts or ends. It leaves the screen alone otherwise, so a profile
// picked by hand stays, except one meant for a game that was left on.
func colorLoop(a *App) {
	last, screen := "", ""
	for {
		cfg := a.config()
		if len(cfg.Colors.Games) == 0 {
			if last != "off" {
				names := []string{}
				for _, p := range colorProfiles() {
					names = append(names, p.File)
				}
				a.setColorNote("off; installed: " + strings.Join(names, ", "))
			}
			last = "off"
		} else {
			if last == "off" {
				last = ""
			}
			running := map[string]bool{}
			for _, n := range processNames() {
				running[strings.ToLower(n)] = true
			}
			want := cfg.Colors.wantedProfile(cfg.Games, running)
			if screen != cfg.Colors.Screen {
				last, screen = "", cfg.Colors.Screen
			}
			if last == "" && want == cfg.Colors.Normal {
				now := currentProfile(screen)
				left := slices.ContainsFunc(mapValues(cfg.Colors.Games), func(p string) bool { return strings.EqualFold(p, now) })
				if !left {
					last = want
					a.setColorNote("watching; the screen has " + now)
				}
			}
			if want != last {
				note, err := applyProfile(screen, want)
				if err != nil {
					note = "couldn't switch to " + want + ": " + err.Error() + "; " + note
				}
				last = want // not again until something changes
				a.setColorNote(time.Now().Format("15:04:05 ") + note)
			}
		}
		select {
		case <-a.quit:
			return
		case <-a.colorWake:
		case <-time.After(4 * time.Second):
		}
	}
}

func mapValues(m map[string]string) (out []string) {
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
