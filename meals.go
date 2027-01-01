package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The meals panel shows this week's plan from a Recipe Box, a recipe page on the home server. That
// server has no list to ask for: only its page knows how to read the recipes. So now and then, never
// during a game, the dashboard opens that page out of sight for a moment, through the door below,
// which adds a few lines that hand over the plan. The door lets nothing but reading through, so
// nothing in the Recipe Box can change, and it's shut the rest of the time.

const (
	recipePort = "8095"
	mealsEvery = 2 * time.Hour
	mealsRetry = 10 * time.Minute
	mealsWait  = 40 * time.Second
)

type Meal struct {
	Title  string `json:"title"`
	Photo  string `json:"photo,omitempty"`
	Prep   string `json:"prep,omitempty"`
	Cook   string `json:"cook,omitempty"`
	Serves string `json:"serves,omitempty"`
	Pot    bool   `json:"pot,omitempty"`   // made in a slow cooker
	Early  bool   `json:"early,omitempty"` // and it can be started before work
}

type Meals struct {
	WeekOf  string `json:"weekOf,omitempty"` // as 2027-01-03
	Note    string `json:"note,omitempty"`
	List    []Meal `json:"list"`
	At      int64  `json:"at,omitempty"`  // when it was read
	URL     string `json:"url,omitempty"` // the Recipe Box
	Due     bool   `json:"due,omitempty"` // time to look again
	Trouble string `json:"trouble,omitempty"`
}

type mealDoor struct {
	mu      sync.Mutex
	ln      net.Listener
	base    *url.URL
	key     string
	until   time.Time
	reached bool   // the Recipe Box answered
	problem string // what the page said went wrong
	tried   time.Time
}

func mealsFile() string { return filepath.Join(dataDir(), "meals.json") }

// loadMeals shows the last plan at once after a start.
func (a *App) loadMeals() {
	m := &Meals{}
	if readJSON(mealsFile(), m) != nil {
		m = &Meals{}
	}
	if m.List == nil {
		m.List = []Meal{}
	}
	m.Due, m.Trouble = true, ""
	a.mu.Lock()
	a.state.Meals = m
	a.mu.Unlock()
}

// mealsLoop only says when it's time to look. The panel does the looking, while it's on screen.
func (a *App) mealsLoop() {
	a.loadMeals()
	for {
		select {
		case <-a.quit:
			return
		case <-time.After(20 * time.Second):
		}
		a.meals.mu.Lock()
		tried := a.meals.tried
		a.meals.mu.Unlock()
		a.changeMeals(func(m *Meals) {
			pause := mealsEvery
			if m.Trouble != "" {
				pause = mealsRetry
			}
			m.Due = m.Due || time.Since(tried) > pause
		})
	}
}

func (a *App) mealsNow() Meals {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Meals == nil {
		return Meals{}
	}
	return *a.state.Meals
}

func (a *App) changeMeals(fn func(*Meals)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := Meals{List: []Meal{}}
	if a.state.Meals != nil {
		m = *a.state.Meals
	}
	fn(&m)
	a.state.Meals = &m
}

// recipeBoxes lists where the Recipe Box may be: the address that was given, or its usual port on the
// server that's known already.
func (a *App) recipeBoxes() (list []string, given bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.cfg.Panels {
		if p.Type == "meals" && p.URL != "" {
			return []string{p.URL}, true
		}
	}
	if a.cfg.RecipeURL != "" {
		return []string{a.cfg.RecipeURL}, true
	}
	add := func(s string) {
		for _, x := range list {
			if x == s {
				return
			}
		}
		list = append(list, s)
	}
	if a.state.Meals != nil && a.state.Meals.URL != "" {
		add(a.state.Meals.URL)
	}
	all := []string{a.cfg.AgentURL, a.cfg.TrackerURL}
	for _, s := range a.cfg.Services {
		if n := strings.ToLower(s.Name); strings.Contains(n, "recipe") && strings.HasPrefix(s.URL, "http") {
			add(s.URL)
		}
		all = append(all, s.URL)
	}
	for _, s := range all {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" && len(list) < 6 {
			add("http://" + net.JoinHostPort(u.Hostname(), recipePort))
		}
	}
	return list, false
}

func isRecipeBox(client *http.Client, base string) bool {
	r, err := client.Get(strings.TrimRight(base, "/") + "/")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	return r.StatusCode == 200 && bytes.Contains(b, []byte("<title>Recipe Box"))
}

// lookMeals opens the door for a moment and says where it is.
func (a *App) lookMeals(port int) (string, error) {
	fail := func(s string) (string, error) {
		a.changeMeals(func(m *Meals) { m.Due, m.Trouble = false, s })
		return "", errors.New(s)
	}
	d := &a.meals
	d.mu.Lock()
	if time.Now().Before(d.until) {
		d.mu.Unlock()
		return "", errors.New("already looking")
	}
	d.tried = time.Now()
	d.mu.Unlock()
	a.changeMeals(func(m *Meals) { m.Due = false })
	boxes, given := a.recipeBoxes()
	known := a.mealsNow().At > 0
	found, client := "", &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, b := range boxes {
		if given || isRecipeBox(client, b) {
			found = b
			break
		}
	}
	base, err := url.Parse(strings.TrimRight(found, "/"))
	if found == "" || err != nil || base.Host == "" {
		if given || known {
			return fail("Your Recipe Box isn't answering.")
		}
		return fail("Enter your Recipe Box's address in Settings, under Server.")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ln == nil {
		if d.ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return "", err
		}
		srv := &http.Server{Handler: a.mealDoorHandler(port), ReadHeaderTimeout: 5 * time.Second}
		go srv.Serve(d.ln)
	}
	base.Fragment, base.RawQuery = "", ""
	d.base, d.key, d.until, d.reached, d.problem = base, newToken(), time.Now().Add(mealsWait), false, ""
	key := d.key
	time.AfterFunc(mealsWait, func() { a.mealsOver(key) })
	return fmt.Sprintf("http://%s/?look=%s", d.ln.Addr(), d.key), nil
}

var openInBrowser = openPage // the tests put their own here

// openMeals opens the Recipe Box in the browser Windows uses for links. In the dashboard's own window
// its links would open in Edge. The address is the one that was found, never one from the page.
func (a *App) openMeals() error {
	u, err := url.Parse(strings.TrimRight(a.mealsNow().URL, "/") + "/")
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return errors.New("your Recipe Box hasn't been found yet")
	}
	if a.demo {
		return nil
	}
	u.RawQuery, u.Fragment = "", "this-week"
	return openInBrowser(u.String())
}

// mealsOver shuts the door, and says what went wrong if nothing came.
func (a *App) mealsOver(key string) {
	d := &a.meals
	d.mu.Lock()
	if d.key != key {
		d.mu.Unlock()
		return
	}
	reached, problem := d.reached, d.problem
	d.key, d.until = "", time.Time{}
	d.mu.Unlock()
	a.changeMeals(func(m *Meals) {
		switch {
		case !reached:
			m.Trouble = "Your Recipe Box isn't answering."
		case problem != "":
			m.Trouble = problem
		default:
			m.Trouble = "Your Recipe Box opened, but didn't show this week's plan."
		}
	})
}

// What is added to the page while it's read.
const mealScript = `<script>(async()=>{
const tell=x=>fetch("/command-center-week?look=KEY",{method:"POST",body:JSON.stringify(x)});
try{
 for(let i=0;i<50&&!(window.claude&&claude.use);i++)await new Promise(k=>setTimeout(k,200));
 const db=await claude.use("db"); let week=null,book=null;
 const send=()=>{ if(!week||!book)return; const ids=Array.isArray(week.ids)?week.ids.map(String):[],by=new Map(book.docs.map(d=>[d.id,d.data()])); if(ids.length&&!by.size)return;
  tell({weekOf:String(week.weekOf||""),note:String(week.note||""),meals:ids.filter(i=>by.has(i)).slice(0,20).map(i=>{const r=by.get(i);return{title:String(r.title||""),tags:(Array.isArray(r.tags)?r.tags:[]).map(String),prep:String(r.prep||""),cook:String(r.cook||""),serves:String(r.serves||""),photo:String(r.photo&&r.photo.u||"")}})}) };
 db.doc("state/week").onSnapshot(s=>{ if(s.exists)week=s.data(); else if(!(s.metadata&&s.metadata.fromCache))week={}; send() },()=>tell({problem:true}));
 db.collection("recipes").onSnapshot(s=>{ book=s; send() },()=>tell({problem:true}));
}catch(e){ tell({problem:true}) }
})()</script>`

func (a *App) mealDoorHandler(port int) http.Handler {
	d := &a.meals
	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			d.mu.Lock()
			base := d.base
			d.mu.Unlock()
			q := p.In.URL.Query()
			q.Del("look")
			p.Out.URL.RawQuery = q.Encode()
			p.SetURL(base)
			for _, h := range []string{"Cookie", "Origin", "Referer", "Authorization", "Accept-Encoding"} {
				p.Out.Header.Del(h)
			}
		},
		ModifyResponse: func(r *http.Response) error {
			h := r.Header
			for _, k := range []string{"Set-Cookie", "X-Frame-Options", "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy", "Cross-Origin-Embedder-Policy", "Service-Worker-Allowed", "Strict-Transport-Security"} {
				h.Del(k)
			}
			d.mu.Lock()
			key := d.key
			d.mu.Unlock()
			// It can talk to this door only: no pictures, no other sites.
			h.Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; worker-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors http://127.0.0.1:%d http://localhost:%d", port, port))
			if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
				return nil
			}
			b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
			r.Body.Close()
			if err != nil {
				return err
			}
			d.mu.Lock()
			if d.reached = true; r.StatusCode >= 300 {
				d.problem = fmt.Sprintf("Your Recipe Box answered with error %d.", r.StatusCode)
				if r.StatusCode < 400 || r.StatusCode == 401 || r.StatusCode == 403 {
					d.problem = "Your Recipe Box asks for a sign-in, so it can't be read from here."
				}
			}
			d.mu.Unlock()
			b = append(b, strings.Replace(mealScript, "KEY", key, 1)...)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
			h.Set("Content-Length", fmt.Sprint(len(b)))
			h.Del("Content-Encoding")
			h.Set("Cache-Control", "no-store")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) { http.Error(w, "no answer", 502) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		open, key, at := time.Now().Before(d.until), d.key, d.ln.Addr().String()
		d.mu.Unlock()
		if !open || r.Host != at {
			http.Error(w, "closed", 403)
			return
		}
		if r.URL.Path == "/command-center-week" {
			if r.Method != "POST" || r.URL.Query().Get("look") != key || r.Header.Get("Origin") != "http://"+at {
				http.Error(w, "no", 403)
				return
			}
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
			if err == nil {
				err = a.mealsCame(b)
			}
			if err != nil {
				http.Error(w, err.Error(), 400)
			}
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" { // the page can read, never change anything
			http.Error(w, "only reading", 403)
			return
		}
		if r.URL.Path == "/" && r.URL.Query().Get("look") != key {
			http.Error(w, "no", 403)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func shorten(s string, n int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s))
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func (a *App) mealsCame(b []byte) error {
	var in struct {
		Problem      bool
		WeekOf, Note string
		Meals        []struct {
			Title, Prep, Cook, Serves, Photo string
			Tags                             []string
		}
	}
	if json.Unmarshal(b, &in) != nil {
		return errors.New("couldn't read that")
	}
	d := &a.meals
	d.mu.Lock()
	base := d.base
	if in.Problem {
		d.problem = "Your Recipe Box couldn't load its recipes."
	} else {
		d.key, d.until = "", time.Time{}
	}
	d.mu.Unlock()
	if in.Problem {
		return nil
	}
	m := Meals{Note: shorten(in.Note, 300), List: []Meal{}, At: time.Now().UnixMilli(), URL: base.String()}
	if _, err := time.Parse(time.DateOnly, in.WeekOf); err == nil {
		m.WeekOf = in.WeekOf
	}
	for i, x := range in.Meals {
		if i >= 20 {
			break
		}
		y := Meal{Title: shorten(x.Title, 120), Prep: shorten(x.Prep, 40), Cook: shorten(x.Cook, 40), Serves: shorten(x.Serves, 20)}
		safe := false
		for _, t := range x.Tags {
			t = strings.ToLower(t)
			y.Pot = y.Pot || strings.Contains(t, "crock") || strings.Contains(t, "slow cook")
			safe = safe || strings.Contains(t, "workday")
		}
		y.Early = y.Pot && safe
		if u, err := base.Parse(x.Photo); err == nil && x.Photo != "" && len(x.Photo) < 2000 && (u.Scheme == "https" || u.Scheme == "http" && u.Host == base.Host) {
			y.Photo = u.String()
		}
		if y.Title != "" {
			m.List = append(m.List, y)
		}
	}
	writeJSON(mealsFile(), m)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.Meals = &m
	a.send(event("state", a.state))
	return nil
}
