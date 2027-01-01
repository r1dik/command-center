package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// standInPlayer answers on the home network the way the media app does.
func standInPlayer(t *testing.T, reply string) int {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 100)
		for {
			n, from, err := c.ReadFromUDP(b)
			if err != nil {
				return
			}
			if string(b[:n]) == playerAsk {
				c.WriteToUDP([]byte(reply), from)
			}
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func TestPlayNext(t *testing.T) {
	a, _ := testApp(t)
	a.demo = false
	var got map[string]string
	where, tries, status := "", 0, 404
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || r.Method != "POST" {
			w.WriteHeader(401)
			return
		}
		if tries++; tries > 2 { // the app checks in a moment after it opens
			status = max(200, status%404)
		}
		where, got = r.URL.Path, map[string]string{}
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	a.cfg.TrackerURL = srv.URL
	a.cfg.TrackerKey, _ = protect([]byte("secret"))
	a.state.UpNext = upNext([]trackerVideo{{MetaID: "tt5", VideoID: "tt5:1:3", Type: "series", Name: "Made up", Released: "2026-01-02T00:00:00Z"}, {MetaID: "tt5", VideoID: "tt5:1:2", Type: "series", Name: "Made up"}},
		[]trackerVideo{{MetaID: "kitsu:7", VideoID: "kitsu:7", Type: "movie", Title: "A film", Position: 60, Duration: 600}, {MetaID: "x", Title: "From an older tracker"}}, nil, time.Now())
	if u := a.state.UpNext; len(u) != 3 || u[0].Video != "kitsu:7" || u[1].Video != "" || u[2].Video != "tt5:1:2" {
		t.Fatalf("%+v", u)
	}
	a.playerPort = standInPlayer(t, playerReply+"abcd1234")
	if err := a.playNext("tt5:1:2"); err != nil {
		t.Fatal(err)
	}
	if where != "/remote/devices/abcd1234/command" || got["action"] != "play" || got["meta_id"] != "tt5" || got["video_id"] != "tt5:1:2" || got["type"] != "series" || tries != 3 {
		t.Error(where, got, tries)
	}
	for _, v := range []string{"tt5:1:3", "", "nope"} {
		if a.playNext(v) == nil {
			t.Error("played something that isn't on the panel", v)
		}
	}
	a.cfg.TrackerKey, _ = protect([]byte("wrong"))
	if err := a.playNext("kitsu:7"); err == nil || !strings.Contains(err.Error(), "rejected the key") {
		t.Error(err)
	}
	// Closed, and never seen open.
	a.playerPort = standInPlayer(t, "something else")
	a.cfg.Player = filepath.Join(t.TempDir(), "gone", "Stream Player.exe")
	if err := a.playNext("kitsu:7"); err == nil || !strings.Contains(err.Error(), "yourself this once") {
		t.Error(err)
	}
	if b, _ := json.Marshal(a.state.UpNext); strings.Contains(string(b), "secret") {
		t.Error("the key is on the page")
	}
}

func TestAskPlayer(t *testing.T) {
	for reply, want := range map[string]string{playerReply + "0f0f0f0f": "0f0f0f0f", playerReply: "", playerReply + "../../x": "", "": "", "hello": ""} {
		if got := askPlayer(standInPlayer(t, reply), 200*time.Millisecond); got != want {
			t.Errorf("%q: %q", reply, got)
		}
	}
	c, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	began := time.Now()
	if askPlayer(port, time.Second) != "" || time.Since(began) > 1500*time.Millisecond {
		t.Error("nobody there")
	}
}
