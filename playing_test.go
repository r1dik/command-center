package main

import (
	"strings"
	"testing"
	"time"
)

// TestScreenGame has a game on one screen and other things on the others.
func TestScreenGame(t *testing.T) {
	const sec = 10_000_000 // Windows' units in a second
	at := time.Now()
	began := uint64(at.UnixNano()/100+unixEpoch) - 1000*sec
	type prog = running
	ps := []prog{{pid: 1, name: "RacingGame.exe", created: began, used: 900 * sec}, {pid: 2, name: "Film.exe", created: began, used: 90 * sec}, {pid: 3, name: "Discord.exe", created: began, used: 5000 * sec},
		{pid: 4, name: "Unknown Chat.exe", created: began, used: 100 * sec}, {pid: 5, name: "SnippingTool.exe", created: began, used: 9000 * sec}, {pid: 6, name: "NVIDIA Overlay.exe", created: began, used: 9000 * sec}}
	var s screenGame
	known := map[string]bool{}
	look := func(what string, want uint32, full ...uint32) {
		t.Helper()
		g, ok := s.look(ps, full, known, at)
		if g.pid != want || ok != (want != 0) || s.has() != ok || ok && g.name == "" {
			t.Errorf("%s: %+v %v, want %d", what, g, ok, want)
		}
	}
	work := func(cores ...uint64) { // five seconds go by
		at = at.Add(5 * time.Second)
		for i, c := range cores {
			ps[i].used += c * 5 * sec / 10
		}
	}
	look("nothing fills a screen", 0)
	look("only things that can't be a game", 0, 3, 5, 6)
	look("the film is on first", 2, 2)
	work(30, 1)
	look("then the game too", 1, 2, 1, 5)
	work(30, 1)
	look("the game is minimized, nothing else is up", 1)
	work(0, 9)
	look("the film works harder for a moment, the game is minimized", 2, 2)
	work(30, 1)
	look("back to the game", 1, 1, 2)
	work(10, 15)
	look("a bit more isn't enough to switch", 1, 1, 2)
	at = at.Add(time.Second)
	look("asked again right away", 1, 2)
	known["film.exe"] = true
	work(30, 1)
	look("a known game wins", 2, 1, 2)
	delete(known, "film.exe")
	known["discord.exe"] = true
	work(30, 1, 1)
	look("even one that sounds like something else", 3, 1, 2, 3)
	delete(known, "discord.exe")
	work(30, 1, 0)
	look("and not once it isn't known", 1, 1, 2, 3)
	ps[0].created++
	work(0, 0)
	look("the game closed and its id was used again", 0)
}

// TestScreenIsGame is about slower updates: a film or the dashboard itself shouldn't cause them.
func TestScreenIsGame(t *testing.T) {
	known := map[string]bool{"vlc.exe": true}
	for _, c := range []struct {
		names string
		want  bool
	}{
		{"Stream Player.exe", false}, {"msedge.exe", false}, {"msedge.exe,Stream Player.exe", false}, {"explorer.exe,stremio.exe", false},
		{"RacingGame.exe", true}, {"Stream Player.exe,RacingGame.exe", true}, {"vlc.exe", true}, {"", true}, {"explorer.exe", true},
	} {
		if got := screenIsGame(strings.Split(c.names, ","), known); got != c.want {
			t.Errorf("%q: %v", c.names, got)
		}
	}
	var s screenGame
	if g, ok := s.look([]running{{pid: 9, name: "Stream Player.exe", used: 1e9}}, []uint32{9}, nil, time.Now()); ok {
		t.Error("the media app counts as a game", g)
	}
	if l := mergeGames(nil, []string{`C:\Apps\Stream Player\Stream Player.exe`}, time.Time{}); len(l) != 0 {
		t.Error("Windows remembers it as a game, and so does the list", l)
	}
}
