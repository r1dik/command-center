package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
)

// UpNext is one cover: a show with new episodes, or something partway through.
type UpNext struct {
	Title   string  `json:"title"`
	Line    string  `json:"line"` // such as "S2 E5"; empty for a movie
	Detail  string  `json:"detail"`
	Poster  string  `json:"poster,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	New     bool    `json:"new,omitempty"`

	// What the media app needs to play it, see play.go.
	Video string `json:"video,omitempty"`
	Meta  string `json:"meta,omitempty"`
	Kind  string `json:"kind,omitempty"` // movie, series or what an addon calls it
}

type trackerVideo struct {
	MetaID   string  `json:"meta_id"`
	VideoID  string  `json:"video_id"`
	Type     string  `json:"type"`
	Name     string  `json:"name"`  // new episodes: the show
	Title    string  `json:"title"` // partway through: the show or movie
	Poster   string  `json:"poster"`
	Season   *int    `json:"season"`
	Episode  *int    `json:"episode"`
	Position float64 `json:"position"`
	Duration float64 `json:"duration"`
	Percent  float64 `json:"percent"`
	Released string  `json:"released"`
}

func episodeLine(v trackerVideo) string {
	switch {
	case v.Episode == nil:
		return ""
	case v.Season != nil && *v.Season == 0:
		return fmt.Sprintf("Special %d", *v.Episode)
	case v.Season == nil:
		return fmt.Sprintf("E%d", *v.Episode)
	}
	return fmt.Sprintf("S%d E%d", *v.Season, *v.Episode)
}

func safePoster(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return s
}

func since(released string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, released)
	if err != nil {
		return "New"
	}
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.In(now.Location()).Date()
	switch days := int(math.Round(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC).Sub(time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)).Hours() / 24)); {
	case days <= 0:
		return "New today"
	case days == 1:
		return "New yesterday"
	default:
		return fmt.Sprintf("New %d days ago", days)
	}
}

func left(v trackerVideo) string {
	m := int(math.Ceil((v.Duration - v.Position) / 60))
	switch {
	case v.Duration <= 0 || m <= 0:
		return ""
	case m >= 60:
		return fmt.Sprintf("%d h %d min left", m/60, m%60)
	}
	return fmt.Sprintf("%d min left", m)
}

const (
	upNextMax     = 20
	upNextWatched = 8 // spots kept for new episodes of shows being watched
	upNextPartway = 8 // and for things partway through
)

// upNext orders covers by how likely they are to be next: new episodes of shows being
// watched, then things partway through, then new episodes of everything else followed.
func upNext(fresh, partway, watching []trackerVideo, now time.Time) []UpNext {
	started, resume := map[string]bool{}, map[string]bool{}
	for _, v := range watching {
		started[v.MetaID] = true
	}
	for _, v := range partway {
		resume[v.MetaID] = true
	}
	var watched, others, middle []UpNext
	hasNew := map[string]bool{}
	for _, v := range fresh { // newest first
		if hasNew[v.MetaID] {
			continue
		}
		hasNew[v.MetaID] = true
		if resume[v.MetaID] {
			continue // the half-watched episode comes first
		}
		first, n := v, 0 // the earliest unwatched episode, dated by the newest
		for _, w := range fresh {
			if w.MetaID == v.MetaID {
				first = w
				n++
			}
		}
		line := episodeLine(first)
		if n > 1 {
			line = fmt.Sprintf("%s and %d more", line, n-1)
		}
		u := UpNext{Title: v.Name, Line: line, Detail: since(v.Released, now), Poster: safePoster(v.Poster), New: true, Video: first.VideoID, Meta: first.MetaID, Kind: first.Type}
		if started[v.MetaID] && len(watched) < upNextWatched {
			watched = append(watched, u)
		} else {
			others = append(others, u)
		}
	}
	seen := map[string]bool{}
	for _, v := range partway {
		if seen[v.MetaID] || len(middle) == upNextPartway {
			continue
		}
		seen[v.MetaID] = true
		u := UpNext{Title: v.Title, Line: episodeLine(v), Detail: left(v), Poster: safePoster(v.Poster), Percent: v.Percent, Video: v.VideoID, Meta: v.MetaID, Kind: v.Type}
		if hasNew[v.MetaID] {
			u.Line += ", new episode out"
		}
		middle = append(middle, u)
	}
	out := append(append(append([]UpNext{}, watched...), middle...), others...)
	return out[:min(len(out), upNextMax)]
}

func trackerGet(client *http.Client, base, key, path string, out any) error {
	req, err := http.NewRequest("GET", strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return errors.New("the media tracker address isn't valid")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	r, err := client.Do(req)
	if err != nil {
		return errors.New("The media tracker isn't answering")
	}
	defer r.Body.Close()
	switch {
	case r.StatusCode == 401 || r.StatusCode == 403:
		return errors.New("The media tracker rejected the key. Check it in Settings")
	case r.StatusCode != 200:
		return fmt.Errorf("The media tracker answered with error %d", r.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(out) != nil {
		return errors.New("The media tracker sent something unreadable")
	}
	return nil
}

func (a *App) refreshUpNext(client *http.Client) {
	cfg := a.config()
	note, list := "", []UpNext{}
	if cfg.TrackerURL == "" || len(cfg.TrackerKey) == 0 {
		note = "Add your media tracker's address and key in Settings"
	} else if key, err := unprotect(cfg.TrackerKey); err != nil {
		note = "Enter your media tracker's key again in Settings"
	} else {
		var fresh, partway, watching []trackerVideo
		err := trackerGet(client, cfg.TrackerURL, string(key), "/continue-watching?limit=20", &partway)
		if err == nil {
			trackerGet(client, cfg.TrackerURL, string(key), "/next-up?limit=40", &watching) // only changes the order
			// This one looks up every followed show, so it may be slow or fail on its own.
			trackerGet(client, cfg.TrackerURL, string(key), "/alerts/new-episodes?days=7", &fresh)
		}
		if err != nil {
			note = err.Error()
		} else if list = upNext(fresh, partway, watching, time.Now()); len(list) == 0 {
			note = "Nothing new, and nothing partway through"
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if note == a.state.UpNextNote && reflect.DeepEqual(list, a.state.UpNext) {
		return
	}
	a.state.UpNext, a.state.UpNextNote = list, note
	a.send(event("state", a.state))
}

func (a *App) upNextLoop() {
	// Redirects aren't followed, so the key only ever goes to the address in Settings.
	client := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		if a.hasPanel("upnext") {
			a.refreshUpNext(client)
		}
		select {
		case <-a.quit:
			return
		case <-a.upNextWake:
		case <-time.After(5 * time.Minute):
		}
	}
}

func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
