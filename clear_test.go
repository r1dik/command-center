package main

import (
	"slices"
	"testing"
)

func TestMayMove(t *testing.T) {
	c := Config{Games: []Game{{Name: "A", Exes: []string{"Discord.exe"}}}, MoveApps: map[string]bool{"notes.exe": true, "firefox.exe": false, "vgc.exe": true, "steam.exe": true}}
	games := gameExes(c, []FoundGame{{"B", []string{"Steam.exe"}}})
	for exe, want := range map[string]bool{
		"chrome.exe": true, "Spotify.exe": true, "steamwebhelper.exe": true, "Notes.exe": true,
		"discord.exe": false, "Steam.exe": false, // games, whatever else says so
		"Firefox.exe": false, "obs64.exe": false, "unknown.exe": false, "": false,
		"vgc.exe": false, "BEService.exe": false, "BEService_x64.exe": false, "EasyAntiCheat_EOS.exe": false, "EACefSubProcess.exe": false, "faceitclient.exe": false, "explorer.exe": false, "dwm.exe": false,
	} {
		if mayMove(exe, c, games) != want {
			t.Error(exe, "should be", want)
		}
	}
}

func TestClearing(t *testing.T) {
	awake, resting, wrong := asleep{}, asleep{fast: 1}, asleep{cache: 1}
	type step struct {
		front bool
		s     asleep
		on    bool
	}
	run := func(what, note string, steps ...step) {
		t.Helper()
		var c clearing
		for i, x := range steps {
			if got := c.next("game", x.front, x.s); got != x.on {
				t.Errorf("%s: step %d is %v", what, i, got)
			}
		}
		if c.note != note {
			t.Errorf("%s: %q", what, c.note)
		}
	}
	w, on, r := step{true, awake, false}, step{true, awake, true}, step{true, resting, false}
	away := step{false, awake, false}
	run("the driver leaves them awake", "", w, w, w, on, on)
	run("behind another window it doesn't count", noteWait, w, w, w, away, away, away)
	run("and goes on after that", "", w, w, w, away, on, step{false, awake, true})
	run("the driver rests them", noteAsleep, w, r, r, w, w, w, w, w, w)
	run("a short nap", "", w, w, r, w, w, w, on, step{true, resting, true}, on)
	run("the driver rests them later", noteAsleep, w, w, w, on, step{true, resting, true}, r, w, w, w, w)
	run("the wrong half sleeps", noteWrong, w, w, w, on, step{true, wrong, false}, w, w, w, w)
	run("the wrong half sleeps by itself", noteWait, w, w, w, step{true, wrong, false}, w, w, w)
	var c clearing
	for range 5 {
		c.next("one", true, awake)
	}
	if c.next("two", true, awake) || c.note != noteWait {
		t.Error("another game starts from the beginning")
	}
}

func TestFamily(t *testing.T) {
	ps := []running{{pid: 4, name: "System", created: 1}, {pid: 10, parent: 4, session: 1, name: "chrome.exe", created: 5}, {pid: 11, parent: 10, session: 1, name: "chrome.exe", created: 6},
		{pid: 20, parent: 10, session: 1, name: "game.exe", created: 7}, {pid: 21, parent: 20, session: 1, name: "chrome.exe", created: 8},
		{pid: 30, parent: 20, session: 1, name: "chrome.exe", created: 3}, // its parent's id was used again
		{pid: 40, session: 1, name: "me.exe", created: 2}, {pid: 41, parent: 40, session: 1, name: "chrome.exe", created: 9}, {pid: 50, session: 0, name: "chrome.exe", created: 9}}
	if f := family(ps, 20); len(f) != 2 || !f[21] {
		t.Error(f)
	}
	got := []uint32{}
	for _, p := range toMove(ps, Config{}, nil, family(ps, 20), family(ps, 40), 1) {
		got = append(got, p.pid)
	}
	if !slices.Equal(got, []uint32{10, 11, 30}) {
		t.Error(got)
	}
}

func TestClearSettings(t *testing.T) {
	a, _ := testApp(t)
	a.demo = false
	if !a.cfg.ClearWay {
		t.Error("it's on unless turned off")
	}
	err := a.changeConfig(func(c *Config) error {
		return setClear(c, &clearSettings{On: true, Apps: []clearApp{{"Discord.exe", "", true}, {"spotify.exe", "", false}, {"Notes.exe", "", true}, {"obs64.exe", "", false}}})
	})
	c, err2 := loadConfig()
	if err != nil || err2 != nil || len(c.MoveApps) != 2 || !c.MoveApps["notes.exe"] || c.MoveApps["spotify.exe"] || !c.ClearWay {
		t.Error(c.MoveApps, err, err2)
	}
	s := a.clearSettings()
	has := func(x clearApp) bool { return slices.Contains(s.Apps, x) } // whatever else runs here is listed too
	if !has(clearApp{"notes.exe", "Notes", true}) || !has(clearApp{"spotify.exe", "Spotify", false}) {
		t.Errorf("%+v", s)
	}
	if setClear(c, &clearSettings{Apps: []clearApp{{`..\x.exe`, "", true}}}) == nil {
		t.Error("took a path")
	}
	a.setCleared(&Cleared{Game: "G", Now: true, Programs: []string{"Discord", "Edge"}})
	a.setCleared(nil)
	if s := a.clearSettings(); s.Note != "Latest game, G: moved Discord, Edge." || a.state.Cleared.Now {
		t.Error(s.Note)
	}
}
