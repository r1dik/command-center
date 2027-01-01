package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMeals(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	var got []string
	box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.String()+" "+r.Header.Get("Cookie")+r.Header.Get("Origin")+r.Header.Get("Referer"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Set-Cookie", "a=b")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		io.WriteString(w, "<!doctype html><title>Recipe Box</title><p>hello")
	}))
	defer box.Close()
	cfg := defaultConfig()
	a := newApp(cfg, false)
	a.loadMeals()
	if !a.mealsNow().Due {
		t.Error("it should look after a start")
	}
	cfg.Panels = append(cfg.Panels, Panel{ID: "meals", Type: "meals", W: 6, H: 4, Col: 1, Row: 20})
	if _, err := a.lookMeals(8770); err == nil || !strings.Contains(err.Error(), "Settings") || a.mealsNow().Trouble == "" || a.mealsNow().Due {
		t.Error("with no address:", err)
	}
	cfg.RecipeURL = box.URL + "/"
	at, err := a.lookMeals(8770)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.lookMeals(8770); err == nil {
		t.Error("looked twice at once")
	}
	door, key, _ := strings.Cut(at, "/?look=")
	ask := func(method, path, origin, body string) (int, string, http.Header) {
		r, _ := http.NewRequest(method, door+path, strings.NewReader(body))
		r.Header.Set("Cookie", "secret=1")
		r.Header.Set("Referer", "http://127.0.0.1:8770/")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		p, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Body.Close()
		b, _ := io.ReadAll(p.Body)
		return p.StatusCode, string(b), p.Header
	}
	code, page, h := ask("GET", "/?look="+key, "", "")
	if code != 200 || !strings.Contains(page, "hello") || !strings.Contains(page, "state/week") || !strings.Contains(page, key) || h.Get("X-Frame-Options") != "" || h.Get("Set-Cookie") != "" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors http://127.0.0.1:8770 ") {
		t.Errorf("the page: %d %s %v", code, page, h)
	}
	if last := got[len(got)-1]; last != "GET / " {
		t.Errorf("the Recipe Box was asked %q", last)
	}
	n := len(got)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if code, _, _ := ask(m, "/doc?k=recipes/x", door, "{}"); code != 403 {
			t.Error(m, "went through:", code)
		}
	}
	if code, _, _ := ask("GET", "/", "", ""); code != 403 || len(got) != n {
		t.Error("open without the key:", code, got[n:])
	}
	week := `{"weekOf":"2027-01-03","note":"Two","meals":[{"title":"Stew","tags":["Crock-Pot","Workday-safe"],"prep":"20 min","cook":"8 hr on Low","photo":"https://example.org/a.jpg"},
		{"title":"Ribs","tags":["Crock-Pot"],"photo":"javascript:alert(1)"},{"title":"Stir\nfry","tags":["Quick"],"photo":"/p/1.jpg"},{"title":""}]}`
	if code, _, _ := ask("POST", "/command-center-week?look=x", door, week); code != 403 {
		t.Error("the wrong key:", code)
	}
	if code, _, _ := ask("POST", "/command-center-week?look="+key, "http://elsewhere", week); code != 403 {
		t.Error("another site:", code)
	}
	if code, b, _ := ask("POST", "/command-center-week?look="+key, door, week); code != 200 {
		t.Error(code, b)
	}
	m := a.mealsNow()
	if m.WeekOf != "2027-01-03" || len(m.List) != 3 || m.Trouble != "" || m.At == 0 || !m.List[0].Early || m.List[1].Early || !m.List[1].Pot || m.List[1].Photo != "" || m.List[2].Title != "Stir fry" || m.List[2].Photo != box.URL+"/p/1.jpg" {
		b, _ := json.Marshal(m)
		t.Errorf("the plan: %s", b)
	}
	if code, _, _ := ask("GET", "/?look="+key, "", ""); code != 403 {
		t.Error("still open afterwards:", code)
	}
	b := newApp(defaultConfig(), false)
	if b.loadMeals(); len(b.mealsNow().List) != 3 || !b.mealsNow().Due {
		t.Errorf("after a restart: %+v", b.mealsNow())
	}

	// Nothing came.
	at, err = a.lookMeals(8770)
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ = strings.Cut(at, "/?look=")
	a.mealsOver("another")
	if a.mealsNow().Trouble != "" {
		t.Error("an older look ended this one")
	}
	a.mealsOver(key)
	if m := a.mealsNow(); !strings.Contains(m.Trouble, "isn't answering") || len(m.List) != 3 {
		t.Errorf("no answer: %+v", m)
	}
}

func TestFindRecipeBox(t *testing.T) {
	cfg := defaultConfig()
	cfg.AgentURL, cfg.TrackerURL = "http://box:8771", "http://box:8080"
	cfg.Services = []Service{{"Recipes", "http://box:9000"}, {"Files", "http://other:80"}, {"Game", "tcp://third:25565"}}
	a := newApp(cfg, false)
	list, given := a.recipeBoxes()
	if strings.Join(list, " ") != "http://box:9000 http://box:8095 http://other:8095 http://third:8095" || given {
		t.Error(list, given)
	}
	cfg.Panels = append(cfg.Panels, Panel{ID: "m", Type: "meals", URL: "http://mine:1"})
	if list, given = a.recipeBoxes(); len(list) != 1 || list[0] != "http://mine:1" || !given {
		t.Error(list, given)
	}
	for title, want := range map[string]bool{"Recipe Box": true, "Something else": false} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<title>"+title+"</title>") }))
		if isRecipeBox(&http.Client{Timeout: time.Second}, s.URL) != want {
			t.Error(title)
		}
		s.Close()
	}
}

// The layout gets the new panels where Old School RuneScape was, and keeps everything else.
func TestBringNew(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	cfg := defaultConfig()
	cfg.Ver = 6
	cfg.Panels = []Panel{{ID: "pc-tile", Type: "tile", Title: "PC", Col: 1, Row: 1, W: 7, H: 2, Panels: []string{"gpu"}}, {ID: "gpu", Type: "stat", Metrics: []string{"gpu.temp"}, In: "pc-tile", Col: 1, Row: 1, W: 24, H: 12},
		{ID: "games", Type: "game", Title: "Games", Col: 1, Row: 3, W: 7, H: 4}, {ID: "np", Type: "media", Col: 8, Row: 1, W: 9, H: 6}, {ID: "mix", Type: "mixer", Col: 17, Row: 1, W: 8, H: 6}, {ID: "osrs", Type: "osrs", Title: "Old School RuneScape", Col: 1, Row: 7, W: 24, H: 6}}
	a := newApp(cfg, false)
	if err := a.bringNew(); err != nil {
		t.Fatal(err)
	}
	at := func(id string) *Panel { return &a.cfg.Panels[indexPanel(a.cfg.Panels, id)] }
	if at("osrs").In != onButton || at("osrs").spot() != (Spot{1, 7, 24, 6}) || at("internet").spot() != (Spot{1, 7, 12, 6}) || at("meals").spot() != (Spot{13, 7, 12, 6}) || a.cfg.Ver != 7 {
		t.Errorf("%+v", a.cfg.Panels)
	}
	if err := a.bringNew(); err != nil || len(a.cfg.Panels) != 8 {
		t.Error("twice:", err, len(a.cfg.Panels))
	}
	// Folding and unfolding leave it behind its button.
	for _, on := range []bool{false, true} {
		if err := a.changeTiles([]TileWant{{"pc-tile", "PC", on, []string{"gpu"}}}); err != nil || at("osrs").In != onButton {
			t.Error("fold", on, err, at("osrs").In)
		}
	}
	// Back on the dashboard, it finds a free spot.
	a.changePanels(func(ps []Panel) ([]Panel, error) { return setOnButton(ps, false), nil })
	if o := at("osrs"); o.In != "" || o.Row < 13 {
		t.Errorf("shown again: %+v", o)
	}
	if s, err := a.callTool("set_panel", []byte(`{"id":"osrs","on_button":true,"col":1,"row":7}`)); err != nil || at("osrs").In != onButton || at("osrs").Row != 7 {
		t.Error(s, err, at("osrs"))
	}
	if _, err := a.callTool("set_panel", []byte(`{"id":"games","on_button":true}`)); err == nil {
		t.Error("the games went behind a button")
	}
	if _, err := a.callTool("set_panel", []byte(`{"id":"osrs","title":"OSRS"}`)); err != nil || at("osrs").In != onButton {
		t.Error("a new title:", err, at("osrs").In)
	}
	if err := a.removePanel("osrs"); err != nil || indexPanel(a.cfg.Panels, "osrs") >= 0 {
		t.Error("remove:", err)
	}
	for range 30 {
		a.undoPanels()
	}
	if at("osrs").In != "" || at("osrs").Row != 7 || indexPanel(a.cfg.Panels, "internet") >= 0 {
		t.Errorf("undone: %+v", a.cfg.Panels)
	}
}

func TestOpenMeals(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	was, opened := openInBrowser, ""
	defer func() { openInBrowser = was }()
	openInBrowser = func(u string) error { opened = u; return nil }
	a := newApp(defaultConfig(), false)
	for in, want := range map[string]string{"": "", "file:///c:/x.exe": "", "calc.exe": "", "http://box:8095": "http://box:8095/#this-week", "https://box/r/?a=b": "https://box/r/#this-week"} {
		opened = ""
		a.changeMeals(func(m *Meals) { m.URL = in })
		if err := a.openMeals(); opened != want || (err == nil) != (want != "") {
			t.Errorf("%q opened %q: %v", in, opened, err)
		}
	}
}
