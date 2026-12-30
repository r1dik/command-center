package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets this program stand in for Tailscale's command when it's started by a test.
func TestMain(m *testing.M) {
	if f := os.Getenv("FAKE_TAILSCALE"); f != "" {
		os.Exit(fakeTailscale(f, os.Args[1:]))
	}
	os.Exit(m.Run())
}

const testHost = "test-pc.tail0000.ts.net"

type fakeState struct {
	Backend, DNS, Deny string
	Serve              obj
}

func fakeTailscale(file string, args []string) int {
	var s fakeState
	readJSON(file, &s)
	line := strings.Join(args, " ")
	if s.Serve == nil {
		s.Serve = obj{}
	}
	part := func(k string) obj {
		if s.Serve[k] == nil {
			s.Serve[k] = obj{}
		}
		return s.Serve[k].(obj)
	}
	switch {
	case line == "status --peers=false --json":
		fmt.Fprintln(os.Stderr, "Warning: something")
		b, _ := json.Marshal(obj{"BackendState": s.Backend, "Self": obj{"DNSName": s.DNS}})
		os.Stdout.Write(b)
		if s.Backend != "Running" {
			return 1
		}
	case line == "funnel status --json":
		b, _ := json.Marshal(s.Serve)
		os.Stdout.Write(b)
	case strings.HasPrefix(line, "funnel --bg --https=") && len(args) == 5 && args[3] == "--set-path=/":
		if s.Deny != "" {
			fmt.Println(s.Deny)
			return 0
		}
		p := strings.TrimPrefix(args[2], "--https=")
		part("TCP")[p] = obj{"HTTPS": true}
		part("Web")[testHost+":"+p] = obj{"Handlers": obj{"/": obj{"Proxy": args[4]}}}
		part("AllowFunnel")[testHost+":"+p] = true
		writeJSON(file, s)
	case strings.HasPrefix(line, "funnel --https=") && strings.HasSuffix(line, " --set-path=/ off"):
		p := strings.TrimPrefix(args[1], "--https=")
		for k, v := range map[string]string{"TCP": p, "Web": testHost + ":" + p, "AllowFunnel": testHost + ":" + p} {
			delete(part(k), v)
		}
		writeJSON(file, s)
	default:
		fmt.Println("unexpected:", line)
		return 2
	}
	return 0
}

// remoteApp is an app with a stand-in for Tailscale. read and write change what that knows.
func remoteApp(t *testing.T) (*App, func() fakeState, func(fakeState)) {
	a, _ := testApp(t)
	a.demo = false
	file := filepath.Join(t.TempDir(), "tailscale.json")
	write := func(s fakeState) { writeJSON(file, s) }
	write(fakeState{Backend: "Running", DNS: testHost + "."})
	t.Setenv("FAKE_TAILSCALE", file)
	oldPath, oldFor, oldEvery, oldDNS, oldRetry := tailscalePath, checkFor, checkEvery, publicDNS, remoteRetry
	tailscalePath = func() string { return os.Args[0] }
	checkFor, checkEvery, publicDNS, remoteRetry = 0, time.Millisecond, "nowhere", 20*time.Millisecond // nothing outside is asked
	t.Cleanup(func() {
		a.remoteShut()
		a.remote.doing.Lock() // nothing left running
		a.remote.doing.Unlock()
		tailscalePath, checkFor, checkEvery, publicDNS, remoteRetry = oldPath, oldFor, oldEvery, oldDNS, oldRetry
	})
	return a, func() (s fakeState) { readJSON(file, &s); return }, write
}

// openDoor skips Tailscale and gives the page the internet sees.
func openDoor(t *testing.T) (*App, *httptest.Server) {
	a, _ := testApp(t)
	d := a.remote
	d.saved = remoteSaved{On: true, Host: testHost, Port: 443}
	d.srv, d.state = &http.Server{}, "on"
	s := httptest.NewServer(a.remoteHandler())
	t.Cleanup(s.Close)
	return a, s
}

const (
	fromClaude   = "160.79.106.7"
	fromStranger = "203.0.113.7"
	verifier     = "a-verifier-that-is-long-enough-to-be-allowed-here"
)

func ask(t *testing.T, s *httptest.Server, from, method, path, body string, h map[string]string) (*http.Response, string) {
	t.Helper()
	r, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
	r.Host = testHost
	if from != "" {
		r.Header.Set("X-Forwarded-For", from)
	}
	if strings.Contains(body, "=") && !strings.HasPrefix(body, "{") {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range h {
		if k == "Host" {
			r.Host = v
		} else {
			r.Header.Set(k, v)
		}
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func signInForm(change ...string) url.Values {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {"https://claude.ai/oauth/some-client"}, "redirect_uri": {claudeCallback}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"}, "state": {`a"><b`}, "resource": {"https://" + testHost + "/mcp"}}
	for i := 0; i+1 < len(change); i += 2 {
		q.Set(change[i], change[i+1])
	}
	return q
}

type keys struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Error   string `json:"error"`
	For     int    `json:"expires_in"`
}

func getKeys(t *testing.T, s *httptest.Server, form url.Values) (int, keys) {
	t.Helper()
	r, b := ask(t, s, fromClaude, "POST", "/token", form.Encode(), nil)
	var k keys
	json.Unmarshal([]byte(b), &k)
	return r.StatusCode, k
}

func codeForm(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}, "client_id": {"https://claude.ai/oauth/some-client"}, "redirect_uri": {claudeCallback}}
}

func renew(k string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {k}}
}

// typeCode signs in on the page and returns what Claude would be given.
func typeCode(t *testing.T, a *App, s *httptest.Server) string {
	t.Helper()
	if err := a.remotePair(); err != nil {
		t.Fatal(err)
	}
	r, _ := ask(t, s, fromStranger, "POST", "/authorize", signInForm("pin", strings.ToLower(a.remoteView().Code)).Encode(), nil)
	u, err := url.Parse(r.Header.Get("Location"))
	if r.StatusCode != 303 || err != nil || !strings.HasPrefix(u.String(), claudeCallback+"?") || u.Query().Get("state") != `a"><b` || u.Query().Get("iss") != "https://"+testHost {
		t.Fatalf("sign-in: %d %v", r.StatusCode, r.Header)
	}
	return u.Query().Get("code")
}

func connect(t *testing.T, a *App, s *httptest.Server) keys {
	t.Helper()
	st, k := getKeys(t, s, codeForm(typeCode(t, a, s)))
	if st != 200 || k.Access == "" || k.Refresh == "" || k.For != 3600 {
		t.Fatalf("keys: %d %+v", st, k)
	}
	return k
}

func call(t *testing.T, s *httptest.Server, key, method string, params any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	r, out := ask(t, s, fromClaude, "POST", "/mcp", string(b), map[string]string{"Authorization": "Bearer " + key})
	return r.StatusCode, out
}

func TestRemoteRefuses(t *testing.T) {
	a, s := openDoor(t)
	k := connect(t, a, s)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	good := map[string]string{"Authorization": "Bearer " + k.Access}
	for _, c := range []struct {
		name, from, method, path, body string
		h                              map[string]string
		want                           int
	}{
		{"no login", fromClaude, "POST", "/mcp", ping, nil, 401},
		{"made-up login", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer nope"}, 401},
		{"empty login", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer "}, 401},
		{"the renewing key", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer " + k.Refresh}, 401},
		{"the PC's own key", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer " + a.cfg.MCPToken}, 401},
		{"the window's key", fromClaude, "POST", "/mcp", ping, map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken}, 401},
		{"login in the address", fromClaude, "POST", "/mcp?access_token=" + k.Access, ping, nil, 401},
		{"right login", fromClaude, "POST", "/mcp", ping, good, 200},
		{"the other range", "153.61.216.1", "POST", "/mcp", ping, good, 200},
		{"right login from elsewhere", fromStranger, "POST", "/mcp", ping, good, 403},
		{"no sender", "", "POST", "/mcp", ping, good, 403},
		{"two senders", fromClaude + ", " + fromStranger, "POST", "/mcp", ping, good, 403},
		{"another website", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer " + k.Access, "Origin": "https://evil.example"}, 403},
		{"other host name", fromClaude, "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer " + k.Access, "Host": "evil.example"}, 403},
		{"reading instead of posting", fromClaude, "GET", "/mcp", "", good, 405},
		{"dashboard", fromClaude, "GET", "/", "", map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken}, 404},
		{"window login", fromClaude, "GET", "/login?k=" + a.cfg.UIToken, "", nil, 404},
		{"settings", fromClaude, "GET", "/api/settings", "", map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken}, 404},
		{"the code", fromClaude, "GET", "/api/remote", "", map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken}, 404},
		{"a stranger looking around", fromStranger, "GET", "/.well-known/oauth-authorization-server", "", nil, 403},
		{"a stranger registering", fromStranger, "POST", "/register", `{}`, nil, 403},
		{"a stranger asking for keys", fromStranger, "POST", "/token", codeForm("x").Encode(), nil, 403},
		{"self-test without its key", fromStranger, "GET", "/check/", "", nil, 403},
		{"self-test with a made-up key", fromStranger, "GET", "/check/x", "", nil, 404},
	} {
		r, b := ask(t, s, c.from, c.method, c.path, c.body, c.h)
		if r.StatusCode != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, r.StatusCode, c.want, b)
		}
		if r.StatusCode == 401 && !strings.Contains(r.Header.Get("WWW-Authenticate"), `resource_metadata="https://`+testHost+`/.well-known/oauth-protected-resource/mcp"`) {
			t.Errorf("%s: Claude isn't told where to sign in: %v", c.name, r.Header)
		}
	}
	if a.remoteView().Note != notListed { // a right key from elsewhere was among them
		t.Error("Settings doesn't tell")
	}
	if call(t, s, k.Access, "ping", nil); a.remoteView().Note != "" {
		t.Error("still told after Claude got through")
	}
	if ask(t, s, fromStranger, "GET", "/mcp", "", nil); a.remoteView().Note != "" {
		t.Error("a passer-by is worth a note")
	}
	// The window's own port keeps its own key.
	if st, _ := do(t, "POST", fmt.Sprintf("http://127.0.0.1:%d/mcp", a.cfg.Port), ping, good); st != 401 {
		t.Error("a key from the internet works on the PC's own address:", st)
	}
}

func TestRemoteSignIn(t *testing.T) {
	a, s := openDoor(t)
	for name, q := range map[string]url.Values{
		"another place to end":   signInForm("redirect_uri", "https://evil.example/cb"),
		"a longer address":       signInForm("redirect_uri", claudeCallback+"/x"),
		"another app":            signInForm("client_id", "https://evil.example/client"),
		"look-alike app":         signInForm("client_id", "https://claude.ai.evil.example/x"),
		"no proof":               signInForm("code_challenge", ""),
		"weak proof":             signInForm("code_challenge_method", "plain"),
		"keys straight away":     signInForm("response_type", "token"),
		"another place's rights": signInForm("resource", "https://evil.example/mcp"),
	} {
		a.remotePair()
		if r, _ := ask(t, s, fromStranger, "GET", "/authorize?"+q.Encode(), "", nil); r.StatusCode != 400 || r.Header.Get("Location") != "" {
			t.Error(name, "opens the page:", r.StatusCode)
		}
		q.Set("pin", a.remoteView().Code)
		if r, _ := ask(t, s, fromStranger, "POST", "/authorize", q.Encode(), nil); r.StatusCode != 400 || r.Header.Get("Location") != "" {
			t.Error(name, "gets in:", r.StatusCode)
		}
	}
	r, page := ask(t, s, fromStranger, "GET", "/authorize?"+signInForm().Encode(), "", nil)
	if r.StatusCode != 200 || strings.Contains(page, `a"><b`) || !strings.Contains(page, "claude.ai") || r.Header.Get("X-Frame-Options") != "DENY" {
		t.Error("the page:", r.StatusCode, r.Header)
	}
	typed := func(pin string) int {
		r, _ := ask(t, s, fromStranger, "POST", "/authorize", signInForm("pin", pin).Encode(), nil)
		return r.StatusCode
	}
	a.remotePair()
	code := a.remoteView().Code
	if len(code) != 9 {
		t.Fatal("code:", code)
	}
	if st := typed(""); st != 403 {
		t.Error("no code:", st)
	}
	if r, _ := ask(t, s, fromStranger, "POST", "/authorize", signInForm("pin", code).Encode(), map[string]string{"Origin": "https://evil.example"}); r.StatusCode != 403 {
		t.Error("typed on another website:", r.StatusCode)
	}
	for range pairTries - 1 {
		typed("AAAA-AAAA")
	}
	if a.remoteView().Code != "" || typed(code) != 403 {
		t.Error("still works after too many wrong tries")
	}
	a.remotePair()
	code = a.remoteView().Code
	a.remote.codeBy = time.Now().Add(-time.Second)
	if typed(code) != 403 {
		t.Error("a code that ran out works")
	}
	if typed("") != 403 {
		t.Error("nothing gets in while no code is up")
	}
	a.remotePair()
	code = a.remoteView().Code
	if typed(code) != 303 || typed(code) != 403 {
		t.Error("a code should work exactly once")
	}

	// registering first, as some of Claude's apps do
	if r, b := ask(t, s, fromClaude, "POST", "/register", `{"redirect_uris":["`+claudeCallback+`"]}`, nil); r.StatusCode != 201 || !strings.Contains(b, `"client_id":"claude"`) {
		t.Error("register:", r.StatusCode, b)
	}
	if r, _ := ask(t, s, fromClaude, "POST", "/register", `{"redirect_uris":["https://evil.example/cb"]}`, nil); r.StatusCode != 400 {
		t.Error("anyone can register:", r.StatusCode)
	}
	var meta struct {
		Resource string
		Servers  []string `json:"authorization_servers"`
	}
	_, b := ask(t, s, fromClaude, "GET", "/.well-known/oauth-protected-resource/mcp", "", nil)
	if json.Unmarshal([]byte(b), &meta); meta.Resource != "https://"+testHost+"/mcp" || len(meta.Servers) != 1 || meta.Servers[0] != "https://"+testHost {
		t.Error("metadata:", b)
	}
}

func TestRemoteKeys(t *testing.T) {
	a, s := openDoor(t)
	d := a.remote
	c := typeCode(t, a, s)
	for name, f := range map[string]url.Values{"another proof": codeForm(c), "another app": codeForm(c), "a made-up code": codeForm("x"), "another end": codeForm(c)} {
		switch name {
		case "another proof":
			f.Set("code_verifier", "wrong")
		case "another app":
			f.Set("client_id", "claude")
		case "another end":
			f.Set("redirect_uri", "https://evil.example/cb")
		}
		if st, k := getKeys(t, s, f); st != 400 || k.Error != "invalid_grant" || k.Access != "" {
			t.Error(name, st, k)
		}
	}
	st, k := getKeys(t, s, codeForm(c))
	if st != 200 {
		t.Fatal(st, k)
	}
	works := func(key string) bool { st, _ := call(t, s, key, "ping", nil); return st == 200 }
	if !works(k.Access) {
		t.Fatal("the key doesn't work")
	}
	if b, _ := os.ReadFile(remotePath()); strings.Contains(string(b), k.Access) || strings.Contains(string(b), k.Refresh) || !strings.Contains(string(b), fingerprint(k.Refresh)) {
		t.Error("the file should have fingerprints only")
	}
	if st, _ := getKeys(t, s, codeForm(c)); st != 400 || works(k.Access) {
		t.Error("a sign-in used twice should end the connection:", st)
	}

	// a restart keeps it, and an hour ends the first key but not the connection
	k = connect(t, a, s)
	d.saved = newRemote().saved
	if !works(k.Access) {
		t.Error("gone after a restart")
	}
	d.saved.Links[0].Access[0].Until = time.Now().Add(-time.Second)
	if works(k.Access) {
		t.Error("an old key still works")
	}
	st, k2 := getKeys(t, s, renew(k.Refresh))
	if st != 200 || !works(k2.Access) {
		t.Fatal("can't renew:", st, k2)
	}
	st, k3 := getKeys(t, s, renew(k.Refresh)) // the first answer got lost
	if st != 200 || !works(k3.Access) {
		t.Error("asking again right away should work:", st)
	}
	d.saved.Links[0].Refresh[0].Spent = time.Now().Add(-time.Hour)
	if st, e := getKeys(t, s, renew(k.Refresh)); st != 400 || e.Error != "invalid_grant" || works(k3.Access) || works(k2.Access) || len(d.saved.Links) != 0 {
		t.Error("a copied key should end the connection:", st, e)
	}

	// the PC went to sleep before the answer left: the new key was never used, so the old one may ask again
	k = connect(t, a, s)
	getKeys(t, s, renew(k.Refresh))
	d.saved.Links[0].Refresh[0].Spent = time.Now().Add(-time.Hour)
	if st, k2 = getKeys(t, s, renew(k.Refresh)); st != 200 || !works(k2.Access) {
		t.Error("a lost answer locks Claude out:", st)
	}

	// unused for too long
	for i := range d.saved.Links[0].Refresh {
		d.saved.Links[0].Refresh[i].Until = time.Now().Add(-time.Second)
	}
	if st, _ := getKeys(t, s, renew(k2.Refresh)); st != 400 {
		t.Error("an abandoned connection can be renewed:", st)
	}
	d.saved.Links = nil

	// disconnecting, from either side
	k = connect(t, a, s)
	other := connect(t, a, s)
	v := a.remoteView()
	if len(v.Links) != 2 || a.remoteUnlink(v.Links[0].ID) != nil {
		t.Fatal(v)
	}
	if st, _ := getKeys(t, s, renew(k.Refresh)); st != 400 || works(k.Access) || !works(other.Access) {
		t.Error("disconnect should end that one only")
	}
	if ask(t, s, fromClaude, "POST", "/revoke", url.Values{"token": {other.Refresh}}.Encode(), nil); works(other.Access) || len(a.remoteView().Links) != 0 {
		t.Error("Claude can't disconnect itself")
	}
	if st, _ := getKeys(t, s, url.Values{"grant_type": {"client_credentials"}}); st != 400 {
		t.Error("keys without a sign-in:", st)
	}
	for range maxLinks {
		connect(t, a, s)
	}
	if a.remotePair() == nil {
		t.Error("no limit on connections")
	}
	d.saved.Links[0].Refresh = make([]savedKey, 60)
	for i := range d.saved.Links[0].Refresh {
		d.saved.Links[0].Refresh[i] = savedKey{Hash: fingerprint(fmt.Sprint(i)), Until: time.Now().Add(time.Hour)}
	}
	if getKeys(t, s, renew("59")); len(d.saved.Links[0].Refresh) != 50 {
		t.Error("old keys pile up:", len(d.saved.Links[0].Refresh))
	}
}

func TestRemoteTools(t *testing.T) {
	a, s := openDoor(t)
	k := connect(t, a, s)
	onlyHere := map[string]bool{"list_server_types": true, "create_server": true, "get_server_settings": true, "set_server_setting": true, "install_server": true, "start_server": true}
	_, list := call(t, s, k.Access, "tools/list", nil)
	n := 0
	for _, tl := range tools() {
		name := tl["name"].(string)
		if remoteTools[name] == onlyHere[name] {
			t.Errorf("decide whether %s works over the internet", name)
		}
		if strings.Contains(list, `"name":"`+name+`"`) != remoteTools[name] {
			t.Error(name, "is in the wrong list")
		}
		n++
	}
	if n != len(remoteTools)+len(onlyHere) {
		t.Error("a tool in the lists is gone")
	}
	for name := range onlyHere {
		if _, b := call(t, s, k.Access, "tools/call", obj{"name": name, "arguments": obj{"id": "1"}}); !strings.Contains(b, "only with Claude on the PC") {
			t.Error(name, "got through:", b)
		}
	}
	if _, b := call(t, s, k.Access, "tools/call", json.RawMessage(`{"name":"get_status","Name":"start_server","arguments":{"id":"1"}}`)); !strings.Contains(b, "only with Claude on the PC") {
		t.Error("a second name gets through:", b)
	}
	if _, b := call(t, s, k.Access, "initialize", obj{"protocolVersion": "2025-11-25"}); !strings.Contains(b, "over the internet") {
		t.Error("initialize:", b)
	}
	if st, b := call(t, s, k.Access, "tools/call", obj{"name": "set_osrs", "arguments": obj{"account": "Some Name", "goals": []obj{{"id": "a", "title": "A goal"}}}}); st != 200 || !strings.Contains(b, "now has 1 goals") {
		t.Error("goals:", st, b)
	}
	if _, b := call(t, s, k.Access, "tools/call", obj{"name": "set_panel", "arguments": obj{"id": "hello", "type": "note", "text": "hi"}}); !strings.Contains(b, `"isError":false`) || indexPanel(a.config().Panels, "hello") < 0 {
		t.Error("panel:", b)
	}
	// Nothing Claude can read shows the code, the address or the connection.
	a.remotePair()
	a.tick(map[string]float64{}, "", false, time.Second)
	code := a.remote.code
	for _, name := range []string{"get_status", "list_panels"} {
		if _, b := call(t, s, k.Access, "tools/call", obj{"name": name}); strings.Contains(b, code) || strings.Contains(b, testHost) || strings.Contains(b, "remote") {
			t.Error(name, "shows it:", b)
		}
	}
	if v := a.remoteView(); v.Links[0].Tool != "list_panels" || v.Links[0].Used == 0 {
		t.Error("Settings doesn't show the use:", v.Links)
	}
}

func TestRemoteSwitch(t *testing.T) {
	a, read, write := remoteApp(t)
	d := a.remote
	soon := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never happened:", what)
			}
		}
	}
	answers := func() bool {
		d.mu.Lock()
		to := d.saved.Target
		d.mu.Unlock()
		r, err := http.Get(to + "/authorize")
		if err == nil {
			r.Body.Close()
		}
		return err == nil
	}
	go a.remoteLoop()
	if v := a.remoteView(); v.On || v.State != "off" || v.URL != "" || len(read().Serve) != 0 {
		t.Fatal("it should start off:", v)
	}
	if a.remotePair() == nil {
		t.Error("a code while it's off")
	}

	// problems the user can solve
	var te *tailscaleError
	for name, c := range map[string]struct{ s, says string }{"signed out": {"NeedsLogin", "signed in"}, "off": {"Stopped", "is off"}} {
		write(fakeState{Backend: c.s, DNS: testHost + "."})
		if err := a.remoteOn(context.Background()); !errors.As(err, &te) || !strings.Contains(te.msg, c.says) || a.remoteView().On {
			t.Error(name, err)
		}
	}
	write(fakeState{Backend: "Running", DNS: testHost + ".", Deny: "Funnel is not enabled on your tailnet.\nTo enable, visit:\n\n         https://login.tailscale.com/f/funnel?node=abc\n\nhttps://evil.example/"})
	if err := a.remoteOn(context.Background()); !errors.As(err, &te) || te.link != "https://login.tailscale.com/f/funnel?node=abc" || a.remoteView().State != "off" {
		t.Error("asks for permission:", err)
	}
	tailscalePath = func() string { return "" }
	if err := a.remoteOn(context.Background()); !errors.As(err, &te) || !strings.Contains(te.msg, "isn't installed") {
		t.Error("not installed:", err)
	}
	tailscalePath = func() string { return os.Args[0] }

	// someone else's page on 443 is left alone
	theirs := obj{"TCP": obj{"443": obj{"HTTPS": true}}, "Web": obj{testHost + ":443": obj{"Handlers": obj{"/other": obj{"Proxy": "http://127.0.0.1:9"}}}}, "AllowFunnel": obj{testHost + ":443": true}}
	write(fakeState{Backend: "Running", DNS: testHost + ".", Serve: theirs})
	if err := a.remoteOn(context.Background()); err != nil {
		t.Fatal(err)
	}
	soon("on", func() bool { return a.remoteView().State == "on" })
	v := a.remoteView()
	if v.URL != "https://"+testHost+":8443/mcp" || v.Code == "" || !answers() || read().Serve["Web"].(obj)[testHost+":8443"] == nil {
		t.Error("on:", v, read())
	}
	if err := a.remoteOff(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := a.remoteView(); v.On || v.State != "off" || v.Code != "" || v.URL != "" || answers() {
		t.Error("off:", v)
	}
	if got, want := pretty(read().Serve), pretty(theirs); got != want {
		t.Errorf("their page changed:\n%s\nwant\n%s", got, want)
	}

	// a connection survives off and on, and a restart opens the door again at the same address
	write(fakeState{Backend: "Running", DNS: testHost + "."})
	d.saved.Port = 0
	a.remoteOn(context.Background())
	soon("on again", func() bool { return a.remoteView().State == "on" })
	if v := a.remoteView(); v.URL != "https://"+testHost+"/mcp" {
		t.Error("address:", v.URL)
	}
	d.saved.Links = []link{{ID: "x", Refresh: []savedKey{{Hash: "h", Until: time.Now().Add(time.Hour)}}}}
	d.save()
	a.remoteQuit(false)
	if answers() || len(read().Serve["Web"].(obj)) != 0 {
		t.Error("still open after quitting")
	}
	write(fakeState{Backend: "Stopped", DNS: testHost + "."})
	b := newApp(a.cfg, false)
	go b.remoteLoop()
	soon("says why it's waiting", func() bool {
		v := b.remoteView()
		return v.On && v.State == "off" && strings.Contains(v.Note, "is off")
	})
	write(fakeState{Backend: "Running", DNS: testHost + "."})
	soon("opens when Tailscale is there", func() bool { return b.remoteView().State == "on" })
	if v := b.remoteView(); v.URL != "https://"+testHost+"/mcp" || v.Code != "" || len(v.Links) != 1 || v.Note != "" {
		t.Error("after a restart:", v)
	}
	b.remoteQuit(true)
	if read().Serve["Web"].(obj)[testHost+":443"] == nil {
		t.Error("an update should keep the address")
	}
	tailscalePath = func() string { return "" } // Tailscale gone: this side closes anyway
	if err := a.remoteOff(context.Background()); err == nil || a.remoteView().On {
		t.Error("off without Tailscale:", err)
	}
	a.demo = true
	if a.remoteOn(context.Background()) == nil {
		t.Error("the demo opens a door")
	}
}

// Turning it on and reading the code takes the dashboard's own window.
func TestRemoteSettings(t *testing.T) {
	a, _, _ := remoteApp(t)
	at := fmt.Sprintf("http://127.0.0.1:%d/api/remote", a.cfg.Port)
	ck, origin := cookieName+"="+a.cfg.UIToken, fmt.Sprintf("http://127.0.0.1:%d", a.cfg.Port)
	if st, _ := do(t, "GET", at, "", nil); st != 401 {
		t.Error("anyone can read it:", st)
	}
	if st, _ := do(t, "GET", at, "", map[string]string{"Authorization": "Bearer " + a.cfg.MCPToken}); st != 401 {
		t.Error("Claude can read it:", st)
	}
	if st, _ := do(t, "POST", at+"/on", "{}", map[string]string{"Cookie": ck}); st != 403 {
		t.Error("another page can turn it on:", st)
	}
	if st, b := do(t, "POST", at+"/on", "{}", map[string]string{"Cookie": ck, "Origin": origin}); st != 200 || !strings.Contains(b, `"on":true`) {
		t.Error("on:", st, b)
	}
	if st, b := do(t, "POST", at+"/off", "{}", map[string]string{"Cookie": ck, "Origin": origin}); st != 200 || !strings.Contains(b, `"on":false`) {
		t.Error("off:", st, b)
	}
}
