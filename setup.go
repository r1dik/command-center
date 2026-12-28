package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The setup check looks for settings in Windows and the BIOS that quietly cost speed. It only reads
// them. Putting them right is up to the user, who can also tell it to leave one alone.

type SetupItem struct {
	ID      string `json:"id"`
	State   string `json:"state"` // ok, warn (costs speed), tip (may be worth a look) or unknown
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	CanOpen bool   `json:"canOpen,omitempty"` // Windows has a page for it
	Ignored bool   `json:"ignored,omitempty"`
}

type memoryStick struct {
	maker, part string
	rated, runs int // in MT/s, 0 if unknown
}

type screenRate struct {
	id, name  string
	w, h      int
	now, best int // Hz, best at the size it's using
}

type powerPlan struct {
	kind string // balanced, high, saver, or empty if unknown
	name string
}

type setupFacts struct {
	memory  []memoryStick
	screens []screenRate
	plan    powerPlan
	halves  bool // only half the cores have the extra cache, so AMD's driver has to place games

	gameMode    bool
	gameBar     string // yes, no, or empty if unknown
	cacheDriver bool
	chipset     string // version of AMD's chipset package, if Windows lists it
}

// The newest AMD chipset package when this was written, December 28, 2026. An older one can safely
// be called older for good. A newer one is never called out of date.
const knownChipset = "8.11.26.148"

// Makers write a stick's rated speed in its part number. The BIOS's own table often only has the
// slower speed it starts at until EXPO or XMP is on.
var ratedParts = []struct {
	re    *regexp.Regexp
	times int
}{
	{regexp.MustCompile(`^F[45]-(\d{4,5})[A-Z]`), 1},       // G.Skill
	{regexp.MustCompile(`^CM\w+M\d[A-Z](\d{4})[CZ]\d`), 1}, // Corsair
	{regexp.MustCompile(`^KF[45](\d{2})[CRS]\d`), 100},     // Kingston Fury
	{regexp.MustCompile(`^CP\d+G(\d{2})C\d`), 100},         // Crucial Pro
	{regexp.MustCompile(`^AX[45]U(\d{4})`), 1},             // ADATA XPG
	{regexp.MustCompile(`^UD[45]-(\d{4})`), 1},             // TeamGroup
	{regexp.MustCompile(`^PV\w*\d+G(\d{3})C\d`), 10},       // Patriot Viper
}

func ratedSpeed(part string) int {
	part = strings.ToUpper(strings.TrimSpace(part))
	for _, p := range ratedParts {
		if m := p.re.FindStringSubmatch(part); m != nil {
			if n, _ := strconv.Atoi(m[1]); n*p.times >= 2133 && n*p.times <= 12000 {
				return n * p.times
			}
		}
	}
	return 0
}

// olderVersion compares numbers with dots in them.
func olderVersion(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		n, err := strconv.Atoi(x[i])
		k, err2 := strconv.Atoi(y[i])
		if err != nil || err2 != nil {
			return false
		}
		if n != k {
			return n < k
		}
	}
	return len(x) < len(y)
}

func checkMemory(sticks []memoryStick) (SetupItem, bool) {
	it := SetupItem{ID: "memory", Title: "Memory speed", State: "unknown"}
	runs, rated := 0, 0
	for _, s := range sticks {
		if s.runs == 0 {
			continue
		}
		can := max(ratedSpeed(s.part), s.rated)
		if d := float64(can) / float64(s.runs); d > 1.95 && d < 2.05 {
			s.runs *= 2 // some BIOSes give the clock, which is half
		}
		if runs == 0 || s.runs < runs {
			runs = s.runs
		}
		if can > 0 && (rated == 0 || can < rated) { // they all run as fast as the slowest one
			rated = can
		}
	}
	if runs == 0 {
		return it, false
	}
	switch {
	case rated == 0:
		it.Detail = fmt.Sprintf("Running at %d MT/s. This PC doesn't say what the memory is rated for.", runs)
	case float64(runs) < float64(rated)*.97:
		it.State = "warn"
		it.Detail = fmt.Sprintf("Rated for %d MT/s but running at %d. Turn on EXPO or XMP in the BIOS.", rated, runs)
		if len(sticks) > 2 {
			it.Detail += fmt.Sprintf(" With %d sticks the PC may not manage the full speed.", len(sticks))
		} else {
			it.Detail += " That counts as overclocking, so turn it back off if the PC gets unstable."
		}
	default:
		it.State, it.Detail = "ok", fmt.Sprintf("Running at %d MT/s, its full speed.", runs)
	}
	return it, true
}

func checkSetup(f setupFacts) []SetupItem {
	out := []SetupItem{}
	add := func(id, state, title, detail string, open bool) {
		out = append(out, SetupItem{ID: id, State: state, Title: title, Detail: detail, CanOpen: open})
	}
	if it, ok := checkMemory(f.memory); ok {
		out = append(out, it)
	}
	for _, s := range f.screens {
		if s.now < 24 { // 0 and 1 mean the driver's default
			continue
		}
		if s.best >= s.now+5 && float64(s.best) >= float64(s.now)*1.04 {
			add("screen:"+s.id, "warn", s.name, fmt.Sprintf("Running at %d Hz. It can do %d Hz at %d x %d. Pick that under Advanced display.", s.now, s.best, s.w, s.h), true)
		} else {
			add("screen:"+s.id, "ok", s.name, fmt.Sprintf("Running at %d Hz, the most it offers at %d x %d.", s.now, s.w, s.h), false)
		}
	}
	plan := f.plan.name
	if plan == "" {
		plan = "a plan without a name"
	}
	switch {
	case f.plan.kind == "saver":
		add("power", "warn", "Power plan", "It's on "+plan+", which holds the processor back. Pick Balanced.", true)
	case f.plan.kind == "high" && f.halves:
		add("power", "warn", "Power plan", "It's on "+plan+". On this processor that can stop AMD's driver from keeping games on the extra cache cores. Pick Balanced.", true)
	case f.plan.kind != "":
		add("power", "ok", "Power plan", "It's on "+plan+".", false)
	}
	switch {
	case f.gameMode:
		add("game-mode", "ok", "Game Mode", "It's on.", false)
	case f.halves:
		add("game-mode", "warn", "Game Mode", "It's off. AMD's driver uses it to keep games on the extra cache cores.", true)
	default:
		add("game-mode", "tip", "Game Mode", "It's off. Windows then doesn't put games first.", true)
	}
	if !f.halves {
		return out
	}
	switch f.gameBar {
	case "no":
		add("game-bar", "warn", "Xbox Game Bar", "It isn't installed. AMD's driver relies on it to tell what's a game. It's free in the Microsoft Store.", true)
	case "yes":
		add("game-bar", "ok", "Xbox Game Bar", "It's installed.", false)
	}
	switch {
	case !f.cacheDriver:
		add("chipset", "warn", "AMD chipset driver", "The 3D V-Cache part is missing, so games can land on the wrong cores. Install the chipset driver from AMD's site.", false)
	case f.chipset == "":
		add("chipset", "ok", "AMD chipset driver", "The 3D V-Cache part is there. Windows doesn't list the version.", false)
	case olderVersion(f.chipset, knownChipset):
		add("chipset", "tip", "AMD chipset driver", fmt.Sprintf("You have %s. AMD has newer ones, at least %s.", f.chipset, knownChipset), false)
	default:
		add("chipset", "ok", "AMD chipset driver", fmt.Sprintf("You have %s.", f.chipset), false)
	}
	return out
}

func demoSetup() setupFacts {
	return setupFacts{memory: []memoryStick{{part: "F5-6000J3038F16G", rated: 4800, runs: 4800}, {part: "F5-6000J3038F16G", rated: 4800, runs: 4800}},
		screens: []screenRate{{"a", "Main monitor", 2560, 1440, 60, 240}, {"b", "Ultrawide", 3440, 1440, 120, 120}},
		plan:    powerPlan{"balanced", "Balanced"}, halves: true, gameMode: true, gameBar: "yes", cacheDriver: true, chipset: "7.4.9.545"}
}

// refreshSetup looks again. It stays away while a game runs, because asking a screen for its modes
// can take a moment.
func (a *App) refreshSetup() []SetupItem {
	a.checking.Lock()
	defer a.checking.Unlock()
	if a.demo {
		a.setSetup(checkSetup(demoSetup()))
	} else if _, playing := a.runningGame(); !playing && !fullscreenApp() {
		a.setSetup(checkSetup(readSetup()))
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.Setup
}

func (a *App) setSetup(items []SetupItem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Setup = items
	a.markIgnored()
}

// markIgnored is called with a.mu held. It makes a new list, because the old one may be on its way
// to the page.
func (a *App) markIgnored() {
	items := slices.Clone(a.state.Setup)
	for i := range items {
		items[i].Ignored = slices.Contains(a.cfg.IgnoredChecks, items[i].ID)
	}
	a.state.Setup = items
}

func (a *App) ignoreCheck(id string, ignore bool) ([]SetupItem, error) {
	if id == "" || len(id) > 400 || hasControl(id) {
		return nil, errors.New("no such check")
	}
	err := a.changeConfig(func(c *Config) error {
		list := slices.DeleteFunc(slices.Clone(c.IgnoredChecks), func(x string) bool { return x == id })
		if ignore {
			if len(list) >= 60 {
				return errors.New("too many ignored checks")
			}
			list = append(list, id)
		}
		c.IgnoredChecks = list
		return nil
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	a.markIgnored()
	return a.state.Setup, err
}

// setupPages are the places in Windows where each thing is changed.
func setupPage(id string) string {
	switch {
	case strings.HasPrefix(id, "screen:"):
		return "ms-settings:display-advanced"
	case id == "power":
		return "power"
	case id == "game-mode":
		return "ms-settings:gaming-gamemode"
	case id == "game-bar":
		return "ms-windows-store://search/?query=Xbox%20Game%20Bar"
	}
	return ""
}

func (a *App) openSetup(id string) error {
	p := setupPage(id)
	if p == "" {
		return errors.New("Windows has no page for that")
	}
	if a.demo {
		return nil
	}
	return openWindowsPage(p)
}

func (a *App) setupLoop() {
	wait := 15 * time.Second // after the start of Windows there's enough to do
	if a.demo {
		wait = 0
	}
	for {
		select {
		case <-a.quit:
			return
		case <-time.After(wait):
		}
		a.refreshSetup()
		wait = 30 * time.Minute
	}
}

// parseMemory reads the memory sticks out of the BIOS's list of parts (SMBIOS, structure 17).
func parseMemory(b []byte) (out []memoryStick) {
	for len(b) >= 4 {
		kind, n := b[0], int(b[1])
		if n < 4 || n > len(b) {
			break
		}
		s, rest := b[:n], b[n:]
		texts := []string{}
		for len(rest) > 0 && rest[0] != 0 {
			i := slices.Index(rest, 0)
			if i < 0 {
				return out
			}
			texts, rest = append(texts, string(rest[:i])), rest[i+1:]
		}
		if len(texts) == 0 && len(rest) > 0 { // no texts are marked by two zeros
			rest = rest[1:]
		}
		if len(rest) == 0 {
			b = nil
		} else {
			b = rest[1:]
		}
		if kind == 127 {
			break
		}
		if kind != 17 {
			continue
		}
		num := func(at, size int) (v int) {
			if at+size > len(s) {
				return 0
			}
			for i := size - 1; i >= 0; i-- {
				v = v<<8 | int(s[at+i])
			}
			return v
		}
		text := func(at int) string {
			if i := num(at, 1); i > 0 && i <= len(texts) {
				return strings.TrimSpace(texts[i-1])
			}
			return ""
		}
		speed := func(at, more int) int {
			v := num(at, 2)
			if v == 0xffff {
				v = num(more, 4)
			}
			return v
		}
		if num(0x0c, 2) == 0 { // an empty slot
			continue
		}
		out = append(out, memoryStick{maker: text(0x17), part: text(0x1a), rated: speed(0x15, 0x54), runs: speed(0x20, 0x58)})
	}
	return out
}
