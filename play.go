package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Pressing a cover in Up next plays it in the media app on this PC. The app checks in with the
// media tracker every few seconds and picks up what other devices send it, such as "play this" from
// a phone. This sends the same thing, so the app needs no change. If the app is closed, it's started
// first. Only titles that are on the panel can be played, and only by a press in the window.

const (
	playerPort  = 41234 // where the app answers "who's there?" on the home network
	playerAsk   = "STREAMPLAYER?"
	playerReply = "STREAMPLAYER:"
)

var (
	playerName = regexp.MustCompile(`(?i)^(stream player|stremlike)\.exe$`)
	playerID   = regexp.MustCompile(`^[0-9A-Za-z_-]{4,64}$`)
	errOffline = errors.New("not there yet")
)

// askPlayer asks the media app on this PC for the id it uses at the tracker. Empty means it's closed.
func askPlayer(port int, wait time.Duration) string {
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return ""
	}
	defer c.Close()
	c.Write([]byte(playerAsk))
	c.SetReadDeadline(time.Now().Add(wait))
	b := make([]byte, 200)
	n, err := c.Read(b)
	id, ok := strings.CutPrefix(string(b[:n]), playerReply)
	if err != nil || !ok || !playerID.MatchString(id) {
		return ""
	}
	return id
}

// rememberPlayer notes where the media app is while it's open, so it can be started later.
func (a *App) rememberPlayer(names []string) {
	on := false
	for _, n := range names {
		on = on || playerName.MatchString(n)
	}
	if !on || a.playerSeen {
		a.playerSeen = on
		return
	}
	a.playerSeen = true
	if p := runningPlayer(); p != "" && p != a.config().Player {
		a.changeConfig(func(c *Config) error { c.Player = p; return nil })
	}
}

func runningPlayer() string {
	for pid, name := range processMap() {
		if playerName.MatchString(name) {
			if p := programPath(pid); p != "" && playerName.MatchString(baseName(p)) {
				return p
			}
		}
	}
	return ""
}

func (a *App) playNext(video string) error {
	a.mu.Lock()
	var pick *UpNext
	for i := range a.state.UpNext {
		if u := a.state.UpNext[i]; u.Video != "" && u.Video == video {
			pick = &u
		}
	}
	a.mu.Unlock()
	if pick == nil {
		return errors.New("that isn't in Up next any more")
	}
	if a.demo {
		return nil
	}
	if !a.playing.TryLock() {
		return errors.New("still opening the last one")
	}
	defer a.playing.Unlock()
	cfg := a.config()
	key, err := unprotect(cfg.TrackerKey)
	if err != nil || cfg.TrackerURL == "" || len(key) == 0 {
		return errors.New("enter your media tracker's key again in Settings")
	}
	path := runningPlayer()
	if path == "" {
		path = cfg.Player
	}
	if path == "" {
		path = playerAtSignIn()
	}
	id := askPlayer(a.playerPort, time.Second)
	patience := 12 * time.Second
	switch {
	case path != "" && isFile(path):
		// Started while it's open, the app shows its window instead of opening twice, also from the tray.
		if err := launch(path, nil); err != nil {
			return fmt.Errorf("Windows couldn't open your media app: %w", err)
		}
		if id == "" {
			patience = 50 * time.Second
		}
		go bringForward(playerName, patience)
	case id == "":
		return errors.New("open your media app yourself this once, so it can be remembered")
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for end := time.Now().Add(patience); ; time.Sleep(700 * time.Millisecond) {
		if id == "" {
			id = askPlayer(a.playerPort, time.Second)
		}
		if id != "" {
			if err = sendPlay(client, cfg.TrackerURL, string(key), id, *pick); err == nil {
				return nil
			} else if !errors.Is(err, errOffline) {
				return err
			}
		}
		if time.Now().After(end) {
			break
		}
	}
	if id == "" {
		return errors.New("your media app opened, but it isn't answering. Try again in a moment")
	}
	return errors.New("your media app is open, but it isn't connected to the media tracker")
}

func sendPlay(client *http.Client, base, key, id string, u UpNext) error {
	if t := []rune(u.Title); len(t) > 200 {
		u.Title = string(t[:200])
	}
	b, _ := json.Marshal(obj{"action": "play", "type": u.Kind, "meta_id": u.Meta, "video_id": u.Video, "title": u.Title})
	req, err := http.NewRequest("POST", strings.TrimRight(base, "/")+"/remote/devices/"+url.PathEscape(id)+"/command", bytes.NewReader(b))
	if err != nil {
		return errors.New("the media tracker address isn't valid")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	r, err := client.Do(req)
	if err != nil {
		return errors.New("the media tracker isn't answering")
	}
	r.Body.Close()
	switch {
	case r.StatusCode == 404:
		return errOffline
	case r.StatusCode == 401 || r.StatusCode == 403:
		return errors.New("the media tracker rejected the key. Check it in Settings")
	case r.StatusCode >= 300:
		return fmt.Errorf("the media tracker answered with error %d", r.StatusCode)
	}
	return nil
}
