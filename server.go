package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

const cookieName = "cc_session"

const panelBase = `<!doctype html><meta charset="utf-8"><style>
:root{color-scheme:dark;--bg:#15181b;--ink:#efefef;--dim:#9ca3a8;--line:#2a2f33;--accent:%s;--good:#0aac23;--bad:#eb6263}
*{box-sizing:border-box}html,body{height:100%%;margin:0}body{background:var(--bg);color:var(--ink);font:15px/1.4 Bahnschrift,"DIN Alternate","Segoe UI",sans-serif}
</style><script>addEventListener("message",e=>{if(e.source===parent&&window.onStats)window.onStats(e.data)})</script>
`

func (a *App) uiOK(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	a.mu.Lock()
	defer a.mu.Unlock()
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.cfg.UIToken)) == 1
}

func (a *App) handler(port int) http.Handler {
	hosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true, fmt.Sprintf("localhost:%d", port): true}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("command-center")) })
	mux.HandleFunc("/mcp", a.handleMCP)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		c := a.config()
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("k")), []byte(c.UIToken)) != 1 {
			http.Error(w, "Open Command Center from its app icon.", 401)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: c.UIToken, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 365})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})

	ui := http.NewServeMux()
	file := func(path, name, typ string) {
		ui.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			b, _ := webFS.ReadFile("web/" + name)
			w.Header().Set("Content-Type", typ)
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data: https: http:; media-src 'self'; frame-src http: https:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			w.Write(b)
		})
	}
	file("/{$}", "index.html", "text/html; charset=utf-8")
	file("/app.js", "app.js", "text/javascript; charset=utf-8")
	file("/tiles.js", "tiles.js", "text/javascript; charset=utf-8")
	file("/wheel.js", "wheel.js", "text/javascript; charset=utf-8")
	file("/icon.png", "icon.png", "image/png")
	file("/style.css", "style.css", "text/css; charset=utf-8")
	ui.HandleFunc("GET /panel/{id}", a.servePanel)
	ui.HandleFunc("GET /api/events", a.serveEvents)
	ui.HandleFunc("GET /api/settings", a.getSettings)
	ui.HandleFunc("GET /api/found-games", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a.findGames())
	})

	post := func(path string, fn func(*http.Request) (any, error)) {
		ui.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			// Browsers always send Origin on POST, and other sites can't fake it.
			if o, err := url.Parse(r.Header.Get("Origin")); err != nil || o.Scheme != "http" || !hosts[o.Host] {
				http.Error(w, "wrong origin", 403)
				return
			}
			limit := int64(1 << 20)
			if path == "/api/background-picture" {
				limit = 16 << 20
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			res, err := fn(r)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if res == nil {
				res = obj{}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(res)
		})
	}
	post("/api/settings", a.postSettings)
	ui.HandleFunc("GET /api/setup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a.refreshSetup())
	})
	ui.HandleFunc("GET /api/programs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a.slowPrograms())
	})
	post("/api/close-program", func(r *http.Request) (any, error) {
		var in struct {
			ID    string
			Force bool
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.ID == "" {
			return nil, errors.New("couldn't read that")
		}
		return a.closeProgram(in.ID, in.Force)
	})
	post("/api/setup/{do}", func(r *http.Request) (any, error) {
		var in struct{ ID string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			return nil, errors.New("couldn't read that")
		}
		switch r.PathValue("do") {
		case "open":
			return nil, a.openSetup(in.ID)
		case "ignore", "watch":
			return a.ignoreCheck(in.ID, r.PathValue("do") == "ignore")
		}
		return nil, errors.New("unknown request")
	})
	a.remoteRoutes(ui, post)
	post("/api/layout", a.postLayout)
	post("/api/tiles", a.postTiles)
	post("/api/tiles-seen", func(*http.Request) (any, error) { return nil, a.tilesSeen() })
	post("/api/meals/look", func(*http.Request) (any, error) {
		u, err := a.lookMeals(port)
		return obj{"url": u}, err
	})
	post("/api/osrs/on-button", func(r *http.Request) (any, error) {
		var in struct{ On bool }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			return nil, errors.New("couldn't read that")
		}
		return nil, a.changePanels(func(ps []Panel) ([]Panel, error) { return setOnButton(ps, in.On), nil })
	})
	post("/api/osrs/tick", func(r *http.Request) (any, error) {
		var o osrsOrder
		if json.NewDecoder(r.Body).Decode(&o) != nil {
			return nil, errors.New("couldn't read that")
		}
		return nil, a.osrsTick(o)
	})
	post("/api/osrs/wheel/{do}", func(r *http.Request) (any, error) {
		var in struct{ Account string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			return nil, errors.New("couldn't read that")
		}
		drew, err := a.osrsWheelDo(in.Account, r.PathValue("do"), nil)
		return map[string]string{"category": drew}, err
	})
	post("/api/osrs/import", func(r *http.Request) (any, error) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, errors.New("that file is too large")
		}
		names, err := a.osrsImport(b)
		return obj{"names": names}, err
	})
	post("/api/undo", func(*http.Request) (any, error) { return nil, a.undoPanels() })
	post("/api/remove/{id}", func(r *http.Request) (any, error) { return nil, a.removePanel(r.PathValue("id")) })
	post("/api/sniff/{drive}", func(r *http.Request) (any, error) { return nil, a.sniff(r.PathValue("drive")) })
	post("/api/start-app/{name}", func(r *http.Request) (any, error) { return nil, a.startApp(r.PathValue("name")) })
	post("/api/meals/open", func(*http.Request) (any, error) { return nil, a.openMeals() })
	post("/api/play", func(r *http.Request) (any, error) {
		var in struct{ Video string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Video == "" {
			return nil, errors.New("couldn't read that")
		}
		return nil, a.playNext(in.Video)
	})
	post("/api/restart/{name}", func(r *http.Request) (any, error) {
		cfg := a.config()
		if cfg.AgentURL == "" {
			return nil, errors.New("the server helper isn't set up")
		}
		return nil, agentCall(&http.Client{Timeout: 40 * time.Second}, cfg, "POST", "/restart/"+url.PathEscape(r.PathValue("name")), nil, nil)
	})
	post("/api/restart-server/{id}", func(r *http.Request) (any, error) {
		cfg := a.config()
		if cfg.AgentURL == "" {
			return nil, errors.New("the server helper isn't set up")
		}
		return nil, agentCall(&http.Client{Timeout: 40 * time.Second}, cfg, "POST", "/amp/"+url.PathEscape(r.PathValue("id"))+"/restart", nil, nil)
	})
	post("/api/stop-server/{id}", func(r *http.Request) (any, error) {
		cfg := a.config()
		if cfg.AgentURL == "" {
			return nil, errors.New("the server helper isn't set up")
		}
		return nil, agentCall(&http.Client{Timeout: 40 * time.Second}, cfg, "POST", "/amp/"+url.PathEscape(r.PathValue("id"))+"/stop", nil, nil)
	})
	post("/api/connect-claude", func(*http.Request) (any, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		dirs := []string{filepath.Join(os.Getenv("APPDATA"), "Claude")}
		store, _ := filepath.Glob(filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages", "Claude_*", "LocalCache", "Roaming", "Claude"))
		_, err = connectClaude(append(dirs, store...), exe)
		return nil, err
	})
	post("/api/media/{cmd}", func(r *http.Request) (any, error) {
		var o mediaOrder
		if json.NewDecoder(r.Body).Decode(&o) != nil {
			return nil, errors.New("couldn't read that")
		}
		o.Do = r.PathValue("cmd")
		return nil, a.mediaDo(o)
	})
	ui.HandleFunc("GET /api/wallpaper/{id}", a.serveWallpaper)
	post("/api/background-picture", func(r *http.Request) (any, error) { return nil, a.saveOwnPicture(r) })
	post("/api/background/{style}", func(r *http.Request) (any, error) {
		err := a.changeConfig(func(c *Config) error { return setBackground(c, r.PathValue("style"), 0) })
		wake(a.wallWake)
		return nil, err
	})
	post("/api/mixer", func(r *http.Request) (any, error) {
		var o mixerOrder
		if json.NewDecoder(r.Body).Decode(&o) != nil {
			return nil, errors.New("couldn't read that")
		}
		return nil, a.mixerDo(o)
	})
	post("/api/check-update", func(r *http.Request) (any, error) {
		s, err := a.checkUpdate(r.Context())
		return obj{"update": s}, err
	})
	post("/api/update", func(r *http.Request) (any, error) { return nil, a.update(r.Context()) })
	ui.HandleFunc("GET /api/art/{id}", a.serveArt)
	post("/api/quit", func(*http.Request) (any, error) {
		time.AfterFunc(200*time.Millisecond, a.stop)
		return nil, nil
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !a.uiOK(r) {
			http.Error(w, "Open Command Center from its app icon.", 401)
			return
		}
		ui.ServeHTTP(w, r)
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[strings.ToLower(r.Host)] { // stops other sites from reaching this through DNS tricks
			http.Error(w, "forbidden", 403)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func (a *App) servePanel(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	i := indexPanel(a.cfg.Panels, r.PathValue("id"))
	var body string
	if i >= 0 && a.cfg.Panels[i].Type == "custom" {
		body = a.cfg.Panels[i].HTML
	}
	accent := a.cfg.Accent
	a.mu.Unlock()
	if body == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	fmt.Fprintf(w, panelBase, accent)
	w.Write([]byte(body))
}

func (a *App) serveEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ch := make(chan []byte, 16)
	a.mu.Lock()
	first := [][]byte{event("history", a.history), event("layout", a.layoutLocked()), event("state", a.state)}
	a.subs[ch] = struct{}{}
	a.mu.Unlock()
	first = append(first, event("osrs", a.osrsNow()))
	defer func() {
		a.mu.Lock()
		delete(a.subs, ch)
		a.mu.Unlock()
	}()
	for _, b := range first {
		w.Write(b)
	}
	fl.Flush()
	for {
		select {
		case b := <-ch:
			if _, err := w.Write(b); err != nil {
				return
			}
			fl.Flush()
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		}
	}
}

type settings struct {
	GameMode       string            `json:"gameMode"`
	OffVCache      bool              `json:"keepOffVCache"`
	SoftRender     bool              `json:"keepOffGPU"`
	Startup        bool              `json:"startup"`
	LHMURL         string            `json:"lhmUrl"`
	Sniffer        string            `json:"sniffer"`
	Colors         *Colors           `json:"colors"`
	ColorProfiles  []colorProfile    `json:"colorProfiles,omitempty"` // read-only, like the next
	ColorScreens   []colorScreen     `json:"colorScreens,omitempty"`
	AgentURL       string            `json:"agentUrl"`
	AgentToken     string            `json:"agentToken,omitempty"` // write-only
	HasToken       bool              `json:"hasToken"`
	RecipeURL      string            `json:"recipeUrl"`
	TrackerURL     string            `json:"trackerUrl"`
	TrackerKey     string            `json:"trackerKey,omitempty"` // write-only
	HasTracker     bool              `json:"hasTrackerKey"`
	Background     string            `json:"background"`
	BackgroundFrom string            `json:"backgroundFrom"`
	Wallpapers     []wallpaperChoice `json:"wallpapers,omitempty"` // read-only
	SolidBlur      int               `json:"solidBlur"`
	SolidClear     int               `json:"solidClear"`
	AlwaysMuted    []mutedProgram    `json:"alwaysMuted"`
	Services       []Service         `json:"services"`
	Games          []Game            `json:"games"`
	Cores          *coreSettings     `json:"cores,omitempty"`
	Clear          *clearSettings    `json:"clear,omitempty"`
	OSRSFolder     *string           `json:"osrsFolder,omitempty"`
	OpenPages      *bool             `json:"openPages,omitempty"` // by themselves, when a game starts
}

func (a *App) getSettings(w http.ResponseWriter, r *http.Request) {
	c := a.config()
	w.Header().Set("Content-Type", "application/json")
	cores, openPages := a.coreSettings(), !c.PagesByHand
	json.NewEncoder(w).Encode(settings{c.GameMode, c.OffVCache, c.SoftRender, startsWithWindows(), c.LHMURL, c.Sniffer, &c.Colors, colorProfiles(), colorScreens(), c.AgentURL, "", c.AgentToken != "", c.RecipeURL, c.TrackerURL, "", len(c.TrackerKey) > 0, c.Background, c.BackgroundFrom, wallpaperChoices(), c.SolidBlur, c.SolidClear, mutedPrograms(c), c.Services, c.Games, &cores, a.clearSettings(), a.osrsFolderNow(), &openPages})
}

func (a *App) postSettings(r *http.Request) (any, error) {
	var s settings
	if json.NewDecoder(r.Body).Decode(&s) != nil {
		return nil, errors.New("couldn't read those settings")
	}
	if len(s.Services) > 40 {
		return nil, errors.New("too many services")
	}
	for _, sv := range s.Services {
		if err := checkService(sv); err != nil {
			return nil, err
		}
	}
	if len(s.Games) > 20 {
		return nil, errors.New("too many games")
	}
	port := a.config().Port
	for _, g := range s.Games {
		if err := checkGame(g, port); err != nil {
			return nil, err
		}
	}
	for _, u := range []string{s.LHMURL, s.AgentURL, s.TrackerURL, s.RecipeURL} {
		if u != "" {
			if err := checkService(Service{"Address", u}); err != nil || strings.HasPrefix(u, "tcp:") {
				return nil, fmt.Errorf("%q isn't a valid http address", u)
			}
		}
	}
	var trackerKey []byte
	if k := strings.TrimSpace(s.TrackerKey); k != "" {
		if len(k) > 500 || hasControl(k) {
			return nil, errors.New("that doesn't look like a media tracker key")
		}
		var err error
		if trackerKey, err = protect([]byte(k)); err != nil {
			return nil, errors.New("Windows couldn't encrypt the media tracker key")
		}
	}
	newRecipes := false
	err := a.changeConfig(func(c *Config) error {
		if err := setGameMode(c, s.GameMode); err != nil {
			return err
		}
		c.OffVCache, c.SoftRender, c.LHMURL, c.Services, c.Games = s.OffVCache, s.SoftRender, s.LHMURL, s.Services, s.Games
		if s.AgentToken != "" {
			c.AgentToken = strings.TrimSpace(s.AgentToken)
		} else if s.AgentURL != c.AgentURL {
			c.AgentToken = "" // never send an old key to a new address
		}
		c.AgentURL = s.AgentURL
		if err := setBackground(c, "blur", s.SolidBlur); err != nil {
			return err
		}
		if err := setBackground(c, "clear", s.SolidClear); err != nil {
			return err
		}
		if err := setBackground(c, s.Background, 0); err != nil {
			return err
		}
		s.Sniffer = strings.Trim(strings.TrimSpace(s.Sniffer), `"`)
		if err := checkSniffer(s.Sniffer); err != nil {
			return err
		}
		c.Sniffer = s.Sniffer
		if s.Colors != nil {
			if err := checkColors(s.Colors); err != nil {
				return err
			}
			c.Colors = *s.Colors
		}
		muted := []string{}
		for _, m := range s.AlwaysMuted {
			muted = append(muted, m.ID)
		}
		if err := setAlwaysMuted(c, muted); err != nil {
			return err
		}
		if err := setBackgroundFrom(c, s.BackgroundFrom); err != nil {
			return err
		}
		if trackerKey != nil {
			c.TrackerKey = trackerKey
		} else if s.TrackerURL != c.TrackerURL {
			c.TrackerKey = nil
		}
		c.TrackerURL = s.TrackerURL
		if newRecipes = c.RecipeURL != s.RecipeURL; newRecipes {
			c.RecipeURL = s.RecipeURL
		}
		if s.OpenPages != nil {
			c.PagesByHand = !*s.OpenPages
		}
		if s.Clear != nil {
			return setClear(c, s.Clear)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.OSRSFolder != nil {
		if err := a.osrsFolder(*s.OSRSFolder); err != nil {
			return nil, fmt.Errorf("Everything else is saved, but %w", err)
		}
	}
	if newRecipes {
		a.changeMeals(func(m *Meals) { m.Due, m.URL = true, "" })
	}
	wake(a.upNextWake)
	wake(a.wallWake)
	wake(a.colorWake)
	wake(a.clearWake)
	if s.Startup != startsWithWindows() {
		if err := setStartWithWindows(s.Startup); err != nil {
			return nil, err
		}
	}
	if s.Cores != nil && s.Cores.State == "ok" { // last, because Windows may ask and get a no
		if err := a.saveCores(s.Cores.Games, s.Cores.More); err != nil {
			return nil, fmt.Errorf("Everything else is saved, but the cores weren't changed: %w", err)
		}
	}
	return nil, nil
}

// postLayout saves positions after the user drags panels around.
func (a *App) postLayout(r *http.Request) (any, error) {
	var pos []struct {
		ID             string
		Col, Row, W, H int
	}
	if json.NewDecoder(r.Body).Decode(&pos) != nil {
		return nil, errors.New("couldn't read that layout")
	}
	return nil, a.changePanels(func(ps []Panel) ([]Panel, error) {
		for _, q := range pos {
			i := indexPanel(ps, q.ID)
			if i < 0 {
				return nil, errors.New("the layout changed; try again")
			}
			p := &ps[i]
			p.Col, p.Row, p.W, p.H = q.Col, q.Row, q.W, q.H
			if err := checkPanel(p); err != nil {
				return nil, err
			}
			if p.Col < 1 || p.Col+p.W-1 > gridCols || p.Row < 1 || p.Row > 200 {
				return nil, errors.New("that position is off the grid")
			}
			if p.In != "" && p.Row+p.H-1 > gridRows {
				return nil, errors.New("there's no room below that")
			}
		}
		for i := range ps {
			for j := range ps[:i] {
				if overlaps(ps[i], ps[j]) {
					return nil, errors.New("panels can't overlap")
				}
			}
		}
		return ps, nil
	})
}
