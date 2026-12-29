package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func drawGrid(ps []Panel, in string) string {
	rows := 0
	for _, p := range ps {
		if p.In == in {
			rows = max(rows, p.Row+p.H-1)
		}
	}
	g := make([][]byte, rows)
	for i := range g {
		g[i] = []byte(strings.Repeat(".", gridCols))
	}
	key, n := "", 0
	for _, p := range ps {
		if p.In != in {
			continue
		}
		c := byte('A' + n)
		n++
		key += fmt.Sprintf(" %c=%s", c, p.ID)
		for r := p.Row - 1; r < p.Row+p.H-1; r++ {
			for k := p.Col - 1; k < p.Col+p.W-1; k++ {
				g[r][k] = c
			}
		}
	}
	return string(joinLines(g)) + key
}

func joinLines(g [][]byte) []byte {
	var out []byte
	for _, l := range g {
		out = append(append(out, l...), '\n')
	}
	return out
}

// wholeLayout checks that nothing overlaps or sticks out, and counts what's empty on the first screen.
func wholeLayout(t *testing.T, ps []Panel, in string) int {
	t.Helper()
	b := &board{}
	for i := range ps {
		p := ps[i]
		if p.In != in {
			continue
		}
		if p.Col < 1 || p.Row < 1 || p.Col+p.W-1 > gridCols || p.W < 2 || p.H < 2 || in != "" && p.Row+p.H-1 > gridRows {
			t.Errorf("%s is off the grid: %+v", p.ID, p.spot())
		}
		for j := range ps[:i] {
			if overlaps(p, ps[j]) {
				t.Errorf("%s overlaps %s", p.ID, ps[j].ID)
			}
		}
		b.take(&p)
	}
	if t.Failed() {
		t.Log("\n" + drawGrid(ps, in))
	}
	return b.blank()
}

// A full dashboard: the player on top, lists left and right, small panels below.
func fullLayout() []Panel {
	return []Panel{
		{ID: "gpu", Type: "stat", Title: "Graphics card", Col: 9, Row: 10, W: 3, H: 3, Metrics: []string{"gpu.temp", "gpu.usage"}},
		{ID: "cpu", Type: "stat", Title: "Processor", Col: 5, Row: 10, W: 4, H: 3, Metrics: []string{"cpu.usage"}},
		{ID: "gpu-power", Type: "chart", Title: "Power", Col: 12, Row: 10, W: 4, H: 3, Metrics: []string{"gpu.power"}},
		{ID: "memory", Type: "meters", Title: "Memory", Col: 1, Row: 1, W: 4, H: 6, Metrics: []string{"ram.pct", "disk.*"}},
		{ID: "services", Type: "services", Title: "Services", Col: 23, Row: 1, W: 2, H: 4},
		{ID: "load", Type: "chart", Title: "Load", Col: 1, Row: 10, W: 4, H: 3, Metrics: []string{"gpu.usage", "cpu.usage"}},
		{ID: "games", Type: "game", Title: "Games", Col: 16, Row: 10, W: 4, H: 3},
		{ID: "server", Type: "meters", Title: "Server", Col: 1, Row: 7, W: 4, H: 3, Metrics: []string{"server.cpu", "server.ram_pct"}},
		{ID: "amp", Type: "amp", Title: "AMP", Col: 20, Row: 1, W: 3, H: 4},
		{ID: "containers", Type: "containers", Title: "Containers", Col: 20, Row: 5, W: 5, H: 8},
		{ID: "now-playing", Type: "media", Col: 5, Row: 1, W: 15, H: 6},
		{ID: "mixer", Type: "mixer", Title: "Volume", Col: 5, Row: 7, W: 7, H: 3},
		{ID: "up-next", Type: "upnext", Title: "Up next", Col: 12, Row: 7, W: 8, H: 3},
		{ID: "osrs", Type: "osrs", Title: "OSRS", Col: 1, Row: 13, W: 12, H: 8},
	}
}

func places(ps []Panel) string {
	s := []string{}
	for _, p := range ps {
		if p.In != tileOff {
			s = append(s, fmt.Sprint(p.ID, p.In, p.spot()))
		}
	}
	slices.Sort(s)
	return strings.Join(s, " ")
}

func choice(t *testing.T, ps []Panel, id string, folded bool) TileWant {
	t.Helper()
	for _, w := range tileChoices(ps) {
		if w.ID == id {
			w.Folded = folded
			return w
		}
	}
	t.Fatal("no tile", id)
	return TileWant{}
}

func TestTiles(t *testing.T) {
	for name, ps := range map[string][]Panel{"full": fullLayout(), "new": defaultConfig().Panels} {
		t.Run(name, func(t *testing.T) {
			open := places(ps)
			set := func(want ...TileWant) {
				t.Helper()
				next, err := setTiles(slices.Clone(ps), want)
				if err != nil {
					t.Fatal(err)
				}
				ps = next
				wholeLayout(t, ps, "")
				for _, p := range ps {
					if p.isFolded() {
						wholeLayout(t, ps, p.ID)
					}
				}
			}
			if pc := choice(t, ps, "pc-tile", true); strings.Join(slices.Sorted(slices.Values(pc.Panels)), " ") != "cpu gpu gpu-power load memory" {
				t.Error("pc", pc.Panels)
			}
			if s := choice(t, ps, "server-tile", true); strings.Join(slices.Sorted(slices.Values(s.Panels)), " ") != "amp containers server services" {
				t.Error("server", s.Panels)
			}
			set(choice(t, ps, "pc-tile", true), choice(t, ps, "server-tile", true))
			both := places(ps)
			t.Logf("both\n%s\npc\n%s\nserver\n%s", drawGrid(ps, ""), drawGrid(ps, "pc-tile"), drawGrid(ps, "server-tile"))
			if n := wholeLayout(t, ps, ""); name == "full" && n > 0 {
				t.Errorf("%d empty places", n)
			}
			set(choice(t, ps, "server-tile", false))
			t.Logf("pc only\n%s", drawGrid(ps, ""))
			pcOnly := places(ps)
			set(choice(t, ps, "pc-tile", false))
			if places(ps) != open {
				t.Errorf("unfolding changed the open layout:\n%s\n%s", open, places(ps))
			}
			set(choice(t, ps, "server-tile", true))
			t.Logf("server only\n%s", drawGrid(ps, ""))
			set(choice(t, ps, "server-tile", false), choice(t, ps, "pc-tile", true))
			if places(ps) != pcOnly {
				t.Error("a layout wasn't remembered")
			}
			set(choice(t, ps, "server-tile", true))
			if places(ps) != both {
				t.Error("the layout with both wasn't remembered")
			}
			// a panel that moves, one that joins a tile and one that leaves it
			set(TileWant{"pc-tile", "PC", true, []string{"cpu", "gpu", "gpu-power", "memory"}}, TileWant{"server-tile", "Server", true, []string{"amp", "containers", "server", "services", "load"}})
			if p := ps[indexPanel(ps, "load")]; p.In != "server-tile" {
				t.Error("load is in", p.In)
			}
			set(TileWant{"server-tile", "Server", true, []string{"amp", "containers"}})
			for _, id := range []string{"load", "server", "services"} {
				if ps[indexPanel(ps, id)].In != "" {
					t.Error(id, "is still folded")
				}
			}
			set(choice(t, ps, "pc-tile", false), choice(t, ps, "server-tile", false))
			if places(ps) != open {
				t.Error("the open layout changed after all that")
			}
		})
	}
}

// Whatever is on the dashboard, folding keeps every panel and never lets two overlap.
func TestTilesAnyLayout(t *testing.T) {
	kinds := []Panel{{Type: "stat", Metrics: []string{"gpu.temp"}}, {Type: "chart", Metrics: []string{"cpu.usage"}}, {Type: "meters", Metrics: []string{"disk.*"}}, {Type: "services"}, {Type: "containers"}, {Type: "amp"}, {Type: "note", Text: "x"}, {Type: "clock"}, {Type: "meters", Metrics: []string{"server.cpu"}}, {Type: "media"}, {Type: "upnext"}}
	for seed := range 60 {
		var ps []Panel
		x := uint32(seed*7919 + 1)
		rnd := func(n int) int { x ^= x << 13; x ^= x >> 17; x ^= x << 5; return int(x>>1) % n }
		for i := range 2 + rnd(20) {
			p := kinds[rnd(len(kinds))]
			p.ID, p.W, p.H = fmt.Sprint("p", i), 2+rnd(9), 2+rnd(6)
			place(&p, ps)
			ps = append(ps, p)
		}
		open := places(ps)
		var want []TileWant
		for _, w := range tileChoices(ps) {
			w.Folded = true
			want = append(want, w)
		}
		if len(want) == 0 {
			continue
		}
		next, err := setTiles(slices.Clone(ps), want)
		if err != nil {
			t.Fatal(seed, err)
		}
		if len(next) != len(ps)+len(want) {
			t.Fatal(seed, "panels got lost")
		}
		wholeLayout(t, next, "")
		for _, w := range want {
			wholeLayout(t, next, w.ID)
		}
		for i := range want {
			want[i].Folded = false
		}
		if next, err = setTiles(next, want); err != nil || places(next) != open {
			t.Fatal(seed, "the open layout changed", err)
		}
	}
}

func TestTileChanges(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.Panels = fullLayout()
	open := places(a.cfg.Panels)
	call := func(name, args string, ok bool) string {
		t.Helper()
		s, err := a.callTool(name, json.RawMessage(args))
		if (err == nil) != ok {
			t.Fatalf("%s %s: %v", name, args, err)
		}
		wholeLayout(t, a.cfg.Panels, "")
		return s
	}
	at := func(id string) Panel { return a.cfg.Panels[indexPanel(a.cfg.Panels, id)] }
	if l := a.layoutLocked(); !l.OfferTiles || len(l.Tiles) != 2 || l.Tiles[0].Folded {
		t.Errorf("no offer: %+v", l.Tiles)
	}
	call("set_tile", `{"id":"pc-tile"}`, true)
	if l := a.layoutLocked(); l.OfferTiles || !l.Tiles[0].Folded {
		t.Error("still offered, or not folded")
	}
	// Claude can't hide what has to stay in sight, or break into a tile's own fields
	call("set_tile", `{"id":"x","title":"X","panels":["now-playing"]}`, false)
	call("set_tile", `{"id":"x","title":"X","panels":["nope"]}`, false)
	call("set_tile", `{"id":"x","title":"X","panels":[]}`, false)
	call("set_tile", `{"id":"games","title":"X","panels":["cpu"]}`, false)
	call("set_panel", `{"id":"x","type":"tile"}`, false)
	call("set_panel", `{"id":"pc-tile","type":"note","text":"x"}`, false)
	call("set_panel", `{"id":"cpu","in":""}`, true)
	call("set_panel", `{"id":"up-next","in":"pc-tile"}`, false)
	call("set_panel", `{"id":"pc-tile","panels":["cpu"]}`, false)
	call("set_panel", `{"id":"cpu","type":"media"}`, false)
	if at("cpu").In != "pc-tile" || len(at("pc-tile").Panels) != 5 {
		t.Error("the tile changed", at("pc-tile"))
	}
	// changing a folded panel changes it inside the tile only
	call("set_panel", `{"id":"cpu","title":"CPU"}`, true)
	call("set_panel", `{"id":"cpu","row":12}`, false)
	call("set_panel", `{"id":"extra","type":"clock"}`, true)
	call("remove_panel", `{"id":"load"}`, true)
	call("undo", `{}`, true)
	if at("load").In != "pc-tile" || !slices.Contains(at("pc-tile").Panels, "load") {
		t.Error("undo didn't put it back in the tile")
	}
	saved, err := loadConfig()
	if err != nil || places(saved.Panels) != places(a.cfg.Panels) || !saved.TilesSeen {
		t.Error("not saved as it is", err)
	}
	call("remove_panel", `{"id":"extra"}`, true)
	call("remove_panel", `{"id":"pc-tile"}`, true)
	if places(a.cfg.Panels) != open {
		t.Errorf("removing a tile didn't bring its panels back\n%s\n%s", open, places(a.cfg.Panels))
	}
	call("set_tile", `{"id":"mine","title":"Mine","panels":["cpu"]}`, true)
	call("remove_panel", `{"id":"cpu"}`, true)
	if indexPanel(a.cfg.Panels, "mine") >= 0 || indexPanel(a.cfg.Panels, "cpu") >= 0 {
		t.Error("an empty tile stayed")
	}
	call("undo", `{}`, true)
	if at("cpu").In != "mine" {
		t.Error("undo after removing the last panel")
	}
	b, _ := os.ReadFile(configPath())
	if strings.Contains(string(b), `"in": "pc-tile"`) {
		t.Error("a panel is in a tile that's gone")
	}
}
