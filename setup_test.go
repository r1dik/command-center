package main

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestRatedSpeed(t *testing.T) {
	for part, want := range map[string]int{
		"F5-6000J3038F16GX2-TZ5NR": 6000, "F4-3600C16-8GVKC": 3600, "CMK32GX5M2B6000C30": 6000, "CMH64GX5M2B5600Z40K": 5600,
		"KF560C30BBEAK2-32 ": 6000, "KF436C16BB/16": 3600, "CP32G60C36U5B.M8B1": 6000, "AX5U6000C3016G-B": 6000, "UD5-6400": 6400, "PVV532G600C30K": 6000,
		"HMCG78AGBUA081N": 0, "CT16G48C40U5.M8A1": 0, "": 0, "F5-0001J": 0, "M323R1GB4BB0-CQK": 0,
	} {
		if got := ratedSpeed(part); got != want {
			t.Errorf("%q: %d, not %d", part, got, want)
		}
	}
}

func TestOlderVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		old  bool
	}{{"7.4.9.545", knownChipset, true}, {"8.11.26.148", knownChipset, false}, {"8.12.01.1", knownChipset, false}, {"10.1", knownChipset, false}, {"8.11.26", knownChipset, true}, {"8.2.26.148", knownChipset, true}, {"what", knownChipset, false}, {"", knownChipset, false}} {
		if olderVersion(c.a, c.b) != c.old {
			t.Error(c)
		}
	}
}

func stick(size, rated, runs uint16, part string) []byte {
	b := make([]byte, 0x5c)
	le := binary.LittleEndian
	b[0], b[1] = 17, byte(len(b))
	le.PutUint16(b[0x0c:], size)
	le.PutUint16(b[0x15:], rated)
	le.PutUint16(b[0x20:], runs)
	b[0x17], b[0x1a] = 1, 2
	if rated == 0xffff {
		le.PutUint32(b[0x54:], 70000)
	}
	return append(b, ("Some maker\x00" + part + "\x00\x00")...)
}

func TestMemoryTable(t *testing.T) {
	b := []byte{0, 4, 0, 0, 0, 0}                       // a part without texts
	b = append(b, 1, 5, 0, 0, 1, 'x', 0, 'y', 0, 0)     // and one with two
	b = append(b, stick(0, 0, 0, "empty slot")...)      // left out
	b = append(b, stick(0x7fff, 4800, 6000, " P1 ")...) // 32 GB and more
	b = append(b, stick(16384, 0xffff, 4800, "P2")...)
	b = append(b, 127, 4, 0, 0, 0, 0)
	b = append(b, stick(16384, 1, 1, "after the end")...)
	got := parseMemory(b)
	if len(got) != 2 || got[0] != (memoryStick{"Some maker", "P1", 4800, 6000}) || got[1].rated != 70000 || got[1].part != "P2" {
		t.Errorf("%+v", got)
	}
	for i := range b { // cut off anywhere, it must not crash
		parseMemory(b[:i])
	}
	short := []byte{17, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if got := parseMemory(short); len(got) != 1 || got[0].runs != 0 { // from an old BIOS
		t.Errorf("%+v", got)
	}
}

func TestCheckSetup(t *testing.T) {
	good := setupFacts{memory: []memoryStick{{part: "F5-6000J3038F16G", rated: 4800, runs: 6000}, {part: "F5-6000J3038F16G", runs: 6000}},
		screens: []screenRate{{"a", "Main", 2560, 1440, 240, 240}}, plan: powerPlan{"balanced", "Balanced"}, halves: true, gameMode: true, gameBar: "yes", cacheDriver: true, chipset: knownChipset}
	state := func(change func(*setupFacts), id string) string {
		f := good
		change(&f)
		for _, x := range checkSetup(f) {
			if x.ID == id {
				return x.State
			}
		}
		return "left out"
	}
	for _, x := range checkSetup(good) {
		if x.State != "ok" || x.CanOpen {
			t.Errorf("a good PC: %+v", x)
		}
	}
	mem := func(s ...memoryStick) func(*setupFacts) { return func(f *setupFacts) { f.memory = s } }
	screen := func(now, best int) func(*setupFacts) {
		return func(f *setupFacts) { f.screens = []screenRate{{"a", "Main", 1, 1, now, best}} }
	}
	for _, c := range []struct {
		what, id, want string
		change         func(*setupFacts)
	}{
		{"EXPO off", "memory", "warn", mem(memoryStick{part: "F5-6000J3038F16G", rated: 4800, runs: 4800})},
		{"the board knows the speed", "memory", "warn", mem(memoryStick{rated: 6000, runs: 4800})},
		{"a little under", "memory", "ok", mem(memoryStick{rated: 6000, runs: 5986})},
		{"faster than rated", "memory", "ok", mem(memoryStick{part: "UD5-6000", runs: 6400})},
		{"the clock instead of the speed", "memory", "ok", mem(memoryStick{part: "UD5-6000", runs: 3000})},
		{"mixed: as fast as the slowest", "memory", "ok", mem(memoryStick{part: "UD5-6400", runs: 6000}, memoryStick{part: "UD5-6000", runs: 6000})},
		{"unknown rating", "memory", "unknown", mem(memoryStick{part: "HMCG78AGBUA081N", runs: 4800})},
		{"nothing known", "memory", "left out", mem(memoryStick{part: "UD5-6000"})},
		{"60 of 240", "screen:a", "warn", screen(60, 240)},
		{"59 of 60", "screen:a", "ok", screen(59, 60)},
		{"239 of 240", "screen:a", "ok", screen(239, 240)},
		{"the driver's default", "screen:a", "left out", screen(1, 240)},
		{"High performance", "power", "warn", func(f *setupFacts) { f.plan = powerPlan{"high", "High performance"} }},
		{"High performance on other processors", "power", "ok", func(f *setupFacts) { f.plan, f.halves = powerPlan{"high", "High performance"}, false }},
		{"power saver", "power", "warn", func(f *setupFacts) { f.plan, f.halves = powerPlan{"saver", ""}, false }},
		{"no plan", "power", "left out", func(f *setupFacts) { f.plan = powerPlan{} }},
		{"Game Mode off", "game-mode", "warn", func(f *setupFacts) { f.gameMode = false }},
		{"Game Mode off elsewhere", "game-mode", "tip", func(f *setupFacts) { f.gameMode, f.halves = false, false }},
		{"no Game Bar", "game-bar", "warn", func(f *setupFacts) { f.gameBar = "no" }},
		{"Game Bar unknown", "game-bar", "left out", func(f *setupFacts) { f.gameBar = "" }},
		{"no Game Bar elsewhere", "game-bar", "left out", func(f *setupFacts) { f.gameBar, f.halves = "no", false }},
		{"no driver", "chipset", "warn", func(f *setupFacts) { f.cacheDriver = false }},
		{"old driver", "chipset", "tip", func(f *setupFacts) { f.chipset = "7.4.9.545" }},
		{"newer driver than known", "chipset", "ok", func(f *setupFacts) { f.chipset = "9.1.1.1" }},
		{"no version", "chipset", "ok", func(f *setupFacts) { f.chipset = "" }},
	} {
		if got := state(c.change, c.id); got != c.want {
			t.Errorf("%s: %s, not %s", c.what, got, c.want)
		}
	}
}

func TestIgnoreCheck(t *testing.T) {
	a, s := testApp(t)
	a.demo = true
	login := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	if code, b := do(t, "GET", s.URL+"/api/setup", "", login); code != 200 || strings.Count(b, `"warn"`) != 2 || strings.Contains(b, "ignored") {
		t.Fatal(code, b)
	}
	if code, b := do(t, "POST", s.URL+"/api/setup/ignore", `{"id":"memory"}`, login); code != 200 || strings.Count(b, `"ignored":true`) != 1 {
		t.Fatal(code, b)
	}
	c, err := loadConfig()
	if err != nil || len(c.IgnoredChecks) != 1 || c.IgnoredChecks[0] != "memory" {
		t.Error(c.IgnoredChecks, err)
	}
	if code, b := do(t, "POST", s.URL+"/api/setup/watch", `{"id":"memory"}`, login); code != 200 || strings.Contains(b, "ignored") {
		t.Error(code, b)
	}
	for path, body := range map[string]string{"open": `{"id":"memory"}`, "ignore": `{"id":""}`, "else": `{"id":"memory"}`} {
		if code, _ := do(t, "POST", s.URL+"/api/setup/"+path, body, login); code != 400 {
			t.Error(path, code)
		}
	}
	if code, _ := do(t, "POST", s.URL+"/api/setup/open", `{"id":"power"}`, login); code != 200 {
		t.Error("open", code)
	}
}
