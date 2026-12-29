package main

import (
	"encoding/binary"
	"math"
	"strings"
	"time"
	"unicode/utf16"
)

// Bound says what holds the running game back. The graphics card's load comes from its driver and
// the game's threads from Windows' list of running programs, the one Task Manager reads. The game
// itself is never opened, read or changed.
type Bound struct {
	Game   string  `json:"game"`
	By     string  `json:"by"`     // cpu, gpu, none (neither is maxed out) or idle (hardly drawing)
	GPU    float64 `json:"gpu"`    // graphics card load since the last reading, in percent
	Thread float64 `json:"thread"` // the game's busiest thread, in percent of one core
}

// A game waits on the processor when one of its threads never gets a break, however low the total
// looks on a chip with many cores. A frame cap, V-Sync or a menu leaves both with time to spare.
const (
	gpuFull, gpuStays       = 93.0, 90.0 // to become GPU bound, and to stay it
	threadFull, threadStays = 85.0, 78.0
	cpuFull                 = 95.0 // every core busy: threads take turns, so none looks full
	hardlyDrawing           = 10.0 // of what the card can do: loading, or a plain menu
	hardlyWorking           = 10.0 // a program whose busiest thread does less than this isn't what fills the card
	coasting                = 0.55 // a card this far below its top clock isn't being pushed, whatever its load says
)

type load struct {
	gpu    float64 // percent of the time the card was busy
	clock  float64 // its clock as a part of its top clock, 1 if unknown
	thread float64
	cpu    float64 // the whole processor
}

func (l load) holds(now string) string {
	full, busy := gpuFull, threadFull
	switch now {
	case "gpu":
		full = gpuStays
	case "cpu":
		busy = threadStays
	}
	switch {
	case l.gpu*l.clock < hardlyDrawing:
		return "idle"
	case l.gpu >= full && l.clock >= coasting:
		return "gpu"
	case l.thread >= busy || l.cpu >= cpuFull:
		return "cpu"
	}
	return "none"
}

// verdict changes only when two readings in a row agree, or when three in a row fit the old one no more.
type verdict struct {
	now, last string
	misses    int
}

func (v *verdict) add(l load) string {
	by := l.holds(v.now)
	switch {
	case by == v.now:
		v.misses = 0
	case by == v.last || v.misses >= 2:
		v.now, v.misses = by, 0
	default:
		v.misses++
	}
	v.last = by
	return v.now
}

// ---- the game's threads ----

type threadKey struct {
	id      uint64
	created uint64 // Windows uses ids again
}

type program struct {
	pid     uint32
	name    string
	threads map[threadKey]uint64 // processor time used so far, in units of 100 ns
}

// eachProgram reads the list NtQuerySystemInformation fills in on 64-bit Windows. base is the
// address b was filled in at, because names are given as addresses inside it.
func eachProgram(b []byte, base uint64, fn func(head []byte, name string, threads []byte)) {
	const size, each = 256, 80
	le := binary.LittleEndian
	for len(b) >= size {
		next, n := uint64(le.Uint32(b)), uint64(le.Uint32(b[4:]))
		name, long, at := "", uint64(le.Uint16(b[56:])), le.Uint64(b[64:])-base
		if at <= uint64(len(b)) && long <= uint64(len(b))-at {
			u := make([]uint16, long/2)
			for i := range u {
				u[i] = le.Uint16(b[at+uint64(i)*2:])
			}
			name = string(utf16.Decode(u))
		}
		fn(b[:size], name, b[size:size+min(n, uint64(len(b)-size)/each)*each])
		if next == 0 || next > uint64(len(b)) {
			break
		}
		b, base = b[next:], base+next
	}
}

func parsePrograms(b []byte, base uint64, want func(pid uint32, name string) bool) (out []program) {
	le := binary.LittleEndian
	eachProgram(b, base, func(head []byte, name string, threads []byte) {
		if pid := uint32(le.Uint64(head[80:])); want(pid, name) {
			p := program{pid, name, map[threadKey]uint64{}}
			for t := threads; len(t) >= 80; t = t[80:] {
				p.threads[threadKey{le.Uint64(t[48:]), le.Uint64(t[16:])}] = le.Uint64(t) + le.Uint64(t[8:])
			}
			out = append(out, p)
		}
	})
	return out
}

// running is a program as Task Manager lists it.
type running struct {
	pid, parent uint32
	session     uint32 // 0 is Windows' own, for services
	name        string
	created     uint64
	used        uint64 // processor time so far, in units of 100 ns
	memory      uint64 // its own, in bytes
}

func parseRunning(b []byte, base uint64) (out []running) {
	le := binary.LittleEndian
	eachProgram(b, base, func(h []byte, name string, _ []byte) {
		out = append(out, running{uint32(le.Uint64(h[80:])), uint32(le.Uint64(h[88:])), le.Uint32(h[100:]), name,
			le.Uint64(h[32:]), le.Uint64(h[40:]) + le.Uint64(h[48:]), le.Uint64(h[8:])})
	})
	return out
}

// family is a program and everything it started. Windows uses ids again, so a parent has to be
// older than its child.
func family(ps []running, roots ...uint32) map[uint32]bool {
	in, age := map[uint32]bool{}, map[uint32]uint64{}
	for _, p := range ps {
		age[p.pid] = p.created
	}
	for _, r := range roots {
		in[r] = true
	}
	for more := true; more; {
		more = false
		for _, p := range ps {
			if !in[p.pid] && p.pid != 0 && in[p.parent] && age[p.parent] <= p.created {
				in[p.pid], more = true, true
			}
		}
	}
	return in
}

// busiest compares two readings of the same program: its hardest working thread, in percent of
// one core, and all of them together.
func busiest(old, now program, took time.Duration) (one, all float64) {
	if took <= 0 {
		return 0, 0
	}
	for k, v := range now.threads {
		if was, ok := old.threads[k]; ok && v > was {
			p := 100 * float64(v-was) / (float64(took) / 100)
			one, all = max(one, p), all+p
		}
	}
	return min(one, 100), all
}

// ---- watching ----

type target struct {
	name   string
	exes   []string // one of the games in Settings
	pid    uint32   // or the one that fills a screen
	listed bool

	created uint64 // with pid, because Windows uses ids again
}

func (t target) is(pid uint32, name string) bool {
	if !t.listed {
		return pid == t.pid
	}
	for _, e := range t.exes {
		if strings.EqualFold(e, name) {
			return true
		}
	}
	return false
}

type boundWatch struct {
	name string
	pid  uint32
	at   time.Time
	old  map[uint32]program
	verdict
}

// next takes a new reading. The first one of a game only gives something to compare with.
func (w *boundWatch) next(t target, ps []program, at time.Time, l load) *Bound {
	if t.name != w.name || t.pid != w.pid {
		*w = boundWatch{name: t.name, pid: t.pid}
	}
	took, old, most, found := at.Sub(w.at), w.old, -1.0, false
	w.at, w.old = at, map[uint32]program{}
	for _, p := range ps {
		w.old[p.pid] = p
		if was, ok := old[p.pid]; ok {
			if one, all := busiest(was, p, took); all > most { // a game can have small helpers under its own name
				l.thread, most, found = one, all, true
			}
		}
	}
	if !found || l.gpu < 0 {
		return nil
	}
	if l.gpu >= 30 && l.thread < hardlyWorking { // something else keeps the card busy, so this isn't the game
		w.verdict = verdict{}
		return nil
	}
	by := w.add(l)
	if by == "" || !t.listed && by != "gpu" && by != "cpu" && l.gpu < 30 { // more likely a film than a game
		return nil
	}
	return &Bound{t.name, by, math.Round(l.gpu), math.Round(l.thread)}
}

// runningGame is the game from Settings that's running, if any.
func (a *App) runningGame() (target, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.state.Games {
		for _, g := range a.cfg.Games {
			if s.Running && g.Name == s.Name {
				return target{name: g.Name, exes: g.Exes, listed: true}, true
			}
		}
	}
	for _, g := range a.cfg.CoreGames {
		if a.on[g.Name] {
			return target{name: g.Name, exes: g.Exes, listed: true}, true
		}
	}
	return target{}, false
}

func (a *App) setBound(b *Bound) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Bound = b
}

func demoBound(t float64) *Bound {
	all := []Bound{{By: "cpu", GPU: 61, Thread: 97}, {By: "gpu", GPU: 98, Thread: 64}, {By: "none", GPU: 55, Thread: 48}, {By: "idle", GPU: 4, Thread: 90}}
	b := all[int(t/10)%len(all)]
	b.Game = "Some game"
	return &b
}
