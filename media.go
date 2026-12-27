package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"reflect"
	"strings"
	"time"
)

type NowPlaying struct {
	App     string `json:"app"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Playing bool   `json:"playing"`
	Next    bool   `json:"next"`
	Prev    bool   `json:"prev"`
	Art     string `json:"art,omitempty"` // changes when the cover does

	Album      string  `json:"album,omitempty"`
	Length     float64 `json:"length"`     // seconds, 0 when the player doesn't say
	Position   float64 `json:"position"`   // seconds, as of PositionAt
	PositionAt int64   `json:"positionAt"` // Unix milliseconds
	CanSeek    bool    `json:"canSeek"`
	CanShuffle bool    `json:"canShuffle"`
	Shuffle    bool    `json:"shuffle"`
	CanRepeat  bool    `json:"canRepeat"`
	Repeat     int32   `json:"repeat"` // 0 off, 1 this track, 2 the whole list

	Players []Player `json:"players"`
}

// Player is one app that has something loaded.
type Player struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Playing bool   `json:"playing"`
	Shown   bool   `json:"shown"`
}

// mediaOrder is one button press. Seconds is for seek, Player for use.
type mediaOrder struct {
	Do      string  `json:"-"`
	Seconds float64 `json:"seconds"`
	Player  string  `json:"player"`
}

type artwork struct {
	typ  string
	data []byte
}

type mediaSeen struct {
	App                         string
	Playing, Paused, Next, Prev bool
}

// mediaPick follows whichever player started most recently, and stays on it while it's paused
// unless something else starts. A player picked by hand stays until something starts.
type mediaPick struct {
	last    string
	pinned  string
	playing map[string]bool
}

func (p *mediaPick) choose(found []mediaSeen) int {
	now, started, current, pinned, anyPlaying, anyPaused := map[string]bool{}, -1, -1, -1, -1, -1
	for i, f := range found {
		if f.Playing {
			now[f.App] = true
			anyPlaying = i
			if !p.playing[f.App] {
				started = i
			}
		} else if f.Paused {
			anyPaused = i
		} else {
			continue
		}
		if f.App == p.pinned {
			pinned = i
		}
		if f.App == p.last && (current < 0 || f.Playing) {
			current = i
		}
	}
	p.playing = now
	pick := -1
	switch {
	case started >= 0:
		pick, p.pinned = started, ""
	case pinned >= 0:
		pick = pinned
	case current >= 0 && (found[current].Playing || anyPlaying < 0):
		pick = current
	case anyPlaying >= 0:
		pick = anyPlaying
	default:
		pick = anyPaused
	}
	if pick >= 0 {
		p.last = found[pick].App
	}
	return pick
}

func appName(id string) string {
	low := strings.ToLower(id)
	for _, k := range [][2]string{{"spotify", "Spotify"}, {"youtube-music", "YouTube Music"}, {"youtubemusic", "YouTube Music"}, {"youtube music", "YouTube Music"}, {"ytmdesktop", "YouTube Music"},
		{"youtube", "YouTube"}, {"msedge", "Edge"}, {"chrome", "Chrome"}, {"firefox", "Firefox"}, {"308046b0af4a39cb", "Firefox"}, {"brave", "Brave"}, {"opera", "Opera"}, {"vivaldi", "Vivaldi"}} {
		if strings.Contains(low, k[0]) {
			return k[1]
		}
	}
	return ""
}

func imageType(b []byte) string {
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp":
		return t
	}
	return ""
}

// setMedia publishes what's playing. art is nil when the cover hasn't changed.
func (a *App) setMedia(n *NowPlaying, key string, art *artwork) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n == nil {
		a.art = artwork{}
		a.artID = ""
	} else if art != nil {
		if art.typ == "" {
			a.art, a.artID = artwork{}, ""
		} else if !bytes.Equal(art.data, a.art.data) {
			sum := sha256.Sum256(append([]byte(key), art.data...))
			a.art, a.artID = *art, hex.EncodeToString(sum[:6])
		}
	}
	if n != nil {
		n.Art = a.artID
	}
	if (n == nil) == (a.state.Media == nil) && (n == nil || reflect.DeepEqual(n, a.state.Media)) {
		return
	}
	a.state.Media = n
	a.send(event("media", n))
}

func (a *App) mediaPause() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Gaming {
		return 3 * time.Second
	}
	return time.Second
}

func (a *App) mediaDo(o mediaOrder) error {
	switch o.Do {
	case "toggle", "next", "prev", "shuffle", "repeat", "use":
	case "seek":
		if math.IsNaN(o.Seconds) || o.Seconds < 0 || o.Seconds > 7*24*3600 {
			return errors.New("that isn't a position in the track")
		}
	default:
		return errors.New("unknown control")
	}
	select {
	case a.mediaCmd <- o:
		return nil
	case <-time.After(4 * time.Second):
		return errors.New("the player isn't answering")
	}
}

// positionTime turns the time a player last reported its position into Unix milliseconds.
// Some players leave it empty; then the position counts from when it was first seen.
func positionTime(ticks int64, pos float64, prev *NowPlaying, now int64) int64 {
	at := (ticks - 116444736000000000) / 10000
	if at > now-24*3600*1000 && at < now+5000 {
		return at
	}
	if prev != nil && prev.Position == pos {
		return prev.PositionAt
	}
	return now
}

func (a *App) serveArt(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	art := a.art
	a.mu.Unlock()
	if art.typ == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", art.typ)
	w.Write(art.data)
}
