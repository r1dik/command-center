package main

import (
	"strings"
	"testing"
	"time"
)

func TestSlowList(t *testing.T) {
	const gb = 1 << 30
	ps := []running{
		{0, 0, 0, "", 0, 9e12, 0}, {4, 0, 0, "System", 1, 100, 0},
		{10, 1, 1, "Game.exe", 5, 80e7, 9 * gb}, {11, 10, 1, "CrashHelper.exe", 6, 0, gb}, {12, 10, 1, "chrome.exe", 6, 0, 0},
		{20, 1, 1, "Chrome.exe", 5, 30e7, 2 * gb}, {21, 20, 1, "chrome.exe", 5, 2e7, gb},
		{30, 1, 0, "BEService.exe", 5, 5e7, 0}, {33, 1, 0, "driverhost.exe", 5, 8e7, 0}, {31, 1, 0, "svchost.exe", 5, 6e7, 0}, {32, 1, 0, "svchost.exe", 5, 6e7, 0},
		{40, 1, 1, "me.exe", 5, 1e7, gb / 2}, {41, 40, 1, "msedge.exe", 6, 1e7, gb / 2}, {50, 1, 1, "msedge.exe", 6, 1e7, gb},
		{60, 1, 1, "steam.exe", 5, 0, 0}, {61, 60, 1, "steamwebhelper.exe", 5, 0, gb}, {70, 1, 1, "Other Game.exe", 5, 4e7, 0}, {80, 1, 1, "tiny.exe", 5, 0, gb / 100}, {90, 1, 1, "new.exe", 77, 90e7, 0},
	}
	was := map[uint32]usage{}
	for _, p := range ps {
		was[p.pid] = usage{p.created, 0}
	}
	was[90] = usage{76, 0} // its id belonged to another program
	was[21] = usage{5, 3e7}
	s := slowScene{game: family(ps, 10), own: family(ps, 40), gameName: "The Game", games: map[string]bool{"other game.exe": true}, session: 1}
	got := map[string]SlowProgram{}
	list := slowList(ps, was, 10*time.Second, 16, s)
	for _, x := range list {
		got[x.ID] = x
	}
	if list[0].ID != gameID || list[1].ID != "chrome.exe" {
		t.Errorf("order: %+v", list)
	}
	for id, want := range map[string]SlowProgram{
		gameID:        {Name: "The Game", CPU: 50, Memory: 10, Kind: "game"},
		"chrome.exe":  {Name: "Chrome", CPU: 18.8, Memory: 3, Lose: whatYouLose("chrome.exe")},
		"steam.exe":   {Name: "Steam", Memory: 1, Lose: whatYouLose("steam.exe")},
		"msedge.exe":  {Name: "Edge", CPU: .6, Memory: 1, Lose: whatYouLose("msedge.exe")}, // his own, not the dashboard's
		selfID:        {Name: windowTitle, CPU: 1.3, Memory: 1, Kind: "self"},
		"svchost.exe": {Name: "Windows services", CPU: 7.5, Kind: "windows"}, "beservice.exe": {Name: "BEService", CPU: 3.1, Kind: "guard"},
		"driverhost.exe": {Name: "Driverhost", CPU: 5, Kind: "service"}, "other game.exe": {Name: "Other Game", CPU: 2.5, Kind: "game"},
	} {
		want.ID = id
		if x, ok := got[id]; x != want && (ok || id != selfID && id != "msedge.exe" && id != "other game.exe") {
			t.Errorf("%+v, not %+v", x, want)
		}
	}
	for _, id := range []string{"tiny.exe", "new.exe", "", "system"} {
		if _, ok := got[id]; ok {
			t.Error(id, "is listed")
		}
	}
	if l := slowList(ps, nil, 0, 16, s); l[0].CPU != 0 {
		t.Error("nothing to compare with", l)
	}
}

func TestSlowSays(t *testing.T) {
	l := []SlowProgram{{gameID, "G", 60, 12, "game", ""}, {"a.exe", "A", 7.4, 1, "", ""}, {"b.exe", "B", 1, 6, "", ""}, {"w.exe", "W", 2, 9, "windows", ""}}
	calm := []SlowProgram{l[0], l[2]}
	for want, got := range map[string]string{
		"A is using 7% of the processor.":                                        slowSays(l, 50, "G", nil),
		"Nothing besides your game is using much.":                               slowSays(calm, 50, "G", nil),
		"Nothing is using much right now.":                                       slowSays(nil, 50, "", nil),
		"Memory is nearly full, at 93%. B holds the most you can close, 6.0 GB.": slowSays(calm, 93, "G", nil),
		"Nothing besides your game is using much. The graphics card is what holds your game back, so closing programs won't help much.": slowSays(calm, 50, "G", &Bound{By: "gpu"}),
	} {
		if got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
	if !strings.Contains(whatYouLose("steamwebhelper.exe"), "game") || !strings.Contains(whatYouLose("Discord.exe"), "call") || !strings.Contains(whatYouLose("obs64.exe"), "recording") || !strings.Contains(whatYouLose("x.exe"), "unsaved") {
		t.Error("the wrong warning")
	}
}

func TestSlowPage(t *testing.T) {
	a, s := testApp(t)
	a.demo = true
	login := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	if code, b := do(t, "GET", s.URL+"/api/programs", "", login); code != 200 || !strings.Contains(b, `"says"`) {
		t.Error(code, b)
	}
	if code, _ := do(t, "GET", s.URL+"/api/programs", "", nil); code != 401 {
		t.Error("open to anyone", code)
	}
	if code, b := do(t, "POST", s.URL+"/api/close-program", `{"id":"firefox.exe"}`, login); code != 200 || !strings.Contains(b, `"left":1`) {
		t.Error(code, b)
	}
	if code, _ := do(t, "POST", s.URL+"/api/close-program", `{}`, login); code != 400 {
		t.Error("no id", code)
	}
	if code, _ := do(t, "POST", s.URL+"/api/close-program", `{"id":"firefox.exe"}`, map[string]string{"Cookie": login["Cookie"], "Origin": "http://evil.example"}); code != 403 {
		t.Error("from another site", code)
	}
}
