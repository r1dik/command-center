package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// While a game runs, background programs such as a browser or a voice chat can be asked to use the
// cores without the extra cache, so the game has the others to itself. Only programs on a list the
// user can see and change are asked. The game, anti-cheat software and anything unknown are never
// opened. It's a preference in Windows (CPU Sets) that new programs don't inherit, and it's taken
// back when the game or Command Center closes.
//
// AMD's driver often solves this its own way: it puts the cores without the extra cache to sleep
// while a game runs. Windows ignores a preference for sleeping cores, and waking them would work
// against the driver, so nothing is moved then.

var (
	clearDefault = regexp.MustCompile(`(?i)^(msedge|chrome|firefox|brave|opera|vivaldi|zen|discord(canary|ptb)?|spotify|slack|teams|ms-teams|whatsapp(\.root)?|telegram|signal|steamwebhelper|epicgameslauncher|epicwebhelper|galaxyclient( helper)?|eadesktop|ubisoftconnect|upc|uplaywebcore|wallpaper(32|64)|onedrive|dropbox|googledrivefs|claude|chatgpt|itunes|applemusic|tidal|deezer|youtube music)\.exe$`)
	antiCheat    = regexp.MustCompile(`(?i)anti.?cheat|^eac|battleye|^be(service|daisy)|^vg(c|tray|m)\.exe|vanguard|faceit|^esea|punkbuster|^pnkbstr|xigncode|^xhunter|nprotect|gameguard|^gamemon|ricochet|javelin|mhyprot|^ace-|^sguard`)
	windowsOwn   = regexp.MustCompile(`(?i)^(explorer|applicationframehost|systemsettings|textinputhost|shellexperiencehost|shellhost|startmenuexperiencehost|searchhost|searchapp|searchindexer|taskmgr|lockapp|dwm|csrss|winlogon|wininit|services|lsass|lsaiso|smss|svchost|sihost|taskhostw|ctfmon|conhost|fontdrvhost|runtimebroker|registry|memory compression|secure system|system|system idle process|audiodg|spoolsv|msmpeng|nissrv|securityhealth\w*|smartscreen|wudfhost|dllhost|widgets|widgetservice|gamebar\w*|gamingservices\w*|commandcenter|serverhelper)(\.exe)?$`)
)

type Cleared struct {
	Game     string   `json:"game"`
	Now      bool     `json:"now"`      // it's still running
	Programs []string `json:"programs"` // moved for it
	Note     string   `json:"note"`
}

type clearApp struct {
	Exe  string `json:"exe"`
	Name string `json:"name"`
	Move bool   `json:"move"`
}

type clearSettings struct {
	On   bool       `json:"on"`
	Apps []clearApp `json:"apps"`
	Note string     `json:"note,omitempty"`
}

func gameExes(c Config, found []FoundGame) map[string]bool {
	out := map[string]bool{}
	for _, gs := range [][]Game{c.Games, c.CoreGames} {
		for _, g := range gs {
			for _, e := range g.Exes {
				out[strings.ToLower(e)] = true
			}
		}
	}
	for _, g := range found {
		for _, e := range g.Exes {
			out[strings.ToLower(e)] = true
		}
	}
	return out
}

// mayMove says whether a program is one to move, going by its name.
func mayMove(exe string, c Config, games map[string]bool) bool {
	low := strings.ToLower(exe)
	if low == "" || games[low] || antiCheat.MatchString(low) || windowsOwn.MatchString(low) {
		return false
	}
	if v, ok := c.MoveApps[low]; ok {
		return v
	}
	return clearDefault.MatchString(low)
}

// ---- when ----

// asleep is how much of each half is parked, from 0 to 1.
type asleep struct{ cache, fast float64 }

type clearing struct {
	game        string
	awake, down int
	on, stopped bool
	note        string
}

const (
	noteWait   = "Waiting to see what AMD's driver does with this game."
	noteAsleep = "AMD's driver put the faster cores to sleep, so everything stayed where it was."
	noteWrong  = "The extra cache cores went to sleep, so everything was put back."
	noteFast   = "It's set to the faster cores, so everything stayed where it was."
)

// next decides whether background programs should be out of the game's way now. AMD's driver goes
// first, and it only acts while the game is in front. So this waits until the faster cores have
// stayed awake for four readings with the game in front. Once the driver has put them to sleep, the
// game is left to it until it closes.
func (c *clearing) next(game string, front bool, s asleep) bool {
	if game != c.game {
		*c = clearing{game: game, note: noteWait}
	}
	switch {
	case c.stopped:
	case s.cache >= .5: // the wrong half
		c.awake = 0
		if c.on {
			c.on, c.stopped, c.note = false, true, noteWrong
		}
	case s.fast >= .5:
		c.awake = 0
		if c.down++; c.down >= 2 {
			c.on, c.stopped, c.note = false, true, noteAsleep
		}
	default:
		c.down = 0
		if front {
			c.awake++
		}
		if c.awake >= 4 {
			c.on, c.note = true, ""
		}
	}
	return c.on
}

// ownRoots are this app and the programs that show its window.
var ownRoots = func() []uint32 { return append(dashboardPrograms(), uint32(os.Getpid())) }

// toMove picks the programs, leaving out the game, this app, and whatever either of them started.
func toMove(ps []running, c Config, found []FoundGame, game, own map[uint32]bool, session uint32) (out []running) {
	games := gameExes(c, found)
	for _, p := range ps {
		if p.session == session && !game[p.pid] && !own[p.pid] && mayMove(p.name, c, games) {
			out = append(out, p)
		}
	}
	return out
}

// ---- moving, and putting back ----

// moved is written down before anything is moved, so it can be put back after a crash.
type moved struct {
	Sets     []uint32    `json:"sets"`
	Programs []movedItem `json:"programs"`
}

type movedItem struct {
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"` // Windows uses ids again
	name    string
}

type mover struct {
	mu      sync.Mutex
	list    moved
	refused map[uint32]uint64 // programs Windows wouldn't let it ask, so it doesn't keep trying
	watch   *exec.Cmd         // a small copy that puts things back if this one crashes
	wrote   bool
	closed  bool
}

func movedPath() string { return filepath.Join(dataDir(), "moved.json") }

// move makes the moved programs match want. alive is when each running program started.
func (m *mover) move(want []running, sets []uint32, alive map[uint32]uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(sets) == 0 {
		return
	}
	wanted, have := map[uint32]bool{}, map[uint32]bool{}
	for _, p := range want {
		wanted[p.pid] = true
	}
	m.list.Programs = slices.DeleteFunc(m.list.Programs, func(p movedItem) bool {
		if alive[p.PID] != p.Created {
			return true
		}
		if !wanted[p.PID] {
			forgetCores(p, m.list.Sets)
			return true
		}
		have[p.PID] = true
		return false
	})
	add := []movedItem{}
	for _, p := range want {
		if at, no := m.refused[p.pid]; !have[p.pid] && (!no || at != p.created) {
			add = append(add, movedItem{p.pid, p.created, p.name})
		}
	}
	if len(add) == 0 {
		return
	}
	// Written down first: without the note, a crash would leave them there.
	if writeJSON(movedPath(), moved{sets, append(slices.Clone(m.list.Programs), add...)}) != nil {
		return
	}
	if m.wrote = true; m.watch == nil {
		m.watch = startWatch()
	}
	m.list.Sets = sets
	for _, p := range add {
		if preferCores(p, sets) == nil {
			m.list.Programs = append(m.list.Programs, p)
			continue
		}
		if m.refused == nil {
			m.refused = map[uint32]uint64{}
		}
		m.refused[p.PID] = p.Created
	}
}

func (m *mover) putBack(closing bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = m.closed || closing
	for _, p := range m.list.Programs {
		forgetCores(p, m.list.Sets)
	}
	if m.wrote {
		os.Remove(movedPath())
	}
	m.list, m.refused, m.wrote = moved{}, nil, false
	if m.watch != nil {
		m.watch.Process.Kill()
		m.watch.Wait()
		m.watch = nil
	}
}

func (m *mover) names() (out []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.list.Programs {
		if n, _ := programName(soundID(p.name), nil); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// putBackLeftover undoes what a copy that crashed had moved.
func putBackLeftover() {
	var l moved
	if readJSON(movedPath(), &l) != nil {
		return
	}
	for _, p := range l.Programs {
		forgetCores(p, l.Sets)
	}
	os.Remove(movedPath())
}

// ---- the loop ----

func (a *App) setCleared(c *Cleared) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c == nil { // the game closed; what happened stays readable in Settings
		if a.state.Cleared == nil || !a.state.Cleared.Now {
			return
		}
		old := *a.state.Cleared
		old.Now, c = false, &old
	}
	a.state.Cleared = c
}

func (a *App) clearLoop() {
	if fastCores() == 0 {
		return
	}
	putBackLeftover()
	var c clearing
	var t target // the game, also one that isn't listed
	for {
		a.clearStep(&c, &t)
		select {
		case <-a.quit:
			return
		case <-a.clearWake:
		case <-time.After(10 * time.Second):
		}
	}
}

func (a *App) clearStep(c *clearing, t *target) {
	cfg := a.config()
	g, playing := a.runningGame()
	var ps []running
	if cfg.ClearWay && !playing && (t.pid != 0 || fullscreenApp()) { // a game that isn't listed
		ps = listRunning()
		g, playing = unlistedGame(ps, *t)
	}
	if !cfg.ClearWay || !playing {
		a.mover.putBack(false)
		*c, *t = clearing{}, target{}
		a.setCleared(nil)
		return
	}
	*t = g
	show := &Cleared{Game: g.name, Now: true, Programs: []string{}}
	defer a.setCleared(show)
	if cfg.Cores[g.name] == "fast" {
		a.mover.putBack(false)
		*c, show.Note = clearing{}, noteFast
		return
	}
	if c.stopped && c.game == g.name {
		show.Note = c.note
		return
	}
	if ps == nil {
		ps = listRunning()
	}
	game, alive, session, me := []uint32{}, map[uint32]uint64{}, uint32(0), uint32(os.Getpid())
	for _, p := range ps {
		if alive[p.pid] = p.created; g.is(p.pid, p.name) {
			game = append(game, p.pid)
		}
		if p.pid == me {
			session = p.session
		}
	}
	playedBy := family(ps, game...)
	front, _ := foreground()
	sets, s := readSets(fastCores())
	if !c.next(g.name, playedBy[front.pid], s) {
		a.mover.putBack(false)
		show.Note = c.note
		return
	}
	own := family(ps, ownRoots()...)
	a.mover.move(toMove(ps, cfg, a.foundNow(), playedBy, own, session), sets, alive)
	show.Programs = append(show.Programs, a.mover.names()...)
}

// unlistedGame is whatever fills the screen, unless it's known to be something else. was is the one
// from last time: it counts until it closes, also when another window is in front.
func unlistedGame(ps []running, was target) (target, bool) {
	for _, p := range ps {
		if was.pid != 0 && p.pid == was.pid {
			if n, _ := programName(p.name, nil); n == was.name {
				return was, true
			}
		}
	}
	if !fullscreenApp() {
		return target{}, false
	}
	t, ok := foreground()
	if !ok {
		return target{}, false
	}
	for _, p := range ps {
		if p.pid == t.pid && !notAGame.MatchString(p.name) && !clearDefault.MatchString(p.name) && !windowsOwn.MatchString(p.name) {
			t.name, _ = programName(p.name, nil)
			return t, true
		}
	}
	return target{}, false
}

// foundNow is the list of games on this PC if it has been made already. It never waits for it.
func (a *App) foundNow() []FoundGame {
	if !a.finding.TryLock() {
		return nil
	}
	defer a.finding.Unlock()
	return a.found
}

// ---- Settings ----

func (a *App) clearSettings() *clearSettings {
	cfg := a.config()
	s := &clearSettings{On: cfg.ClearWay, Apps: []clearApp{}}
	a.mu.Lock()
	if c := a.state.Cleared; c != nil && c.Game != "" {
		if s.Note = "Latest game, " + c.Game + ": "; len(c.Programs) > 0 {
			s.Note += "moved " + strings.Join(c.Programs, ", ") + "."
		} else if c.Note != "" {
			s.Note += c.Note
		} else {
			s.Note += "nothing on the list was running."
		}
	}
	a.mu.Unlock()
	games, seen := gameExes(cfg, a.foundNow()), map[string]bool{}
	add := func(exe string) {
		low := strings.ToLower(exe)
		if seen[low] || low == "" || games[low] || antiCheat.MatchString(low) || windowsOwn.MatchString(low) {
			return
		}
		seen[low] = true
		n, _ := programName(exe, nil)
		s.Apps = append(s.Apps, clearApp{low, n, mayMove(low, cfg, games)})
	}
	for exe := range cfg.MoveApps {
		add(exe)
	}
	if a.demo {
		s.Note = "Latest game, Some game: moved Discord, Firefox, Spotify."
		for _, e := range []string{"Discord.exe", "firefox.exe", "Spotify.exe", "obs64.exe"} {
			add(e)
		}
	}
	for _, n := range processNames() {
		if clearDefault.MatchString(n) {
			add(n)
		}
	}
	for _, n := range windowPrograms() {
		add(n)
	}
	sort.Slice(s.Apps, func(i, j int) bool { return strings.ToLower(s.Apps[i].Name) < strings.ToLower(s.Apps[j].Name) })
	return s
}

// setClear keeps only choices that differ from the usual list.
func setClear(c *Config, s *clearSettings) error {
	if len(s.Apps) > 300 {
		return errors.New("too many background programs")
	}
	out := map[string]bool{}
	for _, x := range s.Apps {
		low := strings.ToLower(x.Exe)
		if !coreProgram.MatchString(low) {
			return errors.New("that isn't a program name")
		}
		if x.Move != clearDefault.MatchString(low) {
			out[low] = x.Move
		}
	}
	c.ClearWay, c.MoveApps = s.On, out
	return nil
}
