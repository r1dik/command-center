package main

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// What's slowing me down: the programs that use the most processor and memory, from the list Task
// Manager uses. It's only read while the list is open. Closing one always takes the user's own
// press. It asks the program first, like the X on its window does, and only ends it by force on a
// second, separate press.

type SlowProgram struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`    // percent of the whole processor
	Memory float64 `json:"memory"` // GB
	Kind   string  `json:"kind"`   // game, self, guard (anti-cheat), windows, service, or empty for a program that can be closed
	Lose   string  `json:"lose,omitempty"`
}

type SlowList struct {
	Programs []SlowProgram `json:"programs"`
	Says     string        `json:"says"`
}

type usage struct{ created, used uint64 }

type slowWatch struct {
	mu   sync.Mutex
	at   time.Time
	used map[uint32]usage
}

const selfID, gameID = "self", "game" // no program can be called this: they all end in .exe

var (
	launchers = regexp.MustCompile(`(?i)^(steam|steamwebhelper|epicgameslauncher|epicwebhelper|battle\.net|agent|galaxyclient.*|eadesktop|eabackgroundservice|upc|ubisoftconnect|uplaywebcore|riotclient.*|bsglauncher|rockstar.*|launcher|jagexlauncher|xboxpcapp|xboxapp)\.exe$`)
	losing    = []struct {
		re   *regexp.Regexp
		what string
	}{
		{launchers, "A game started from it may close too."},
		{regexp.MustCompile(`(?i)^(msedge|chrome|firefox|brave|opera|vivaldi|zen)\.exe$`), "All its windows close, and what you typed on a page may be lost."},
		{regexp.MustCompile(`(?i)^(discord\w*|teams|ms-teams|slack|zoom|telegram|whatsapp.*|signal|ts3client.*|teamspeak|mumble)\.exe$`), "You'd leave a call you're in."},
		{regexp.MustCompile(`(?i)^(obs(32|64)?|streamlabs.*|medal\w*|xsplit.*|nvcontainer|nvidia.*|outplayed|overwolf)\.exe$`), "A recording or stream would stop."},
		{regexp.MustCompile(`(?i)^wallpaper(32|64)\.exe$`), "Your moving wallpaper goes until you open it again."},
	}
	windowsNames = map[string]string{"msmpeng.exe": "Windows antivirus", "svchost.exe": "Windows services", "searchindexer.exe": "Windows Search", "searchhost.exe": "Windows Search", "tiworker.exe": "Windows Update",
		"trustedinstaller.exe": "Windows Update", "dwm.exe": "Windows desktop", "explorer.exe": "Windows Explorer", "system": "Windows", "memory compression": "Windows memory compression", "registry": "Windows registry", "audiodg.exe": "Windows sound", "vmmem": "Virtual machine", "vmmemwsl": "Linux on Windows"}
)

func whatYouLose(exe string) string {
	for _, l := range losing {
		if l.re.MatchString(exe) {
			return l.what
		}
	}
	return "Anything unsaved in it may be lost."
}

// slowScene is what a program in the list has to be told apart from.
type slowScene struct {
	game, own map[uint32]bool
	gameName  string
	games     map[string]bool // programs known as games
	session   uint32
}

// place says what a program goes by in the list, and what sort it is.
func (s slowScene) place(p running) (id, name, kind string) {
	low := strings.ToLower(p.name)
	switch {
	case s.game[p.pid]:
		return gameID, s.gameName, "game"
	case s.own[p.pid]:
		return selfID, windowTitle, "self"
	case low == "" || p.pid == 0:
		return "", "", ""
	}
	id = soundID(low)
	name, _ = programName(soundID(p.name), nil)
	if id == low { // keep the capitals
		name, _ = programName(p.name, nil)
	}
	if n := windowsNames[low]; n != "" {
		name = n
	}
	switch {
	case antiCheat.MatchString(low):
		return id, name, "guard"
	case windowsOwn.MatchString(low) || windowsNames[low] != "" || !strings.HasSuffix(low, ".exe"):
		return id, name, "windows"
	case p.session != s.session:
		return id, name, "service"
	}
	if s.games[low] {
		return id, name, "game"
	}
	return id, name, ""
}

// slowList puts two readings side by side. took is the time between them.
func slowList(ps []running, was map[uint32]usage, took time.Duration, cpus int, s slowScene) []SlowProgram {
	by := map[string]*SlowProgram{}
	for _, p := range ps {
		id, name, kind := s.place(p)
		if id == "" {
			continue
		}
		x := by[id]
		if x == nil {
			x = &SlowProgram{ID: id, Name: name, Kind: kind}
			if by[id] = x; kind == "" {
				x.Lose = whatYouLose(id)
			}
		} else if x.Kind == "" && kind != "" { // one of them mustn't be touched, so none is
			x.Kind, x.Lose = kind, ""
		}
		x.Memory += float64(p.memory) / (1 << 30)
		if old, ok := was[p.pid]; took > 0 && ok && old.created == p.created && p.used > old.used {
			x.CPU += 100 * float64(p.used-old.used) / (float64(took) / 100) / float64(cpus)
		}
	}
	all := []SlowProgram{}
	for _, x := range by {
		x.CPU, x.Memory = math.Round(min(x.CPU, 100)*10)/10, math.Round(x.Memory*10)/10
		all = append(all, *x)
	}
	first := func(less func(a, b SlowProgram) bool) {
		sort.Slice(all, func(i, j int) bool {
			if less(all[i], all[j]) != less(all[j], all[i]) {
				return less(all[i], all[j])
			}
			return all[i].ID < all[j].ID
		})
	}
	keep := map[string]bool{gameID: true}
	first(func(a, b SlowProgram) bool { return a.Memory > b.Memory })
	for _, x := range all[:min(5, len(all))] {
		keep[x.ID] = keep[x.ID] || x.Memory >= .3
	}
	first(func(a, b SlowProgram) bool { return a.CPU > b.CPU })
	for _, x := range all[:min(6, len(all))] {
		keep[x.ID] = keep[x.ID] || x.CPU >= .3
	}
	first(func(a, b SlowProgram) bool {
		if (a.ID == gameID) != (b.ID == gameID) {
			return a.ID == gameID
		}
		return a.CPU > b.CPU || a.CPU == b.CPU && a.Memory > b.Memory
	})
	return slices.DeleteFunc(all, func(x SlowProgram) bool { return !keep[x.ID] })
}

// slowSays is the answer in a sentence or two.
func slowSays(list []SlowProgram, ram float64, playing string, bound *Bound) string {
	var busy, big SlowProgram
	for _, x := range list {
		if x.ID == gameID || x.ID == selfID {
			continue
		}
		if x.CPU > busy.CPU {
			busy = x
		}
		if x.Memory > big.Memory && x.Kind == "" {
			big = x
		}
	}
	says := []string{}
	if ram >= 90 {
		says = append(says, fmt.Sprintf("Memory is nearly full, at %.0f%%.", ram))
		if big.Memory >= .5 {
			says = append(says, fmt.Sprintf("%s holds the most you can close, %.1f GB.", big.Name, big.Memory))
		}
	}
	if busy.CPU >= 5 {
		says = append(says, fmt.Sprintf("%s is using %.0f%% of the processor.", busy.Name, busy.CPU))
	}
	switch {
	case len(says) > 0:
	case playing != "":
		says = append(says, "Nothing besides your game is using much.")
	default:
		says = append(says, "Nothing is using much right now.")
	}
	if playing != "" && bound != nil && bound.By == "gpu" {
		says = append(says, "The graphics card is what holds your game back, so closing programs won't help much.")
	}
	return strings.Join(says, " ")
}

// ownFamily is this app and the Edge that shows its window, but not other apps it has started.
func ownFamily(ps []running, me uint32) map[uint32]bool {
	name := ""
	for _, p := range ps {
		if p.pid == me {
			name = p.name
		}
	}
	return family(slices.DeleteFunc(slices.Clone(ps), func(p running) bool {
		return !strings.EqualFold(p.name, name) && !strings.EqualFold(p.name, "msedge.exe")
	}), ownRoots()...)
}

func (a *App) slowScene(ps []running) slowScene {
	s := slowScene{own: ownFamily(ps, ownPID()), games: gameExes(a.config(), a.foundNow())}
	me := ownPID()
	g, playing := a.runningGame()
	if !playing {
		g, playing = unlistedGame(ps, target{})
	}
	pids := []uint32{}
	for _, p := range ps {
		if p.pid == me {
			s.session = p.session
		}
		if playing && g.is(p.pid, p.name) {
			pids = append(pids, p.pid)
		}
	}
	if len(pids) > 0 {
		s.gameName, s.game = g.name, family(ps, pids...)
	}
	return s
}

func (a *App) slowPrograms() SlowList {
	if a.demo {
		l := []SlowProgram{{gameID, "Some game", 31.4, 11.2, "game", ""}, {"firefox.exe", "Firefox", 7.2, 4.6, "", whatYouLose("firefox.exe")}, {"msmpeng.exe", "Windows antivirus", 3.1, .4, "windows", ""}, {"discord.exe", "Discord", 1.3, .7, "", whatYouLose("discord.exe")},
			{selfID, windowTitle, .4, .3, "self", ""}, {"a program with quite a long name.exe", "A program with quite a long name", .2, 1.9, "", whatYouLose("")}, {"steam.exe", "Steam", .1, .9, "", whatYouLose("steam.exe")}}
		return SlowList{l, slowSays(l, 47, "Some game", nil)}
	}
	w := &a.slow
	w.mu.Lock()
	defer w.mu.Unlock()
	read := func() []running {
		ps := listRunning()
		w.at, w.used = time.Now(), make(map[uint32]usage, len(ps))
		for _, p := range ps {
			w.used[p.pid] = usage{p.created, p.used}
		}
		return ps
	}
	if time.Since(w.at) > 15*time.Second { // just opened: there's nothing to compare with yet
		read()
	}
	if d := time.Second - time.Since(w.at); d > 0 {
		time.Sleep(d)
	}
	at, was := w.at, w.used
	ps := read()
	s := a.slowScene(ps)
	l := slowList(ps, was, w.at.Sub(at), runtime.NumCPU(), s)
	a.mu.Lock()
	defer a.mu.Unlock()
	return SlowList{l, slowSays(l, a.state.Metrics["ram.pct"], s.gameName, a.state.Bound)}
}

type slowClosed struct {
	Left int    `json:"left"` // how many of its programs are still open
	Says string `json:"says,omitempty"`
}

// closeProgram asks a program to close, or ends it. It looks at the list afresh, so a page that's
// behind can't close something it shouldn't.
func (a *App) closeProgram(id string, force bool) (slowClosed, error) {
	if a.demo {
		if force || id == "steam.exe" {
			return slowClosed{}, nil
		}
		return slowClosed{1, stillOpen}, nil
	}
	ps := listRunning()
	s := a.slowScene(ps)
	mine := []running{}
	for _, p := range ps {
		if x, _, kind := s.place(p); x == id {
			if kind != "" {
				return slowClosed{}, errors.New("Command Center doesn't close that one")
			}
			mine = append(mine, p)
		}
	}
	if len(mine) == 0 {
		return slowClosed{}, nil
	}
	left := func() (n int) {
		now := map[uint32]uint64{}
		for _, p := range listRunning() {
			now[p.pid] = p.created
		}
		for _, p := range mine {
			if now[p.pid] == p.created {
				n++
			}
		}
		return n
	}
	if force {
		if err := endPrograms(mine); err != nil {
			return slowClosed{}, err
		}
	} else if asked, err := askToClose(mine); err != nil {
		return slowClosed{}, err
	} else if asked == 0 {
		return slowClosed{len(mine), "It has no open window to close."}, nil
	}
	n := 0
	for range 10 {
		time.Sleep(400 * time.Millisecond)
		if n = left(); n == 0 {
			return slowClosed{}, nil
		}
	}
	if force {
		return slowClosed{}, errors.New("Windows couldn't end it")
	}
	return slowClosed{n, stillOpen}, nil
}

const stillOpen = "It's still running. It may be asking you something, or it stays by the clock."
