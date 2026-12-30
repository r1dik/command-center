package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Claude's website and phone app can use this dashboard when the user turns that on in Settings.
//
//   - It's a door of its own: another port with only the sign-in and the tools on it, never the dashboard.
//   - Signing in takes a code that only this PC's Settings page shows, for ten minutes, and that works
//     once. There's no password to steal, and with no code on the screen nobody can sign in.
//   - Claude gets keys that stop working after an hour and are renewed. Only their fingerprints are saved.
//   - Apart from the sign-in page, it only answers Anthropic's own addresses.
//
// Nothing over MCP can turn it on, read the code or see the connections.

const (
	claudeCallback = "https://claude.ai/api/mcp/auth_callback" // where a sign-in may end; nowhere else
	pairTime       = 10 * time.Minute
	pairTries      = 10
	codeTime       = 2 * time.Minute // from the sign-in page to Claude collecting its keys
	accessTime     = time.Hour
	idleTime       = 60 * 24 * time.Hour // a connection nobody uses for this long ends
	graceTime      = 2 * time.Minute     // for a renewal whose answer got lost
	maxLinks       = 5
)

// Where Anthropic's requests to connectors come from, as published on
// https://platform.claude.com/docs/en/api/ip-addresses (looked up December 30, 2026).
var anthropic = []netip.Prefix{netip.MustParsePrefix("160.79.104.0/21"), netip.MustParsePrefix("153.61.208.0/20")}

// remoteTools are the tools Claude has over the internet. A tool that isn't listed stays on this PC.
var remoteTools = map[string]bool{
	"get_status": true, "get_history": true, "list_panels": true, "set_panel": true, "remove_panel": true, "undo": true,
	"set_tile": true, "set_accent": true, "set_background": true, "set_always_muted": true, "set_game_colors": true,
	"set_service": true, "remove_service": true, "set_game": true, "remove_game": true, "set_game_mode": true, "set_game_pages": true,
	"get_osrs": true, "set_osrs": true,
}

const remoteNote = " You reach it over the internet. Game servers show in get_status, but creating, changing or starting them only works with Claude on the PC itself."

type savedKey struct {
	Hash  string    `json:"hash"`
	Until time.Time `json:"until"`
	// For renewing. A key that was renewed is kept for a while, to notice if a copy of it turns up.
	Spent time.Time `json:"spent,omitzero"`
	Next  string    `json:"next,omitempty"` // the key it was renewed to
	Came  bool      `json:"came,omitempty"` // Claude has this one: what came with it was used
	With  string    `json:"with,omitempty"` // for an hour key: the renewing key it came with
}

// link is one connected Claude account.
type link struct {
	ID      string     `json:"id"`
	Made    time.Time  `json:"made"`
	Used    time.Time  `json:"used,omitzero"`
	Tool    string     `json:"tool,omitempty"` // the latest one
	Access  []savedKey `json:"access"`
	Refresh []savedKey `json:"refresh"`
}

type remoteSaved struct {
	On     bool   `json:"on"`
	Host   string `json:"host,omitempty"`
	Port   int    `json:"port,omitempty"`
	Target string `json:"target,omitempty"`
	Links  []link `json:"links,omitempty"`
}

type signIn struct { // waits for Claude to collect its keys
	client, challenge string
	until             time.Time
	link              string // set once collected
}

type remoteDoor struct {
	doing sync.Mutex // one change at a time

	mu     sync.Mutex
	saved  remoteSaved
	state  string // off, opening, on
	note   string
	help   string // a page that helps with note
	srv    *http.Server
	code   string // shown in Settings
	codeBy time.Time
	tries  int
	codes  map[string]*signIn
	check  string    // a path only the test from outside asks for
	kept   time.Time // when Used was last written to disk
}

func remotePath() string { return filepath.Join(dataDir(), "remote.json") }

func newRemote() *remoteDoor {
	d := &remoteDoor{state: "off", codes: map[string]*signIn{}}
	if err := readJSON(remotePath(), &d.saved); err != nil && !errors.Is(err, os.ErrNotExist) {
		d.saved = remoteSaved{} // unreadable: stay closed
	}
	return d
}

func fingerprint(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func newKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

const codeLetters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // none that look alike

func newCode() string {
	b := make([]byte, 8)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeLetters))))
		if err != nil {
			panic(err)
		}
		b[i] = codeLetters[n.Int64()]
	}
	return string(b)
}

func (d *remoteDoor) base() string { // with d.mu held
	if d.saved.Port == 443 {
		return "https://" + d.saved.Host
	}
	return fmt.Sprintf("https://%s:%d", d.saved.Host, d.saved.Port)
}

func (d *remoteDoor) save() error { return writeJSON(remotePath(), d.saved) } // with d.mu held

// ---- turning it on and off ----

func (a *App) remoteOn(ctx context.Context) error {
	if a.demo {
		return errors.New("the demo stays on this PC")
	}
	d := a.remote
	if !d.doing.TryLock() {
		return errors.New("still working on it")
	}
	defer d.doing.Unlock()
	host, port, err := a.remoteOpen(ctx)
	if err != nil {
		a.remoteShut()
		return err
	}
	check := newKey()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state, d.note, d.help, d.check = "opening", "", "", check
	go a.remoteCheck(d.srv, host, port, check)
	return nil
}

// remoteOpen starts listening on this PC first, so Tailscale never points at an empty port.
func (a *App) remoteOpen(ctx context.Context) (string, int, error) {
	d := a.remote
	host, err := tailscaleHost(ctx)
	if err != nil {
		return "", 0, err
	}
	d.mu.Lock()
	old, running := d.saved, d.srv != nil
	d.mu.Unlock()
	target := old.Target
	if !running {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", a.config().Port+3))
		if err != nil { // taken: any free one will do
			if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				return "", 0, err
			}
		}
		target = "http://" + ln.Addr().String()
		srv := &http.Server{Handler: a.remoteHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
		d.mu.Lock()
		d.srv = srv
		d.mu.Unlock()
		go srv.Serve(ln)
	}
	port, err := funnelOn(ctx, host, old.Port, old.Target, target)
	if err != nil {
		return "", 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saved.On, d.saved.Host, d.saved.Port, d.saved.Target = true, host, port, target
	return host, port, d.save()
}

// remoteShut closes this PC's side at once, whatever Tailscale does afterwards.
func (a *App) remoteShut() {
	d := a.remote
	d.mu.Lock()
	srv := d.srv
	d.srv, d.state, d.code, d.codes = nil, "off", "", map[string]*signIn{}
	d.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

func (a *App) remoteOff(ctx context.Context) error {
	d := a.remote
	a.remoteShut()
	d.doing.Lock()
	defer d.doing.Unlock()
	a.remoteShut() // again, in case it was just being turned on
	d.mu.Lock()
	d.saved.On, d.note, d.help = false, "", ""
	s, err := d.saved, d.save()
	d.mu.Unlock()
	if s.Host == "" {
		return err
	}
	if e := funnelOff(ctx, s.Host, s.Port, s.Target); e != nil {
		return fmt.Errorf("It's off, and nobody can get in. One thing is left over: %w", e)
	}
	return err
}

// remoteLoop opens the door again when Command Center starts with it turned on. Tailscale may still be
// starting then.
func (a *App) remoteLoop() {
	d := a.remote
	for wait := remoteRetry; ; wait = min(wait*2, 5*time.Minute) {
		d.mu.Lock()
		on, up := d.saved.On, d.srv != nil && d.state == "on"
		d.mu.Unlock()
		if !on || up {
			return
		}
		d.doing.Lock()
		d.mu.Lock()
		on = d.saved.On
		d.mu.Unlock()
		if !on {
			d.doing.Unlock()
			return
		}
		_, _, err := a.remoteOpen(context.Background())
		if err != nil {
			a.remoteShut()
		}
		d.mu.Lock()
		if err == nil {
			d.state, d.note, d.help = "on", "", ""
		} else {
			d.note, d.help = err.Error(), ""
			var te *tailscaleError
			if errors.As(err, &te) {
				d.help = te.link
			}
		}
		d.mu.Unlock()
		d.doing.Unlock()
		if err == nil {
			return
		}
		select {
		case <-a.quit:
			return
		case <-time.After(wait):
		}
	}
}

// remoteQuit closes the public address while Command Center isn't running. After an update the new
// copy takes over at once, so then it stays.
func (a *App) remoteQuit(updating bool) {
	a.remoteShut()
	d := a.remote
	d.mu.Lock()
	s := d.saved
	d.mu.Unlock()
	if s.On && !updating && !a.demo {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		funnelOff(ctx, s.Host, s.Port, s.Target)
	}
}

var publicDNS = "1.1.1.1:53" // tests change this

// lookupOutside is the address the rest of the internet has for a name. The second answer is true if
// this network doesn't let us ask: then a router may be answering in place of the public list.
func lookupOutside(ctx context.Context, host string) (string, bool) {
	dns := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "udp", publicDNS)
	}}
	ips, err := dns.LookupNetIP(ctx, "ip4", host+".")
	if err != nil || len(ips) == 0 {
		var none *net.DNSError
		return "", !errors.As(err, &none) || !none.IsNotFound
	}
	ip := ips[0].Unmap().String()
	if privateClient(net.JoinHostPort(ip, "0")) {
		return "", true
	}
	return ip, false
}

// remoteCheck asks for the new address the way Claude will, from outside the user's own network. The
// first time, Tailscale needs a while for the name and the certificate, and Claude won't wait that long.
func (a *App) remoteCheck(srv *http.Server, host string, port int, check string) {
	d := a.remote
	// The second answer is true if this network can't tell how the address looks from outside.
	try := func(outside bool) (ok, unsure bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		tr := &http.Transport{TLSClientConfig: &tls.Config{ServerName: host}, DisableKeepAlives: true}
		if outside {
			ip, unsure := lookupOutside(ctx, host)
			if ip == "" {
				return false, unsure
			}
			to := net.JoinHostPort(ip, fmt.Sprint(port))
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", to)
			}
		}
		at := fmt.Sprintf("https://%s:%d", host, port)
		if port == 443 {
			at = "https://" + host
		}
		req, err := http.NewRequestWithContext(ctx, "GET", at+"/check/"+check, nil)
		if err != nil {
			return false, false
		}
		r, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			return false, false
		}
		r.Body.Close()
		return r.StatusCode == http.StatusNoContent, false
	}
	ok := false
	for start := time.Now(); ; {
		var unsure bool
		if ok, unsure = try(true); ok {
			break
		}
		if time.Since(start) > checkFor {
			break
		}
		// The short way round also has Tailscale fetch the certificate.
		if near, _ := try(false); near && unsure && time.Since(start) > checkFor/5 {
			break
		}
		select {
		case <-a.quit:
			return
		case <-time.After(checkEvery):
		}
		d.mu.Lock()
		gone := d.srv != srv || d.check != check
		d.mu.Unlock()
		if gone {
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.srv != srv || d.check != check || d.state != "opening" {
		return
	}
	d.state, d.check = "on", ""
	if !ok {
		d.note = unchecked
	}
	if len(d.saved.Links) == 0 {
		d.pair()
	}
}

var checkFor, checkEvery, remoteRetry = 5 * time.Minute, 8 * time.Second, 5 * time.Second // tests don't wait

const unchecked = "I couldn't check the address from outside, so Claude may not reach it yet. If it can't, wait ten minutes and try again."

func (d *remoteDoor) pair() { // with d.mu held
	d.code, d.codeBy, d.tries = newCode(), time.Now().Add(pairTime), pairTries
}

func (a *App) remotePair() error {
	d := a.remote
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	if d.srv == nil {
		return errors.New("turn it on first")
	}
	if len(d.saved.Links) >= maxLinks {
		return errors.New("disconnect one first")
	}
	d.pair()
	return nil
}

func (a *App) remoteUnlink(id string) error {
	d := a.remote
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.unlink(id) {
		return errors.New("that connection is already gone")
	}
	return d.save()
}

func (d *remoteDoor) unlink(id string) bool { // with d.mu held
	for i, l := range d.saved.Links {
		if l.ID == id {
			d.saved.Links = append(append([]link(nil), d.saved.Links[:i]...), d.saved.Links[i+1:]...)
			return true
		}
	}
	return false
}

// expire forgets what has run out. With d.mu held.
func (d *remoteDoor) expire() {
	now := time.Now()
	if d.code != "" && now.After(d.codeBy) {
		d.code = ""
	}
	for k, c := range d.codes {
		if now.After(c.until) {
			delete(d.codes, k)
		}
	}
	keep := []link{}
	for _, l := range d.saved.Links {
		live := func(ks []savedKey) []savedKey {
			out := []savedKey{}
			for _, k := range ks {
				if now.Before(k.Until) {
					out = append(out, k)
				}
			}
			return out
		}
		l.Access, l.Refresh = live(l.Access), live(l.Refresh)
		if len(l.Access)+len(l.Refresh) > 0 {
			keep = append(keep, l)
		}
	}
	d.saved.Links = keep
}

type remoteView struct {
	State  string     `json:"state"`
	On     bool       `json:"on"` // wanted, also while Tailscale isn't there
	URL    string     `json:"url,omitempty"`
	Note   string     `json:"note,omitempty"`
	Help   string     `json:"help,omitempty"`
	Code   string     `json:"code,omitempty"`
	CodeBy int64      `json:"codeBy,omitempty"`
	Links  []linkView `json:"links"`
}

type linkView struct {
	ID   string `json:"id"`
	Made int64  `json:"made"`
	Used int64  `json:"used,omitempty"`
	Tool string `json:"tool,omitempty"`
}

func (a *App) remoteView() remoteView {
	d := a.remote
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	v := remoteView{State: d.state, On: d.saved.On, Note: d.note, Help: d.help, Links: []linkView{}}
	if d.srv != nil && d.state != "off" {
		v.URL = d.base() + "/mcp"
	}
	if d.code != "" {
		v.Code, v.CodeBy = d.code[:4]+"-"+d.code[4:], d.codeBy.UnixMilli()
	}
	for _, l := range d.saved.Links {
		lv := linkView{ID: l.ID, Made: l.Made.UnixMilli(), Tool: l.Tool}
		if !l.Used.IsZero() {
			lv.Used = l.Used.UnixMilli()
		}
		v.Links = append(v.Links, lv)
	}
	return v
}

func (a *App) remoteRoutes(ui *http.ServeMux, post func(string, func(*http.Request) (any, error))) {
	ui.HandleFunc("GET /api/remote", func(w http.ResponseWriter, r *http.Request) { sendJSON(w, 200, a.remoteView()) })
	post("/api/remote/{do}", func(r *http.Request) (any, error) {
		var in struct{ ID string }
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			return nil, errors.New("couldn't read that")
		}
		var err error
		switch r.PathValue("do") {
		case "on":
			err = a.remoteOn(r.Context())
			var te *tailscaleError
			if errors.As(err, &te) { // not a failure of the page: it says what to do
				v := a.remoteView()
				v.Note, v.Help = te.msg, te.link
				return v, nil
			}
		case "off":
			err = a.remoteOff(r.Context())
		case "pair":
			err = a.remotePair()
		case "disconnect":
			err = a.remoteUnlink(in.ID)
		default:
			err = errors.New("unknown request")
		}
		return a.remoteView(), err
	})
}

func sendJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// ---- what the internet sees ----

// remoteFrom is the address a request came from. Tailscale sets this header itself and throws away
// whatever the sender put there.
func remoteFrom(r *http.Request) netip.Addr {
	v := r.Header.Values("X-Forwarded-For")
	if len(v) != 1 {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(v[0]))
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func fromAnthropic(r *http.Request) bool {
	ip := remoteFrom(r)
	for _, p := range anthropic {
		if ip.IsValid() && p.Contains(ip) {
			return true
		}
	}
	return false
}

func (a *App) remoteHandler() http.Handler {
	d := a.remote
	mux, claude := http.NewServeMux(), http.NewServeMux()
	resource := func(w http.ResponseWriter, r *http.Request) {
		b := d.address()
		sendJSON(w, 200, obj{"resource": b + "/mcp", "authorization_servers": []string{b}, "bearer_methods_supported": []string{"header"}, "resource_name": "Command Center"})
	}
	claude.HandleFunc("GET /.well-known/oauth-protected-resource", resource)
	claude.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", resource)
	claude.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		b := d.address()
		sendJSON(w, 200, obj{"issuer": b, "authorization_endpoint": b + "/authorize", "token_endpoint": b + "/token", "registration_endpoint": b + "/register", "revocation_endpoint": b + "/revoke",
			"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"}, "revocation_endpoint_auth_methods_supported": []string{"none"},
			"client_id_metadata_document_supported": true, "authorization_response_iss_parameter_supported": true})
	})
	claude.HandleFunc("POST /register", d.register)
	claude.HandleFunc("POST /token", d.token)
	claude.HandleFunc("POST /revoke", d.revoke)
	claude.HandleFunc("/mcp", a.remoteMCP)
	mux.HandleFunc("GET /authorize", d.authorize)
	mux.HandleFunc("POST /authorize", d.authorize)
	mux.HandleFunc("GET /check/{key}", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		ok := d.check != "" && subtle.ConstantTimeCompare([]byte(d.check), []byte(r.PathValue("key"))) == 1
		d.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// Strangers and Claude queue separately, so a flood on the sign-in page can't lock Claude out.
	strangers, known := make(chan struct{}, 6), make(chan struct{}, 12)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !fromAnthropic(r) {
			d.turnedAway(r)
			http.Error(w, "forbidden", 403)
			return
		}
		claude.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if "https://"+strings.ToLower(strings.TrimSuffix(r.Host, ":443")) != d.address() {
			http.Error(w, "forbidden", 403)
			return
		}
		q := strangers
		if fromAnthropic(r) {
			q = known
		}
		select {
		case q <- struct{}{}:
			defer func() { <-q }()
		default:
			http.Error(w, "busy", 503)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		mux.ServeHTTP(w, r)
	})
}

const notListed = "Something with Claude's name or key came from an address that isn't on Anthropic's list, so it was refused. If Claude can't connect, Command Center may need an update."

// turnedAway tells Settings if it may have been Claude that was refused, in case Anthropic starts using
// other addresses. Everyone else who looks around isn't worth a word.
func (d *remoteDoor) turnedAway(r *http.Request) {
	known := d.admit(r) != ""
	d.mu.Lock()
	defer d.mu.Unlock()
	if known || d.code != "" && strings.Contains(strings.ToLower(r.UserAgent()), "claude") {
		d.note = notListed
	}
}

func (d *remoteDoor) address() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.base()
}

// ---- signing in (OAuth 2.1, as Claude's connectors expect it) ----

const registeredClient = "claude"

// Claude names itself by a page of its own or registers first. Either way a sign-in can only end at
// Claude's own address, so there's nothing to keep about who registered.
func clientOK(id string) bool {
	return id == registeredClient || strings.HasPrefix(id, "https://claude.ai/") && len(id) < 300 && !hasControl(id)
}

func oauthError(w http.ResponseWriter, code, why string) {
	sendJSON(w, 400, obj{"error": code, "error_description": why})
}

func (d *remoteDoor) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		oauthError(w, "invalid_client_metadata", "unreadable")
		return
	}
	for _, u := range in.RedirectURIs {
		if u == claudeCallback {
			sendJSON(w, 201, obj{"client_id": registeredClient, "client_id_issued_at": time.Now().Unix(), "client_name": "Claude", "redirect_uris": []string{claudeCallback},
				"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"})
			return
		}
	}
	oauthError(w, "invalid_redirect_uri", "only Claude can connect")
}

var challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`) // a SHA-256 in base64url

func (d *remoteDoor) resourceOK(s string) bool {
	return s == "" || strings.TrimSuffix(s, "/") == d.address()+"/mcp" || strings.TrimSuffix(s, "/") == d.address()
}

const signInPage = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Command Center</title><style>
:root{color-scheme:dark}*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:20px;background:#0e1012;color:#efefef;font:17px/1.45 Bahnschrift,"Segoe UI",system-ui,sans-serif}
main{width:min(430px,100%%);background:#15181b;border:1px solid #2a2f33;border-radius:8px;padding:26px 28px}h1{font-weight:400;font-size:24px;margin:0 0 10px}p{margin:0 0 16px;color:#b3babf}
label{display:block;margin-bottom:6px}input{width:100%%;font:26px/1.2 Consolas,ui-monospace,monospace;letter-spacing:.12em;text-transform:uppercase;padding:10px 12px;background:#0e1012;color:#efefef;border:1px solid #3a4146;border-radius:4px}
button{margin-top:16px;width:100%%;font:inherit;padding:11px;border:0;border-radius:4px;background:#1f6fc4;color:#fff;cursor:pointer}:focus-visible{outline:2px solid #6db3f5;outline-offset:2px}.bad{color:#ff8f8f;margin:10px 0 0}
</style><main><h1>%s</h1>%s</main></html>`

func page(w http.ResponseWriter, status int, title, body string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// No form-action: browsers would hold it against wherever Claude goes on to after the sign-in.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	fmt.Fprintf(w, signInPage, html.EscapeString(title), body)
}

func (d *remoteDoor) authorize(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		page(w, 400, "That didn't arrive in one piece", "<p>Go back to Claude and press Connect again.</p>")
		return
	}
	q := r.Form
	client, state := q.Get("client_id"), q.Get("state")
	if q.Get("response_type") != "code" || !clientOK(client) || q.Get("redirect_uri") != claudeCallback || q.Get("code_challenge_method") != "S256" ||
		!challengeRe.MatchString(q.Get("code_challenge")) || !d.resourceOK(q.Get("resource")) || len(state) > 4000 {
		page(w, 400, "This isn't a sign-in from Claude", "<p>Add Command Center in Claude, under Customize, Connectors, and press Connect there.</p>")
		return
	}
	bad := ""
	if r.Method == "POST" {
		if o := r.Header.Get("Origin"); o != "" && o != d.address() {
			http.Error(w, "wrong origin", 403)
			return
		}
		if code := d.enter(r.PostForm.Get("pin"), client, q.Get("code_challenge")); code != "" {
			to := url.Values{"code": {code}, "iss": {d.address()}}
			if state != "" {
				to.Set("state", state)
			}
			http.Redirect(w, r, claudeCallback+"?"+to.Encode(), http.StatusSeeOther)
			return
		}
		bad = `<p class="bad" role="alert">That code isn't right, or it has run out. Press Add Claude in Command Center for a new one.</p>`
	}
	form := `<p>Claude (claude.ai) will be able to see what's on your dashboard, such as PC and server stats, and change its panels, games and goals. It can't control your game servers, open programs or read your files.</p><form method="post" action="/authorize">`
	for _, k := range []string{"response_type", "client_id", "redirect_uri", "code_challenge", "code_challenge_method", "resource", "state"} {
		if v := q.Get(k); v != "" {
			form += `<input type="hidden" name="` + k + `" value="` + html.EscapeString(v) + `">`
		}
	}
	form += `<label for="pin">Code from Command Center</label><input id="pin" name="pin" autocomplete="off" autocapitalize="characters" spellcheck="false" maxlength="12" required autofocus aria-describedby="where">` + bad +
		`<button>Connect</button></form><p id="where" style="margin:16px 0 0;font-size:15px">It's on your PC, in Command Center under Settings, Claude. Press Add Claude there if you don't see one.</p>`
	status := 200
	if bad != "" {
		status = 403
	}
	page(w, status, "Connect Claude to Command Center?", form)
}

// enter checks a typed code. The right one works once and gives Claude something to swap for its keys.
func (d *remoteDoor) enter(typed, client, challenge string) string {
	typed = strings.Map(func(r rune) rune {
		if strings.ContainsRune(codeLetters, r) {
			return r
		}
		return -1
	}, strings.ToUpper(typed))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	if d.code == "" || d.srv == nil {
		return ""
	}
	if subtle.ConstantTimeCompare([]byte(typed), []byte(d.code)) != 1 {
		if d.tries--; d.tries <= 0 {
			d.code = ""
		}
		return ""
	}
	d.code = ""
	c := newKey()
	d.codes[fingerprint(c)] = &signIn{client: client, challenge: challenge, until: time.Now().Add(codeTime)}
	return c
}

func (d *remoteDoor) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		oauthError(w, "invalid_request", "unreadable")
		return
	}
	f := r.PostForm
	if !d.resourceOK(f.Get("resource")) {
		oauthError(w, "invalid_target", "wrong resource")
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	now := time.Now()
	var l *link
	var old *savedKey
	switch f.Get("grant_type") {
	case "authorization_code":
		c := d.codes[fingerprint(f.Get("code"))]
		if c != nil && c.link != "" { // used twice: someone else may have it
			d.unlink(c.link)
			d.save()
			c = nil
		}
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if c == nil || f.Get("client_id") != c.client || (f.Has("redirect_uri") && f.Get("redirect_uri") != claudeCallback) ||
			subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(c.challenge)) != 1 {
			oauthError(w, "invalid_grant", "sign in again")
			return
		}
		if len(d.saved.Links) >= maxLinks {
			oauthError(w, "invalid_grant", "too many connections")
			return
		}
		c.link = newKey()[:16]
		d.saved.Links = append(d.saved.Links, link{ID: c.link, Made: now})
		l = &d.saved.Links[len(d.saved.Links)-1]
	case "refresh_token":
		var k *savedKey
		l, k = d.find(f.Get("refresh_token"), func(l *link) []savedKey { return l.Refresh })
		if k == nil {
			oauthError(w, "invalid_grant", "sign in again")
			return
		}
		if !k.Spent.IsZero() && now.Sub(k.Spent) > graceTime {
			// An old key came back. Either the answer never reached Claude, because the PC went to
			// sleep just then, or a copy is in use. If the newer key was used, it's a copy.
			if i := slices.IndexFunc(l.Refresh, func(n savedKey) bool { return n.Hash == k.Next }); i < 0 || l.Refresh[i].Came || !l.Refresh[i].Spent.IsZero() {
				d.unlink(l.ID)
				d.save()
				oauthError(w, "invalid_grant", "sign in again")
				return
			}
		}
		if k.Spent.IsZero() {
			k.Spent = now
		}
		old = k
	default:
		oauthError(w, "unsupported_grant_type", "")
		return
	}
	access, refresh := newKey(), newKey()
	if old != nil {
		old.Next = fingerprint(refresh)
	}
	l.Access = append(l.Access, savedKey{Hash: fingerprint(access), Until: now.Add(accessTime), With: fingerprint(refresh)})
	l.Refresh = append(l.Refresh, savedKey{Hash: fingerprint(refresh), Until: now.Add(idleTime)})
	if n := len(l.Access); n > 20 {
		l.Access = l.Access[n-20:]
	}
	if n := len(l.Refresh); n > 50 {
		l.Refresh = l.Refresh[n-50:]
	}
	if err := d.save(); err != nil {
		sendJSON(w, 500, obj{"error": "server_error"})
		return
	}
	sendJSON(w, 200, obj{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTime / time.Second), "refresh_token": refresh})
}

// find looks up a key by its fingerprint. With d.mu held.
func (d *remoteDoor) find(key string, in func(*link) []savedKey) (*link, *savedKey) {
	h := fingerprint(key)
	for i := range d.saved.Links {
		ks := in(&d.saved.Links[i])
		for j := range ks {
			if subtle.ConstantTimeCompare([]byte(ks[j].Hash), []byte(h)) == 1 {
				return &d.saved.Links[i], &ks[j]
			}
		}
	}
	return nil, nil
}

func (d *remoteDoor) revoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	r.ParseForm()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, in := range []func(*link) []savedKey{func(l *link) []savedKey { return l.Refresh }, func(l *link) []savedKey { return l.Access }} {
		if l, _ := d.find(r.PostForm.Get("token"), in); l != nil {
			d.unlink(l.ID)
			d.save()
		}
	}
	w.WriteHeader(200)
}

// admit returns the connection a request belongs to, or "".
func (d *remoteDoor) admit(r *http.Request) string {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || key == "" {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	l, k := d.find(key, func(l *link) []savedKey { return l.Access })
	if l == nil {
		return ""
	}
	for i := range l.Refresh {
		if n := &l.Refresh[i]; n.Hash == k.With && !n.Came {
			n.Came = true
			d.save()
		}
	}
	return l.ID
}

// used notes what a connection did, for Settings. It writes to disk now and then, not for every call.
func (d *remoteDoor) used(id, tool string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.saved.Links {
		if l := &d.saved.Links[i]; l.ID == id {
			if l.Used = time.Now(); tool != "" {
				l.Tool = tool
			}
		}
	}
	if d.note == unchecked || d.note == notListed { // it got here
		d.note = ""
	}
	if time.Since(d.kept) > 10*time.Minute {
		d.kept = time.Now()
		d.save()
	}
}

func (a *App) remoteMCP(w http.ResponseWriter, r *http.Request) {
	d := a.remote
	if o := r.Header.Get("Origin"); o != "" && o != "https://claude.ai" {
		http.Error(w, "wrong origin", 403)
		return
	}
	id := d.admit(r)
	if id == "" {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+d.address()+`/.well-known/oauth-protected-resource/mcp"`)
		sendJSON(w, 401, obj{"error": "invalid_token"})
		return
	}
	a.serveRPC(w, r, func(q rpcReq) rpcResp { return a.remoteAnswer(id, q) })
}

func (a *App) remoteAnswer(id string, q rpcReq) rpcResp {
	tool := ""
	defer func() { a.remote.used(id, tool) }()
	out := rpcResp{JSONRPC: "2.0", ID: q.ID}
	switch q.Method {
	case "tools/list":
		list := []obj{}
		for _, t := range tools() {
			if remoteTools[t["name"].(string)] {
				list = append(list, t)
			}
		}
		out.Result = obj{"tools": list}
		return out
	case "tools/call":
		var p struct {
			Name string `json:"name"`
		}
		json.Unmarshal(q.Params, &p)
		if !remoteTools[p.Name] {
			out.Result = text("That isn't available over the internet, only with Claude on the PC itself.", true)
			return out
		}
		tool = p.Name
	}
	out = a.answer(q)
	if m, ok := out.Result.(obj); ok && q.Method == "initialize" {
		m["instructions"] = instructions + remoteNote
	}
	return out
}
