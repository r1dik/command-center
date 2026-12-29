package main

import (
	"encoding/binary"
	"testing"
	"time"
	"unicode/utf16"
)

func TestHolds(t *testing.T) {
	for _, c := range []struct {
		name string
		l    load
		now  string
		want string
	}{
		{"card at its limit", load{98, .9, 60, 25}, "", "gpu"},
		{"card at its power limit", load{99, .75, 60, 25}, "", "gpu"},
		{"both at their limit", load{97, .9, 99, 40}, "", "gpu"},
		{"one busy thread, low total", load{62, .9, 97, 14}, "", "cpu"},
		{"every core busy", load{62, .9, 60, 98}, "", "cpu"},
		{"frame cap", load{60, .8, 50, 12}, "", "none"},
		{"frame cap, card slowed down so its load looks high", load{96, .4, 50, 12}, "", "none"},
		{"loading", load{4, .8, 100, 60}, "", "idle"},
		{"menu, card slowed down", load{25, .2, 20, 5}, "", "idle"},
		{"card just under", load{91, .9, 60, 20}, "", "none"},
		{"card just under, was at its limit", load{91, .9, 60, 20}, "gpu", "gpu"},
		{"thread just under", load{70, .9, 80, 20}, "none", "none"},
		{"thread just under, was at its limit", load{70, .9, 80, 20}, "cpu", "cpu"},
		{"clock unknown", load{97, 1, 60, 20}, "", "gpu"},
	} {
		if got := c.l.holds(c.now); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestVerdict(t *testing.T) {
	g, c, n := load{98, .9, 50, 20}, load{60, .9, 97, 20}, load{60, .9, 50, 20}
	var v verdict
	for i, s := range []struct {
		l    load
		want string
	}{{g, ""}, {g, "gpu"}, {c, "gpu"}, {g, "gpu"}, {c, "gpu"}, {c, "cpu"}, {g, "cpu"}, {n, "cpu"}, {g, "gpu"}} {
		if got := v.add(s.l); got != s.want {
			t.Errorf("reading %d: got %q, want %q", i, got, s.want)
		}
	}
}

// rawPrograms lays programs out the way Windows does, as if at address base.
func rawPrograms(base uint64, ps []program) []byte {
	le, out := binary.LittleEndian, []byte{}
	for i, p := range ps {
		b := make([]byte, 256)
		le.PutUint32(b[4:], uint32(len(p.threads)))
		le.PutUint64(b[80:], uint64(p.pid))
		for k, v := range p.threads {
			th := make([]byte, 80)
			le.PutUint64(th, v/4)
			le.PutUint64(th[8:], v-v/4)
			le.PutUint64(th[16:], k.created)
			le.PutUint64(th[48:], k.id)
			b = append(b, th...)
		}
		u := utf16.Encode([]rune(p.name))
		le.PutUint16(b[56:], uint16(2*len(u)))
		le.PutUint64(b[64:], base+uint64(len(out)+len(b)))
		for _, c := range u {
			b = le.AppendUint16(b, c)
		}
		for len(b)%8 != 0 {
			b = append(b, 0)
		}
		if i < len(ps)-1 {
			le.PutUint32(b, uint32(len(b)))
		}
		out = append(out, b...)
	}
	return out
}

func TestPrograms(t *testing.T) {
	th := func(v ...uint64) map[threadKey]uint64 {
		m := map[threadKey]uint64{}
		for i, x := range v {
			m[threadKey{uint64(i + 1), 7}] = x
		}
		return m
	}
	const base = 0x1_2345_6000
	raw := rawPrograms(base, []program{{0, "", th(5)}, {40, "Game.exe", th(100, 200)}, {41, "Other.exe", th(1)}, {42, "Gäme.exe", th(3)}})
	game := target{name: "G", exes: []string{"GAME.exe", "gäme.exe"}, listed: true}
	ps := parsePrograms(raw, base, game.is)
	if len(ps) != 2 || ps[0].pid != 40 || ps[0].name != "Game.exe" || ps[0].threads[threadKey{2, 7}] != 200 || ps[1].name != "Gäme.exe" {
		t.Fatalf("%+v", ps)
	}
	if ps := parsePrograms(raw, base, target{pid: 41}.is); len(ps) != 1 || ps[0].name != "Other.exe" {
		t.Errorf("by number: %+v", ps)
	}
	for n := range raw { // cut short anywhere, or with bad addresses: no crash
		parsePrograms(raw[:n], base, func(uint32, string) bool { return true })
		parsePrograms(raw[:n], base+uint64(n)*3, func(uint32, string) bool { return true })
	}

	// 5 seconds are 50 million units. A thread that is new, or whose number is used again, has nothing to compare with.
	was := program{threads: map[threadKey]uint64{{1, 7}: 1000, {2, 7}: 0, {3, 7}: 9e9}}
	now := program{threads: map[threadKey]uint64{{1, 7}: 1000 + 48e6, {2, 7}: 5e6, {3, 8}: 5, {4, 9}: 49e6}}
	if one, all := busiest(was, now, 5*time.Second); one != 96 || all != 106 {
		t.Error(one, all)
	}
}

func TestBoundWatch(t *testing.T) {
	game := target{name: "Game", exes: []string{"g.exe"}, listed: true}
	film := target{name: "Film", pid: 9}
	var w boundWatch
	at, used := time.Now(), uint64(0)
	step := func(tg target, gpu, busy float64) string {
		at, used = at.Add(5*time.Second), used+uint64(busy*5e5)
		b := w.next(tg, []program{{9, "g.exe", map[threadKey]uint64{{1, 1}: used}}, {10, "g.exe", map[threadKey]uint64{{2, 1}: 0}}}, at, load{gpu: gpu, clock: 1})
		if b == nil {
			return ""
		}
		if b.Game != tg.name || b.Thread != busy || b.GPU != gpu {
			t.Errorf("%+v, want %v and %v", *b, gpu, busy)
		}
		return b.By
	}
	for i, c := range []struct {
		tg        target
		gpu, busy float64
		want      string
	}{
		{game, 60, 97, ""}, {game, 60, 97, ""}, {game, 60, 97, "cpu"}, {game, 98, 40, "cpu"}, {game, 98, 40, "gpu"}, {game, 60, 40, "gpu"}, {game, 60, 40, "none"},
		{film, 12, 30, ""}, {film, 12, 30, ""}, {film, 12, 30, ""}, {film, 40, 30, "none"},
		{game, 71, 8, ""}, {game, 67, 1, ""}, {game, 67, 1, ""}, {game, 67, 50, ""}, {game, 67, 50, "none"}, // as good as asleep while the card works: that isn't the game
		{film, 50, 90, ""}, {game, 50, 90, ""}, {game, -1, 90, ""}, // another program starts over, and an unknown load says nothing
	} {
		if got := step(c.tg, c.gpu, c.busy); got != c.want {
			t.Errorf("reading %d: got %q, want %q", i, got, c.want)
		}
	}
	if b := w.next(game, nil, at.Add(time.Second), load{gpu: 60, clock: 1}); b != nil {
		t.Error("a game that isn't there", *b)
	}
}

func TestRunningGame(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.Games = []Game{{Name: "One", Exes: []string{"one.exe"}}, {Name: "Two", Exes: []string{"two.exe"}}}
	a.state.Games = []GameState{{Name: "One"}, {Name: "Two"}}
	if g, ok := a.runningGame(); ok {
		t.Error("nothing runs", g)
	}
	a.state.Games[1].Running = true
	if g, ok := a.runningGame(); !ok || g.name != "Two" || !g.is(1, "TWO.EXE") || g.is(1, "one.exe") {
		t.Error(g, ok)
	}
}
