package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const historyLen = 300

type Point struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

type ServiceState struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Up   bool   `json:"up"`
	MS   int64  `json:"ms"`
	Info string `json:"info,omitempty"`
}

type Container struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Status string `json:"status"`
	Image  string `json:"image,omitempty"`
}

type GameState struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Running  bool   `json:"running"`
	Ready    bool   `json:"ready"`              // its page answers
	CanStart bool   `json:"canStart,omitempty"` // the page's app is known
	Window   bool   `json:"window"`             // its site refuses to be shown inside another page
}

type State struct {
	Time          int64              `json:"time"`
	Metrics       map[string]float64 `json:"metrics"`
	GPUName       string             `json:"gpuName,omitempty"`
	Services      []ServiceState     `json:"services"`
	Containers    []Container        `json:"containers"`
	Servers       []GameServer       `json:"servers"`
	ServerNote    string             `json:"serverNote,omitempty"`
	Agent         string             `json:"agent"` // off, ok, or an error message
	Games         []GameState        `json:"games"`
	GamePages     string             `json:"gamePages,omitempty"` // auto or hand, only filled in for Claude
	Media         *NowPlaying        `json:"media,omitempty"`
	Wallpaper     *Wallpaper         `json:"wallpaper,omitempty"`
	WallpaperNote string             `json:"wallpaperNote,omitempty"`
	ColorNote     string             `json:"colorNote,omitempty"`
	Mixer         []Channel          `json:"mixer"`
	UpNext        []UpNext           `json:"upNext"`
	UpNextNote    string             `json:"upNextNote,omitempty"`
	Update        *UpdateState       `json:"update,omitempty"`
	Version       string             `json:"version"`
	Helper        string             `json:"helperVersion,omitempty"`
	Bound         *Bound             `json:"bound,omitempty"` // what holds the running game back
	Setup         []SetupItem        `json:"setup,omitempty"` // settings that cost speed, see setup.go
	Internet      *Internet          `json:"internet,omitempty"`
	Meals         *Meals             `json:"meals,omitempty"`
	Cleared       *Cleared           `json:"cleared,omitempty"` // background programs moved for a game, see clear.go
	Gaming        bool               `json:"gaming"`
	Interval      int                `json:"interval"`
}

type frameCheck struct {
	at      time.Time
	refused bool
}

type App struct {
	frames  map[string]frameCheck // only touched by the probe loop
	mu      sync.Mutex
	cfg     *Config
	state   State
	history map[string][]Point
	undo    [][]Panel
	subs    map[chan []byte]struct{}
	demo    bool
	quit    chan struct{}
	once    sync.Once

	mediaCmd   chan mediaOrder
	mixerCmd   chan mixerOrder
	mixerWake  chan struct{}
	upNextWake chan struct{}
	wallWake   chan struct{}
	colorWake  chan struct{}
	clearWake  chan struct{}
	osrsWake   chan struct{}
	osrs       osrsWatch
	wallFile   wallpaperFile
	art        artwork
	artID      string
	artProblem atomic.Value // why the last cover didn't load, for the test

	latest        release
	helperVersion string
	updating      sync.Mutex
	respawn       atomic.Bool
	starting      sync.Mutex
	sniffing      sync.Mutex
	learned       map[string]bool // pages whose app has been looked up; only checkGames uses it
	splits        map[string]*split
	on            map[string]bool // which of cfg.CoreGames are running

	finding sync.Mutex // for the two below
	found   []FoundGame
	foundAt time.Time

	mover  mover
	slow   slowWatch
	screen screenGame
	names  screenNames

	playing    sync.Mutex // one title at a time
	playerPort int
	playerSeen bool // the media app was open at the last look; only checkGames uses it

	meals mealDoor

	checking sync.Mutex // one setup check at a time
	remote   *remoteDoor
}

func newApp(cfg *Config, demo bool) *App {
	return &App{cfg: cfg, demo: demo, playerPort: playerPort, remote: newRemote(), history: map[string][]Point{}, subs: map[chan []byte]struct{}{},
		quit: make(chan struct{}), mediaCmd: make(chan mediaOrder), mixerCmd: make(chan mixerOrder), mixerWake: make(chan struct{}, 1), upNextWake: make(chan struct{}, 1), wallWake: make(chan struct{}, 1), colorWake: make(chan struct{}, 1), clearWake: make(chan struct{}, 1), osrsWake: make(chan struct{}, 1), state: State{Agent: "off", Metrics: map[string]float64{}, Services: []ServiceState{}, Containers: []Container{}, Games: []GameState{}, Servers: []GameServer{}, Mixer: []Channel{}, UpNext: []UpNext{}}}
}

func (a *App) stop() { a.once.Do(func() { close(a.quit) }) }

func event(name string, v any) []byte {
	b, _ := json.Marshal(v)
	return []byte("event: " + name + "\ndata: " + string(b) + "\n\n")
}

// send must be called with a.mu held. A slow page misses a tick instead of blocking.
func (a *App) send(b []byte) {
	for ch := range a.subs {
		select {
		case ch <- b:
		default:
		}
	}
}

type Layout struct {
	Panels []Panel `json:"panels"`
	Accent string  `json:"accent"`

	Background string `json:"background"`
	SolidBlur  int    `json:"solidBlur"`
	SolidClear int    `json:"solidClear"`

	Tiles      []TileWant `json:"tiles"` // those there are and those that could be
	OfferTiles bool       `json:"offerTiles,omitempty"`

	PagesByHand bool `json:"pagesByHand,omitempty"`
}

func (a *App) layoutLocked() Layout {
	ps := make([]Panel, len(a.cfg.Panels))
	copy(ps, a.cfg.Panels)
	for i := range ps {
		ps[i].HTML = "" // served separately, from its own sandboxed page
		ps[i].Spots = nil
	}
	return Layout{ps, a.cfg.Accent, a.cfg.Background, a.cfg.SolidBlur, a.cfg.SolidClear, tileChoices(a.cfg.Panels), offerTiles(a.cfg), a.cfg.PagesByHand}
}

// changePanels runs fn on a copy of the panels, saves the result and keeps an undo step.
func (a *App) changePanels(fn func([]Panel) ([]Panel, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	old := a.cfg.Panels
	next, err := fn(append([]Panel(nil), old...))
	if err != nil {
		return err
	}
	a.cfg.Panels = next
	if err := writeJSON(configPath(), a.cfg); err != nil {
		a.cfg.Panels = old
		return err
	}
	a.undo = append(a.undo, old)
	if len(a.undo) > 30 {
		a.undo = a.undo[1:]
	}
	a.send(event("layout", a.layoutLocked()))
	wake(a.mixerWake)
	wake(a.upNextWake)
	wake(a.osrsWake)
	return nil
}

func (a *App) undoPanels() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.undo) == 0 {
		return errors.New("nothing to undo")
	}
	cur := a.cfg.Panels
	a.cfg.Panels = a.undo[len(a.undo)-1]
	if err := writeJSON(configPath(), a.cfg); err != nil {
		a.cfg.Panels = cur
		return err
	}
	a.undo = a.undo[:len(a.undo)-1]
	a.send(event("layout", a.layoutLocked()))
	return nil
}

// changeConfig edits everything other than panels.
func (a *App) changeConfig(fn func(*Config) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := *a.cfg
	next.Services = append([]Service(nil), a.cfg.Services...)
	next.Games = append([]Game(nil), a.cfg.Games...)
	if err := fn(&next); err != nil {
		return err
	}
	if err := writeJSON(configPath(), &next); err != nil {
		return err
	}
	*a.cfg = next
	a.send(event("layout", a.layoutLocked()))
	return nil
}

func (a *App) config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return *a.cfg
}

func (a *App) isGaming(mode string) bool {
	switch mode {
	case "on":
		return true
	case "off":
		return false
	}
	if a.demo || !fullscreenApp() {
		return false
	}
	if _, ok := a.runningGame(); ok {
		return true
	}
	return screenIsGame(a.names.of(fullWindows()), gameExes(a.config(), a.foundNow()))
}

// isBusy also counts a film or anything else that fills a screen.
func (a *App) isBusy(mode string) bool {
	return mode == "on" || mode != "off" && !a.demo && fullscreenApp()
}

func (a *App) run() {
	go a.probeLoop()
	src := newSource()
	start := time.Now()
	for {
		cfg := a.config()
		gaming := a.isGaming(cfg.GameMode)
		interval := 2 * time.Second
		if gaming {
			interval = 5 * time.Second
		}
		m := map[string]float64{}
		name := ""
		if a.demo {
			demoMetrics(m, time.Since(start).Seconds())
			name = "Demo graphics card"
			a.setBound(demoBound(time.Since(start).Seconds()))
		} else {
			name = src.read(m)
			a.setBound(src.bound(a, m))
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		m["app.mem_mb"] = float64((ms.Sys - ms.HeapReleased) >> 20)
		a.tick(m, name, gaming, interval)
		select {
		case <-a.quit:
			return
		case <-time.After(interval):
		}
	}
}

func (a *App) tick(m map[string]float64, gpu string, gaming bool, interval time.Duration) {
	now := time.Now().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, v := range a.state.Metrics { // slower sources are merged in from the probe loop
		if strings.HasPrefix(k, "server.") || strings.HasPrefix(k, "fan.") || strings.HasPrefix(k, "net.") || (k == "cpu.temp" && !a.demo) {
			m[k] = v
		}
	}
	for k, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			delete(m, k)
			continue
		}
		m[k] = math.Round(v*10) / 10
		h := append(a.history[k], Point{now, m[k]})
		if len(h) > historyLen {
			h = append([]Point(nil), h[len(h)-historyLen:]...)
		}
		a.history[k] = h
	}
	a.countSplit(m)
	a.state.Time, a.state.Metrics, a.state.GPUName = now, m, gpu
	a.state.Update, a.state.Version, a.state.Helper = a.updateState(), version, a.helperVersion
	a.state.Gaming, a.state.Interval = gaming, int(interval/time.Second)
	if len(a.subs) > 0 {
		a.send(event("state", a.state))
	}
}

func (a *App) setSlow(prefix string, vals map[string]float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := map[string]float64{}
	for k, v := range a.state.Metrics {
		if !strings.HasPrefix(k, prefix) {
			m[k] = v
		}
	}
	for k, v := range vals {
		m[k] = v
	}
	a.state.Metrics = m
}

func (a *App) probeLoop() {
	if a.demo {
		a.mu.Lock()
		a.state.Services = []ServiceState{{"AMP", "", true, 4, ""}, {"Media tracker", "", true, 7, ""}, {"Dockge", "", true, 5, ""}, {"Homepage", "", false, 0, "no answer"}}
		a.state.Containers = []Container{{"aiostreams", "running", "Up 3 days", ""}, {"aiometadata", "running", "Up 3 days", ""}, {"tracker", "running", "Up 9 hours", ""}, {"homepage", "exited", "Exited (1) 12 minutes ago", ""}}
		a.state.Media = &NowPlaying{App: "Spotify", Title: "A song with quite a long title", Artist: "Some artist", Album: "An album", Playing: true, Next: true, Prev: true, Art: "demo",
			Length: 254, Position: 71, PositionAt: time.Now().UnixMilli(), CanSeek: true, CanShuffle: true, Shuffle: true, CanRepeat: true,
			Players: []Player{{"a", "Spotify", true, true}, {"b", "YouTube Music", false, false}}}
		a.latest, a.helperVersion = release{Tag: "v9.0.0"}, "9.0.0"
		a.state.Mixer = []Channel{{ID: "", Name: "Overall", Volume: 72, Active: true, Recent: true}, {ID: "game.exe", Name: "Some game", Volume: 55, Active: true, Game: true, Recent: true}, {ID: "discord.exe", Name: "Discord", Volume: 90, Active: true, Recent: true},
			{ID: "firefox.exe", Name: "Firefox", Volume: 100, Muted: true, Recent: true}, {ID: "launcher.exe", Name: "Launcher", Volume: 100}, {ID: "spotify.exe", Name: "Spotify", Volume: 34, Active: true, Recent: true}, {ID: "system", Name: "System sounds", Volume: 20}}
		a.state.UpNext = []UpNext{{Title: "A show with new episodes", Line: "S2 E5 and 1 more", Detail: "New today", New: true, Video: "demo:2:5"}, {Title: "Another show", Line: "S1 E9", Detail: "New 3 days ago", New: true, Video: "demo2:1:9"}, {Title: "A movie", Detail: "1 h 12 min left", Percent: 38, Video: "demo3"},
			{Title: "A long-running series", Line: "S4 E11", Detail: "9 min left", Percent: 79, Video: "demo4:4:11"}, {Title: "One more", Line: "S1 E2", Detail: "20 min left", Percent: 15, Video: "demo5:1:2"}}
		a.state.Internet, a.state.Meals = demoInternet(time.Now()), demoMeals(time.Now())
		a.state.Agent = "ok"
		a.state.Servers = []GameServer{{"1", "Survival", "Minecraft", "up", "2 of 20 players", 2, 20}, {"2", "Creative", "Minecraft", "down", "Stopped", 0, 20}, {"3", "Test server", "Minecraft", "busy", "Starting", 0, 10}}
		for _, g := range a.cfg.Games {
			a.state.Games = append(a.state.Games, GameState{Name: g.Name, URL: g.URL, Ready: true})
		}
		a.mu.Unlock()
		a.setSlow("server.", map[string]float64{"server.cpu": 11, "server.ram_pct": 46})
		return
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	last := time.Time{}
	for {
		cfg := a.config()
		a.checkGames(client, cfg)
		gaming := a.isGaming(cfg.GameMode)
		every := 15 * time.Second
		if gaming {
			every = time.Minute
		}
		if cfg.LHMURL != "" {
			vals := readLHM(client, cfg.LHMURL)
			fans, temp := map[string]float64{}, map[string]float64{}
			for k, v := range vals {
				if k == "cpu.temp" {
					temp[k] = v
				} else {
					fans[k] = v
				}
			}
			a.setSlow("cpu.temp", temp)
			a.setSlow("fan.", fans)
		}
		if time.Since(last) >= every {
			last = time.Now()
			a.probeOnce(client, cfg)
		}
		pause := 4 * time.Second
		if gaming {
			pause = 10 * time.Second
		}
		select {
		case <-a.quit:
			return
		case <-time.After(pause):
		}
	}
}

func (a *App) refusesFrame(client *http.Client, u string) bool {
	if c, ok := a.frames[u]; ok && time.Since(c.at) < 10*time.Minute {
		return c.refused
	}
	r, err := client.Get(u)
	if err != nil {
		return false // asked again next time
	}
	r.Body.Close()
	if a.frames == nil {
		a.frames = map[string]frameCheck{}
	}
	a.frames[u] = frameCheck{time.Now(), headerRefusesFrame(r.Header)}
	return a.frames[u].refused
}

func headerRefusesFrame(h http.Header) bool {
	for _, csp := range h.Values("Content-Security-Policy") {
		for _, d := range strings.Split(csp, ";") {
			f := strings.Fields(strings.ToLower(d))
			if len(f) > 0 && f[0] == "frame-ancestors" { // this wins over the older header
				for _, s := range f[1:] {
					if s == "*" || s == "http:" {
						return false
					}
				}
				return true
			}
		}
	}
	return h.Get("X-Frame-Options") != ""
}

// checkGames looks for game programs by name only; it never opens or reads them.
func (a *App) checkGames(client *http.Client, cfg Config) {
	running, names := map[string]bool{}, processNames()
	for _, n := range names {
		running[strings.ToLower(n)] = true
	}
	a.respell(names)
	a.rememberPlayer(names)
	out := make([]GameState, len(cfg.Games))
	for i, g := range cfg.Games {
		out[i] = GameState{Name: g.Name, URL: g.URL, Ready: true}
		for _, e := range g.Exes {
			out[i].Running = out[i].Running || running[strings.ToLower(e)]
		}
		// A page on this PC only exists while its app is open.
		if u, err := url.Parse(g.URL); err == nil && isLoopbackHost(u.Hostname()) {
			out[i].Ready = probe(client, Service{g.Name, g.URL}).Up
			if out[i].Ready && !a.learned[g.URL] {
				a.learnApp(g.URL)
				if a.learned == nil {
					a.learned = map[string]bool{}
				}
			}
			if a.learned != nil {
				a.learned[g.URL] = out[i].Ready
			}
			out[i].CanStart = a.config().Apps[g.URL] != ""
		}
		out[i].Window = a.refusesFrame(client, g.URL)
	}
	on := map[string]bool{}
	for _, g := range cfg.CoreGames {
		for _, e := range g.Exes {
			on[g.Name] = on[g.Name] || running[strings.ToLower(e)]
		}
	}
	a.mu.Lock()
	a.state.Games, a.on = out, on
	a.mu.Unlock()
}

func (a *App) probeOnce(client *http.Client, cfg Config) {
	res := make([]ServiceState, len(cfg.Services))
	var wg sync.WaitGroup
	for i, s := range cfg.Services {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = probe(client, s)
		}()
	}
	wg.Wait()
	status, containers := "off", []Container{}
	servers, note, helperVersion := []GameServer{}, "", ""
	stats := map[string]float64{}
	if cfg.AgentURL != "" {
		var r AgentReport
		if err := agentCall(client, cfg, "GET", "/report", nil, &r); err != nil {
			status = err.Error()
			if errors.Is(err, errHelperSilent) {
				status = helperSilent(cfg.AgentURL, res)
			}
		} else {
			status = "ok"
			if r.DockerError != "" {
				status = "Docker: " + r.DockerError
			}
			if r.Containers != nil {
				containers = r.Containers
			}
			helperVersion = r.Version
			if note = r.AMPError; note == "" && r.Servers == nil {
				note = "Update the server helper to see AMP servers"
			}
			if r.Servers != nil {
				servers = r.Servers
			}
			stats["server.cpu"], stats["server.ram_pct"] = r.CPU, r.RAMPct
		}
	}
	a.setSlow("server.", stats)
	a.mu.Lock()
	a.state.Services, a.state.Containers, a.state.Agent = res, containers, status
	a.state.Servers, a.state.ServerNote, a.helperVersion = servers, note, helperVersion
	a.mu.Unlock()
}

var errHelperSilent = errors.New("server helper isn't answering")

// helperSilent says what to do about it. If something else on the same server answers, the server
// itself is on.
func helperSilent(agent string, services []ServiceState) string {
	on := false
	if h, err := url.Parse(agent); err == nil {
		for _, s := range services {
			u, err := url.Parse(s.URL)
			on = on || s.Up && err == nil && strings.EqualFold(u.Hostname(), h.Hostname())
		}
	}
	if on {
		return "The server helper isn't answering. Open ServerHelper.exe on the server"
	}
	return "The server isn't answering. If it's on, open ServerHelper.exe there"
}

func probe(client *http.Client, s Service) ServiceState {
	st := ServiceState{Name: s.Name, URL: s.URL}
	u, err := url.Parse(s.URL)
	if err != nil {
		st.Info = "bad address"
		return st
	}
	t := time.Now()
	if u.Scheme == "tcp" {
		c, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
		if err != nil {
			st.Info = "no answer"
			return st
		}
		c.Close()
		st.Up = true
	} else {
		r, err := client.Get(s.URL)
		if err != nil {
			st.Info = "no answer"
			return st
		}
		r.Body.Close()
		st.Up = r.StatusCode < 500
		if !st.Up {
			st.Info = "error " + strconv.Itoa(r.StatusCode)
		}
	}
	st.MS = time.Since(t).Milliseconds()
	return st
}

func agentCall(client *http.Client, cfg Config, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.AgentURL, "/")+path, rd)
	if err != nil {
		return errors.New("bad helper address")
	}
	req.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
	r, err := client.Do(req)
	if err != nil {
		return errHelperSilent
	}
	defer r.Body.Close()
	if r.StatusCode == 401 {
		return errors.New("server helper rejected the key")
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if r.StatusCode != 200 {
		return fmt.Errorf("server helper: %s", strings.TrimSpace(string(b)))
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return errors.New("server helper sent something unreadable")
	}
	return nil
}

// ---- LibreHardwareMonitor (optional: CPU temperature and case fans) ----

type lhmNode struct {
	Text, Value string
	Children    []lhmNode
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func lhmNumber(s string) (float64, bool) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.Replace(f[0], ",", ".", 1), 64)
	return v, err == nil
}

func parseLHM(root lhmNode) map[string]float64 {
	out := map[string]float64{}
	best := 99
	names := []string{"Core (Tctl/Tdie)", "Core (Tctl)", "Core (Tdie)", "CPU Package"}
	var walk func(lhmNode)
	walk = func(n lhmNode) {
		if v, ok := lhmNumber(n.Value); ok {
			if strings.HasSuffix(n.Value, "°C") {
				for i, want := range names {
					if n.Text == want && i < best {
						best = i
						out["cpu.temp"] = v
					}
				}
			}
			if strings.HasSuffix(n.Value, "RPM") && v > 0 && len(out) < 16 {
				out["fan."+strings.Trim(slugRe.ReplaceAllString(strings.ToLower(n.Text), "_"), "_")] = v
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

func readLHM(client *http.Client, u string) map[string]float64 {
	r, err := client.Get(u)
	if err != nil {
		return nil
	}
	defer r.Body.Close()
	var root lhmNode
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&root) != nil {
		return nil
	}
	return parseLHM(root)
}

func demoMetrics(m map[string]float64, t float64) {
	w := func(base, amp, per float64) float64 {
		return base + amp*math.Sin(t/per) + amp*0.4*math.Sin(t/per*2.7+1)
	}
	m["gpu.temp"], m["gpu.usage"], m["gpu.power"] = w(61, 4, 40), w(74, 14, 17), w(312, 45, 17)
	m["gpu.fan"], m["gpu.clock"], m["gpu.vram_pct"] = w(42, 4, 45), w(2610, 60, 13), w(58, 3, 60)
	m["cpu.usage"], m["cpu.temp"], m["ram.pct"] = w(28, 9, 11), w(64, 5, 23), w(47, 2, 70)
	m["disk.c"], m["disk.d"], m["disk.h"], m["disk.i"] = 71, 38, 88.4, 96.2
	m["free.c"], m["free.d"], m["free.h"], m["free.i"] = 540, 1240, 232, 71
}

func sortedKeys(m map[string]float64) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
