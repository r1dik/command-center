package main

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Telling which program is the game when it isn't one from Settings. The window in front doesn't
// say: with more than one screen it's often a chat or a browser, while the game goes on next to it.
// So this looks at the windows that fill a whole screen, and takes the hardest working one of those.

var screenTools = regexp.MustCompile(`(?i)^(snippingtool|screenclippinghost|sharex|lightshot|greenshot|gyrowin|flameshot|powertoys.*|gameoverlayui\d*|overwolf.*|medal.*|outplayed|rainmeter|lively.*|ea(cef|web).*|crosshair.*|displayfusion.*|logioverlay|rtss.*|msiafterburner)\.exe$`)

type screenGame struct {
	mu   sync.Mutex
	game target
	at   time.Time
	used map[uint32]usage // of the programs that filled a screen at the last look
}

// maybeGame says whether a program that fills a screen could be a game, going by its name.
func maybeGame(exe string, known map[string]bool) bool {
	low := strings.ToLower(exe)
	return low != "" && (known[low] || !notAGame.MatchString(low) && !clearDefault.MatchString(low) && !windowsOwn.MatchString(low) &&
		!antiCheat.MatchString(low) && !launchers.MatchString(low) && !screenTools.MatchString(low))
}

// look picks the game. full are the programs with a window that fills a screen, now or behind
// others. The game from last time counts until it closes, also when it's minimized, unless
// something else that fills a screen is clearly more of a game.
func (s *screenGame) look(ps []running, full []uint32, known map[string]bool, at time.Time) (target, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alive, was := false, s.game
	for _, p := range ps {
		alive = alive || was.pid != 0 && p.pid == was.pid && p.created == was.created
	}
	took := at.Sub(s.at)
	if alive && took < 2*time.Second { // too short to compare
		return was, true
	}
	if !alive {
		s.game = target{}
	}
	var best, old running
	var most, oldWork float64
	now := map[uint32]usage{}
	for _, p := range ps {
		if !slices.Contains(full, p.pid) || !maybeGame(p.name, known) {
			continue
		}
		now[p.pid] = usage{p.created, p.used}
		work := 0.0 // processor time for each second, or since it started if this is the first look
		if u, ok := s.used[p.pid]; ok && u.created == p.created && p.used >= u.used {
			work = float64(p.used-u.used) / took.Seconds()
		} else if age := float64(at.UnixNano()/100+unixEpoch) - float64(p.created); age > 0 {
			work = float64(p.used) / (age / 1e7)
		}
		if known[strings.ToLower(p.name)] {
			work += 1e12 // more than any number of cores can do
		}
		if best.pid == 0 || work > most {
			best, most = p, work
		}
		if alive && p.pid == was.pid {
			old, oldWork = p, work
		}
	}
	s.at, s.used = at, now
	if best.pid != 0 && (old.pid == 0 || most > 2*oldWork) {
		name, _ := programName(best.name, nil)
		s.game = target{name: name, pid: best.pid, created: best.created}
	}
	return s.game, s.game.pid != 0
}

// screenIsGame says whether what fills a screen is a game, going by the programs' names. Windows
// only says that something does, and that can be a film or this dashboard. When none of the names
// explains it, it counts as a game, so updates slow down to be safe.
func screenIsGame(names []string, known map[string]bool) bool {
	other := false
	for _, n := range names {
		if maybeGame(n, known) {
			return true
		}
		other = other || n != "" && !windowsOwn.MatchString(n)
	}
	return !other
}

// screenNames remembers which program a window belongs to, so the list of programs is only read
// when a new one fills a screen.
type screenNames struct {
	mu    sync.Mutex
	names map[uint32]string
	at    time.Time
}

func (s *screenNames) of(pids []uint32) (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range pids {
		if _, ok := s.names[p]; !ok || time.Since(s.at) > time.Minute { // Windows uses ids again
			all := processMap()
			s.at, s.names = time.Now(), map[uint32]string{}
			for _, q := range pids {
				s.names[q] = all[q]
			}
			break
		}
	}
	for _, p := range pids {
		out = append(out, s.names[p])
	}
	return out
}

const unixEpoch = 116444736000000000 // 1970 on the clock Windows counts from, in units of 100 ns

func (s *screenGame) has() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.game.pid != 0
}

// mayPlay says, at almost no cost, whether it's worth looking for a game that isn't listed.
func (a *App) mayPlay() bool { return a.screen.has() || fullscreenApp() }

// unlistedGame is the game that fills a screen, for when none from Settings is running.
func (a *App) unlistedGame(ps []running) (target, bool) {
	if !a.mayPlay() {
		return target{}, false
	}
	return a.screen.look(ps, fullWindows(), gameExes(a.config(), a.foundNow()), time.Now())
}
