package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	configVer = 7
	gridCols  = 24
	gridRows  = 12
	maxPanels = 40
	maxHTML   = 200 << 10
)

type Service struct {
	Name string `json:"name"`
	URL  string `json:"url"` // http(s)://host:port or tcp://host:port
}

// Game is a page the game panel can open. With programs listed, it opens by itself while one is running, unless PagesByHand is on.
type Game struct {
	Name    string   `json:"name"`
	Exes    []string `json:"exes"`
	URL     string   `json:"url"`
	Options string   `json:"options,omitempty"` // for the page's own app, when the Open button starts it
}

type Panel struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"`
	Title   string   `json:"title"`
	Col     int      `json:"col"`
	Row     int      `json:"row"`
	W       int      `json:"w"`
	H       int      `json:"h"`
	Metrics []string `json:"metrics,omitempty"`
	Text    string   `json:"text,omitempty"`
	URL     string   `json:"url,omitempty"`
	HTML    string   `json:"html,omitempty"`

	In     string          `json:"in,omitempty"`     // the folded tile it is in now, see tiles.go
	Panels []string        `json:"panels,omitempty"` // for a tile: what's in it
	Spots  map[string]Spot `json:"spots,omitempty"`  // its places in the layouts not in use
}

type Config struct {
	Ver            int               `json:"ver"`
	Port           int               `json:"port"`
	UIToken        string            `json:"uiToken"`
	MCPToken       string            `json:"mcpToken"`
	Accent         string            `json:"accent"`
	GameMode       string            `json:"gameMode"` // auto, on, off
	OffVCache      bool              `json:"keepOffVCache"`
	SoftRender     bool              `json:"keepOffGPU"`
	LHMURL         string            `json:"lhmUrl"`
	Sniffer        string            `json:"sniffer,omitempty"` // where SpaceSniffer is, found or typed in Settings
	Colors         Colors            `json:"colors"`
	AgentURL       string            `json:"agentUrl"`
	AgentToken     string            `json:"agentToken"`
	Background     string            `json:"background"`     // off, blur or clear
	BackgroundFrom string            `json:"backgroundFrom"` // wallpaper or picture
	SolidBlur      int               `json:"solidBlur"`      // how solid panels are, in percent, for each style
	SolidClear     int               `json:"solidClear"`
	AlwaysMuted    []string          `json:"alwaysMuted,omitempty"` // programs kept muted and off the mixer, by slider id
	TrackerURL     string            `json:"trackerUrl,omitempty"`
	TrackerKey     []byte            `json:"trackerKey,omitempty"` // encrypted by Windows for this user account
	Services       []Service         `json:"services"`
	Games          []Game            `json:"games"`
	Apps           map[string]string `json:"apps,omitempty"`      // the program behind each page on this PC, see launch.go
	RecipeURL      string            `json:"recipeUrl,omitempty"` // see meals.go; empty to look for it
	Panels         []Panel           `json:"panels"`
	Cores          map[string]string `json:"cores,omitempty"`         // game name to cache or fast, see cores.go
	CoreGames      []Game            `json:"coreGames,omitempty"`     // games with chosen cores and no page of their own
	ClearWay       bool              `json:"clearWay"`                // see clear.go
	MoveApps       map[string]bool   `json:"moveApps,omitempty"`      // changes to the usual list, by program
	IgnoredChecks  []string          `json:"ignoredChecks,omitempty"` // see setup.go
	TilesSeen      bool              `json:"tilesSeen,omitempty"`     // the offer to fold panels was answered
	Player         string            `json:"player,omitempty"`        // where the media app is, see play.go
	PagesByHand    bool              `json:"pagesByHand,omitempty"`   // a game that starts leaves the dashboard as it is
}

func newToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func dataDir() string {
	if d := os.Getenv("COMMAND_CENTER_DIR"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "CommandCenter")
}

func configPath() string { return filepath.Join(dataDir(), "config.json") }

func defaultConfig() *Config {
	return &Config{
		Ver: configVer, Port: 8770, UIToken: newToken(), MCPToken: newToken(),
		Accent: "#338ced", GameMode: "auto", Background: "blur", BackgroundFrom: "wallpaper", SolidBlur: 72, SolidClear: 55, OffVCache: true, SoftRender: true, ClearWay: true,
		LHMURL:   "http://127.0.0.1:8085/data.json",
		Services: []Service{},
		Games:    []Game{},
		Panels: []Panel{
			{ID: "gpu", Type: "stat", Title: "Graphics card", Col: 1, Row: 1, W: 6, H: 6, Metrics: []string{"gpu.temp", "gpu.usage", "gpu.power", "gpu.fan", "gpu.clock"}},
			{ID: "cpu", Type: "stat", Title: "Processor", Col: 7, Row: 1, W: 4, H: 6, Metrics: []string{"cpu.usage", "cpu.temp"}},
			{ID: "gpu-power", Type: "chart", Title: "Graphics card power", Col: 11, Row: 1, W: 4, H: 6, Metrics: []string{"gpu.power"}},
			{ID: "memory", Type: "meters", Title: "Memory and storage", Col: 15, Row: 1, W: 5, H: 8, Metrics: []string{"ram.pct", "gpu.vram_pct", "disk.*"}},
			{ID: "services", Type: "services", Title: "Server services", Col: 20, Row: 1, W: 5, H: 4},
			{ID: "load", Type: "chart", Title: "Load", Col: 1, Row: 7, W: 9, H: 6, Metrics: []string{"gpu.usage", "cpu.usage"}},
			{ID: "games", Type: "game", Title: "Games and AMP", Col: 10, Row: 7, W: 5, H: 3},
			{ID: "server", Type: "meters", Title: "Server", Col: 10, Row: 10, W: 5, H: 3, Metrics: []string{"server.cpu", "server.ram_pct"}},
			{ID: "amp", Type: "amp", Title: "AMP servers", Col: 15, Row: 9, W: 5, H: 4},
			{ID: "containers", Type: "containers", Title: "Containers", Col: 20, Row: 5, W: 5, H: 8},
		},
	}
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadConfig() (*Config, error) {
	c := defaultConfig()
	if _, err := os.Stat(configPath()); errors.Is(err, os.ErrNotExist) {
		addOSRS(c)
		return c, writeJSON(configPath(), c)
	}
	// Clear the lists first, or JSON would fill gaps in saved items with the defaults.
	c.Ver, c.Services, c.Games, c.Panels = 0, nil, nil, nil
	err := readJSON(configPath(), c)
	if err != nil {
		return nil, fmt.Errorf("can't read %s: %w", configPath(), err)
	}
	if c.Ver < 2 { // 0.1 had no game panel
		c.Games = []Game{}
		p := Panel{ID: "games", Type: "game", Title: "Games and AMP", W: 5, H: 3}
		if indexPanel(c.Panels, p.ID) < 0 {
			place(&p, c.Panels)
			c.Panels = append(c.Panels, p)
		}
		amp := Panel{ID: "amp", Type: "amp", Title: "AMP servers", W: 5, H: 4}
		if indexPanel(c.Panels, amp.ID) < 0 {
			place(&amp, c.Panels)
			c.Panels = append(c.Panels, amp)
		}
		c.Ver = 2
	}
	if c.Ver < 3 { // the server's own metrics used to be named after one machine
		for i := range c.Panels {
			c.Panels[i].Metrics = append([]string(nil), c.Panels[i].Metrics...)
			for j, m := range c.Panels[i].Metrics {
				c.Panels[i].Metrics[j] = oldServerMetric.ReplaceAllString(m, "server.$1")
			}
		}
		c.Ver = 3
	}
	if c.Ver < 4 { // 0.4 added the now playing panel; use blank space if there is enough
		p := Panel{ID: "now-playing", Type: "media"}
		if indexPanel(c.Panels, p.ID) < 0 && fitBlank(&p, c.Panels, 5, 11, 4, 7) {
			c.Panels = append(c.Panels, p)
		}
		c.Ver = 4
	}
	if c.Ver < 5 { // 0.5 added the mixer and up next: side by side in one blank strip, if there is one
		for _, s := range c.Services {
			if c.TrackerURL == "" && strings.Contains(strings.ToLower(s.Name), "tracker") && strings.HasPrefix(s.URL, "http") {
				c.TrackerURL = s.URL
			}
		}
		strip := Panel{Type: "mixer"}
		if fitBlank(&strip, c.Panels, 10, 24, 3, 5) {
			mix, next := strip, strip
			mix.ID, mix.Title, mix.W = "mixer", "Volume", strip.W/2
			next.ID, next.Type, next.Title, next.Col, next.W = "up-next", "upnext", "Up next", strip.Col+mix.W, strip.W-mix.W
			c.Panels = append(c.Panels, mix, next)
		} else if fitBlank(&strip, c.Panels, 5, 9, 3, 5) {
			strip.ID, strip.Title = "mixer", "Volume"
			c.Panels = append(c.Panels, strip)
		}
		c.Ver = 5
	}
	if c.Ver < 6 { // 0.7 added Old School RuneScape
		addOSRS(c)
		c.Ver = 6
		return c, writeJSON(configPath(), c)
	}
	return c, nil // the rest is in bringNew
}

// bringNew is what 0.12 changes: Old School RuneScape waits behind its button, and the internet and
// this week's meals take blank space, if there is enough. Undo takes it all back.
func (a *App) bringNew() error {
	if a.config().Ver >= 7 {
		return nil
	}
	if err := a.changePanels(func(ps []Panel) ([]Panel, error) { return withNew(setOnButton(ps, true)), nil }); err != nil {
		return err
	}
	return a.changeConfig(func(c *Config) error { c.Ver = 7; return nil })
}

func withNew(ps []Panel) []Panel {
	net, meals := Panel{ID: "internet", Type: "internet", Title: "Internet"}, Panel{ID: "meals", Type: "meals", Title: "This week's meals"}
	if slices.ContainsFunc(ps, func(p Panel) bool {
		return p.ID == net.ID || p.ID == meals.ID || p.Type == net.Type || p.Type == meals.Type
	}) || len(ps)+2 > maxPanels {
		return ps
	}
	both := Panel{}
	if fitBlank(&both, ps, 12, 24, 3, 6) {
		net.moveTo(Spot{both.Col, both.Row, both.W / 2, both.H})
		meals.moveTo(Spot{both.Col + both.W/2, both.Row, both.W - both.W/2, both.H})
		return append(ps, net, meals)
	}
	for _, p := range []*Panel{&meals, &net} {
		if fitBlank(p, ps, 5, 12, 3, 6) {
			ps = append(ps, *p)
		}
	}
	return ps
}

var (
	oldServerMetric = regexp.MustCompile(`^[a-z]+\.(cpu|ram_pct)$`)
	idRe            = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	accentRe        = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

func hasControl(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) >= 0
}

func checkService(s Service) error {
	if s.Name == "" || len(s.Name) > 60 || hasControl(s.Name) {
		return errors.New("service name must be 1-60 plain characters")
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "tcp") {
		return fmt.Errorf("%q: address must look like http://host:port or tcp://host:port", s.Name)
	}
	if u.Scheme == "tcp" && u.Port() == "" {
		return fmt.Errorf("%q: tcp addresses need a port", s.Name)
	}
	return nil
}

func checkGame(g Game, ownPort int) error {
	if g.Name == "" || len(g.Name) > 40 || hasControl(g.Name) {
		return errors.New("game name must be 1-40 plain characters")
	}
	if len(g.Exes) > 6 {
		return fmt.Errorf("%q lists too many programs", g.Name)
	}
	for _, e := range g.Exes {
		if len(e) > 100 || !strings.HasSuffix(strings.ToLower(e), ".exe") || strings.ContainsAny(e, `\/:`) || hasControl(e) {
			return fmt.Errorf("%q: %q must be a program name such as Game.exe, without a folder", g.Name, e)
		}
	}
	if err := checkOptions(g.Options); err != nil {
		return fmt.Errorf("%q: %w", g.Name, err)
	}
	u, err := url.Parse(g.URL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%q: the page must be an http(s) address", g.Name)
	}
	if isLoopbackHost(u.Hostname()) && u.Port() == fmt.Sprint(ownPort) {
		return fmt.Errorf("%q can't open Command Center inside itself", g.Name)
	}
	return nil
}

func isLoopbackHost(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasPrefix(h, "127.") || h == "::1" || h == "0.0.0.0" || h == "0"
}

func checkPanel(p *Panel) error {
	if !idRe.MatchString(p.ID) {
		return errors.New("id must be lowercase letters, digits, - or _ (max 40)")
	}
	if len(p.Title) > 80 || len(p.Text) > 8000 || len(p.HTML) > maxHTML || len(p.Metrics) > 12 {
		return errors.New("panel content is too large")
	}
	switch p.Type {
	case "stat", "chart", "meters":
		if len(p.Metrics) == 0 {
			return fmt.Errorf("a %s panel needs metrics", p.Type)
		}
		if p.Type == "chart" && len(p.Metrics) > 3 {
			return errors.New("a chart takes at most 3 metrics; add a second chart for more")
		}
	case "services", "containers", "clock", "game", "amp", "media", "mixer", "upnext", "osrs", "internet", "tile":
	case "note":
		if p.Text == "" {
			return errors.New("a note panel needs text")
		}
	case "web", "meals":
		if p.Type == "meals" && p.URL == "" {
			break
		}
		u, err := url.Parse(p.URL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("a %s panel needs an http(s) url", p.Type)
		}
		if isLoopbackHost(u.Hostname()) {
			return fmt.Errorf("a %s panel can't point at this PC itself", p.Type)
		}
	case "custom":
		if p.HTML == "" {
			return errors.New("a custom panel needs html")
		}
	default:
		return fmt.Errorf("unknown panel type %q", p.Type)
	}
	if p.W == 0 {
		p.W = 6
	}
	if p.H == 0 {
		p.H = 4
	}
	if p.W < 2 || p.W > gridCols || p.H < 2 || p.H > gridRows {
		return fmt.Errorf("w must be 2-%d and h 2-%d", gridCols, gridRows)
	}
	return nil
}

func overlaps(a, b Panel) bool {
	return a.In == b.In && a.In != tileOff && a.Col < b.Col+b.W && b.Col < a.Col+a.W && a.Row < b.Row+b.H && b.Row < a.Row+a.H
}

// fitBlank gives p the largest blank area on the first screen, within these sizes.
func fitBlank(p *Panel, others []Panel, minW, maxW, minH, maxH int) bool {
	best := *p
	for row := 1; row <= gridRows; row++ {
		for col := 1; col <= gridCols; col++ {
			for w := minW; w <= maxW && col+w-1 <= gridCols; w++ {
				for h := minH; h <= maxH && row+h-1 <= gridRows; h++ {
					q := *p
					q.Col, q.Row, q.W, q.H = col, row, w, h
					if w*h <= best.W*best.H {
						continue
					}
					free := true
					for _, o := range others {
						free = free && !overlaps(q, o)
					}
					if free {
						best = q
					}
				}
			}
		}
	}
	*p = best
	return best.W > 0
}

// place finds a free spot for p, growing the page downward if it is full.
func place(p *Panel, others []Panel) {
	for row := 1; row < 200; row++ {
		for col := 1; col+p.W-1 <= gridCols; col++ {
			p.Col, p.Row = col, row
			free := true
			for _, o := range others {
				if o.ID != p.ID && overlaps(*p, o) {
					free = false
					break
				}
			}
			if free {
				return
			}
		}
	}
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
