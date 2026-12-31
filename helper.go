package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// How the server helper runs. It has no window: opening ServerHelper.exe hands the work to a copy in
// the background, which Windows' Task Scheduler starts at sign-in and looks after once a minute, and
// shows a page about it. It runs as the user and not as a service, because Docker Desktop and the
// saved AMP password belong to that user account.

type agentConfig struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	AMPURL  string `json:"ampUrl"`
	AMPUser string `json:"ampUser,omitempty"`
	AMPPass []byte `json:"ampPass,omitempty"` // encrypted by Windows for this user account
	Stopped bool   `json:"stopped,omitempty"` // by the user, until they open the helper again
	Told    bool   `json:"told,omitempty"`    // Windows has shown where the helper lives now
}

func helperConfigPath() string { return filepath.Join(dataDir(), "helper.json") }
func helperLogPath() string    { return filepath.Join(dataDir(), "helper.log") }

func loadHelper() (agentConfig, error) {
	cfg := agentConfig{Port: 8771, Token: newToken(), AMPURL: "http://127.0.0.1:8080"}
	err := readJSON(helperConfigPath(), &cfg)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, writeJSON(helperConfigPath(), cfg)
	}
	if err != nil {
		return cfg, fmt.Errorf("can't read %s: %w", helperConfigPath(), err)
	}
	return cfg, nil
}

// ---- Log: a few lines that say when the helper started and stopped, and why ----

const logTime = "2006-01-02 15:04:05"

var logLock sync.Mutex

// note adds a line to the helper's log. A line that only repeats the last one is left out.
func note(format string, args ...any) {
	logLock.Lock()
	defer logLock.Unlock()
	text := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")
	if last := lastLines(1); len(last) == 1 && strings.HasSuffix(last[0], " "+text) && !strings.HasPrefix(text, "Started") {
		return
	}
	if fi, err := os.Stat(helperLogPath()); err == nil && fi.Size() > 128<<10 {
		os.Rename(helperLogPath(), helperLogPath()+".old")
	}
	f, err := os.OpenFile(helperLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, time.Now().Format(logTime), text)
}

func lastLines(n int) []string {
	b, _ := os.ReadFile(helperLogPath())
	lines := []string{}
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines[max(0, len(lines)-n):]
}

// whyStopped explains the gap before this start from the log's last line and when Windows started.
func whyStopped(last string, boot time.Time) string {
	if len(last) < len(logTime)+1 {
		return ""
	}
	t, err := time.ParseInLocation(logTime, last[:len(logTime)], time.Local)
	text := last[len(logTime)+1:]
	switch {
	case err != nil || strings.HasPrefix(text, "Stopped") || strings.HasPrefix(text, "Updated"):
		return ""
	case !boot.IsZero() && t.Before(boot):
		return " after Windows restarted"
	}
	return ". Before that it closed without being asked to"
}

// ---- The background copy ----

type helper struct {
	mu      sync.Mutex
	cfg     agentConfig
	exe     string
	amp     *ampClient
	since   time.Time
	quit    chan string // what to say in the log
	page    *http.Server
	pageURL string
	session string
	entry   string // opens the page once
}

func (h *helper) config() agentConfig {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}

func (h *helper) change(fn func(*agentConfig)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.cfg
	fn(&next)
	if err := writeJSON(helperConfigPath(), next); err != nil {
		return err
	}
	h.cfg = next
	return nil
}

func (h *helper) stop(why string) {
	select {
	case h.quit <- why:
	default:
	}
}

type helperHello struct {
	Version string `json:"version"`
	Exe     string `json:"exe"`
}

// local answers the copy of the program that the user opens on the server itself.
func (h *helper) local(rest http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /local/hello", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(helperHello{version, h.exe})
	})
	mux.HandleFunc("POST /local/page", func(w http.ResponseWriter, r *http.Request) {
		u, err := h.openPage()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		json.NewEncoder(w).Encode(u)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/local/") {
			rest.ServeHTTP(w, r)
			return
		}
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() || !bearerOK(r, h.config().Token) {
			http.Error(w, "wrong key", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// runHelper is the background copy itself.
func runHelper() error {
	cfg, err := loadHelper()
	if err != nil {
		note("Couldn't start: %v", err)
		return err
	}
	if cfg.Stopped {
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	for end := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(end); { // right after an update the old copy may still hold the port
		if askHelper(cfg).running {
			return nil // one is enough
		}
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", fmt.Sprintf(":%d", cfg.Port))
	}
	if err != nil {
		note("Couldn't start: port %d is taken by another program", cfg.Port)
		return err
	}
	cleanOld()
	if f, err := os.OpenFile(helperLogPath()+".crash", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		if fi, err := f.Stat(); err == nil && fi.Size() > 128<<10 {
			f.Truncate(0)
		}
		debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close()
	}
	why := ""
	if last := lastLines(1); len(last) == 1 {
		why = whyStopped(last[0], bootTime())
	}
	note("Started version %s%s", version, why)
	h := &helper{cfg: cfg, amp: newAMP(cfg.AMPURL), since: time.Now(), quit: make(chan string, 1)}
	h.exe, _ = os.Executable()
	if cfg.AMPUser != "" {
		if pass, err := unprotect(cfg.AMPPass); err == nil {
			h.amp.setLogin(cfg.AMPUser, string(pass))
		} else {
			note("The saved AMP password can't be read by this Windows account")
		}
	}
	srv := &http.Server{Handler: h.local(agentHandler(cfg.Token, newSource(), h.amp)), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		err := srv.Serve(ln)
		h.stop(fmt.Sprint("Stopped: ", err))
	}()
	go showTray(h)
	why = <-h.quit
	note("%s", why)
	hideTray()
	return nil
}

// ---- Opening the program ----

type helperFound struct {
	running bool
	old     bool // a version from when the helper was a window
	hello   helperHello
}

func localCall(cfg agentConfig, key, method, path string) (*http.Response, error) {
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", cfg.Port, path), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return (&http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
}

func askHelper(cfg agentConfig) (f helperFound) {
	r, err := localCall(cfg, cfg.Token, "GET", "/local/hello")
	if err != nil {
		return
	}
	defer r.Body.Close()
	if r.StatusCode == 200 {
		f.running = json.NewDecoder(r.Body).Decode(&f.hello) == nil && f.hello.Version != ""
		return
	}
	if r.StatusCode != 404 {
		return
	}
	// The window version knows our key but not this question. Anything else would accept any key.
	if wrong, err := localCall(cfg, "wrong", "GET", "/local/hello"); err == nil {
		wrong.Body.Close()
		f.running = wrong.StatusCode == 401
		f.old = f.running
	}
	return
}

// openHelper makes sure the background copy runs and keeps running, then shows its page. Quietly
// means nobody is looking: an update, or a shortcut from before in the Startup folder.
func openHelper(quietly, atSignIn bool) error {
	cfg, err := loadHelper()
	if err != nil {
		return err
	}
	if cfg.Stopped {
		if atSignIn {
			return nil
		}
		cfg.Stopped = false
		if err := writeJSON(helperConfigPath(), cfg); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f := askHelper(cfg)
	replace := f.running && (f.old || newer(version, f.hello.Version))
	if f.running && !replace && f.hello.Exe != "" {
		exe = f.hello.Exe // that copy stays in charge
	}
	keepErr := keepHelper(exe)
	if replace {
		if err := endHelper(cfg.Port); err != nil {
			return err
		}
	}
	if !f.running || replace {
		began, tried := time.Now(), time.Time{}
		for {
			if time.Since(tried) > 4*time.Second { // Task Scheduler ignores this while it still counts the old copy as running
				startHelper(exe)
				tried = time.Now()
			}
			time.Sleep(500 * time.Millisecond)
			if f = askHelper(cfg); f.running && !f.old {
				break
			}
			if time.Since(began) > 25*time.Second {
				msg := "The server helper didn't start."
				if last := lastLines(1); len(last) == 1 && strings.Contains(last[0], "Couldn't start") {
					msg += " " + last[0][strings.Index(last[0], "Couldn't"):] + "."
				}
				return errors.New(msg)
			}
		}
	}
	if keepErr != nil {
		note("Windows didn't let the helper start by itself: %v", keepErr)
	}
	if quietly {
		return nil
	}
	r, err := localCall(cfg, cfg.Token, "POST", "/local/page")
	if err != nil {
		return err
	}
	defer r.Body.Close()
	var u string
	if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&u) != nil {
		return errors.New("The server helper is running, but its page didn't open.")
	}
	return showHelperPage(u)
}

// ---- Its page, only for this server ----

const helperCookie = "cc_helper"

type helperState struct {
	Version    string   `json:"version"`
	Since      int64    `json:"since"`
	Address    string   `json:"address"`
	Key        string   `json:"key"`
	Containers int      `json:"containers"`
	Docker     string   `json:"docker,omitempty"`
	Servers    int      `json:"servers"`
	AMP        string   `json:"amp,omitempty"`
	AMPUser    string   `json:"ampUser,omitempty"`
	Kept       string   `json:"kept"` // task, signin or no
	Exe        string   `json:"exe"`
	Log        []string `json:"log"`
}

func (h *helper) state(ctx context.Context) helperState {
	cfg := h.config()
	host, _ := os.Hostname()
	s := helperState{Version: version, Since: h.since.UnixMilli(), Address: fmt.Sprintf("http://%s:%d", strings.ToLower(host), cfg.Port), Key: cfg.Token,
		AMPUser: cfg.AMPUser, Kept: helperKept(h.exe), Exe: h.exe, Log: lastLines(12)}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if cs, err := listContainers(ctx); err != nil {
		s.Docker = err.Error()
	} else {
		s.Containers = len(cs)
	}
	if cfg.AMPUser == "" {
		s.AMP = "none"
	} else if list, err := h.amp.servers(ctx); err != nil {
		s.AMP = err.Error()
	} else {
		s.Servers = len(list)
	}
	return s
}

// login tries a new AMP login before it takes the place of the saved one.
func (h *helper) login(ctx context.Context, user, pass string) error {
	user = strings.TrimSpace(user)
	if user == "" || pass == "" {
		return errors.New("Enter the username and the password.")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	try := newAMP(h.config().AMPURL)
	try.setLogin(user, pass)
	if _, err := try.servers(ctx); errors.Is(err, errAMPLogin) {
		return errors.New("AMP didn't accept that username and password.")
	} else if err != nil {
		return err
	}
	secret, err := protect([]byte(pass))
	if err != nil {
		return fmt.Errorf("the login works but couldn't be saved: %w", err)
	}
	if err := h.change(func(c *agentConfig) { c.AMPUser, c.AMPPass = user, secret }); err != nil {
		return fmt.Errorf("the login works but couldn't be saved: %w", err)
	}
	h.amp.setLogin(user, pass)
	return nil
}

func (h *helper) stopForNow() error {
	if err := h.change(func(c *agentConfig) { c.Stopped = true }); err != nil {
		return err
	}
	forgetHelper() // if Windows refuses, the task finds it stopped and ends at once
	time.AfterFunc(400*time.Millisecond, func() { h.stop("Stopped by you") })
	return nil
}

func (h *helper) remove() error {
	if err := forgetHelper(); err != nil {
		return fmt.Errorf("Windows didn't let me stop it from starting by itself: %w", err)
	}
	time.AfterFunc(400*time.Millisecond, func() {
		hideTray()
		closeHelperPage()
		debug.SetCrashOutput(nil, debug.CrashOptions{}) // lets go of its file
		for _, f := range []string{helperConfigPath(), helperLogPath(), helperLogPath() + ".old", helperLogPath() + ".crash"} {
			os.Remove(f)
		}
		for range 40 { // Edge lets go of its folder a moment after its window has closed
			if os.RemoveAll(helperWindowDir()) == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		os.Remove(dataDir()) // only when nothing else is in it
		alert("The server helper is gone from this server, with its key and its AMP login.\n\nYou can delete this file now:\n" + h.exe)
		os.Exit(0)
	})
	return nil
}

func helperWindowDir() string { return filepath.Join(dataDir(), "helper-window") }

// openPage returns an address that works once. The page is served on a port of its own that only
// this server can reach.
func (h *helper) openPage() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.page == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		host := ln.Addr().String()
		h.pageURL, h.session = "http://"+host, newToken()
		h.page = &http.Server{Handler: h.pageHandler(host), ReadHeaderTimeout: 5 * time.Second}
		go h.page.Serve(ln)
	}
	h.entry = newToken()
	return h.pageURL + "/open?k=" + url.QueryEscape(h.entry), nil
}

func (h *helper) pageHandler(host string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /open", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		ok := h.entry != "" && subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("k")), []byte(h.entry)) == 1
		if ok {
			h.entry = ""
		}
		h.mu.Unlock()
		if !ok {
			http.Error(w, "Open ServerHelper.exe to see this page.", 401)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: helperCookie, Value: h.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	ui := http.NewServeMux()
	for path, f := range map[string][2]string{"/{$}": {"helper.html", "text/html"}, "/helper.js": {"helper.js", "text/javascript"}, "/icon.png": {"icon.png", "image/png"}} {
		ui.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			b, _ := webFS.ReadFile("web/" + f[0])
			w.Header().Set("Content-Type", f[1])
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			w.Write(b)
		})
	}
	ui.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(h.state(r.Context()))
	})
	post := func(path string, fn func(*http.Request) error) {
		ui.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Origin") != "http://"+host { // browsers always send it on POST, and other sites can't fake it
				http.Error(w, "wrong origin", 403)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			if err := fn(r); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			w.Write([]byte("{}"))
		})
	}
	post("/api/amp", func(r *http.Request) error {
		var in struct{ User, Pass string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			return errors.New("couldn't read that")
		}
		return h.login(r.Context(), in.User, in.Pass)
	})
	post("/api/stop", func(*http.Request) error { return h.stopForNow() })
	post("/api/remove", func(*http.Request) error { return h.remove() })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(helperCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(h.session)) != 1 {
			http.Error(w, "Open ServerHelper.exe to see this page.", 401)
			return
		}
		ui.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host { // a website whose name was pointed at this server
			http.Error(w, "wrong address", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
