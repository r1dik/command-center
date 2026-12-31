package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T) (*App, *httptest.Server) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cfg, true)
	s := httptest.NewUnstartedServer(nil)
	port, _ := strconv.Atoi(s.Listener.Addr().String()[len("127.0.0.1:"):])
	cfg.Port = port
	writeJSON(configPath(), cfg)
	s.Config.Handler = a.handler(port)
	s.Start()
	t.Cleanup(s.Close)
	a.tick(map[string]float64{"cpu.usage": 12.34}, "", false, 2*time.Second)
	return a, s
}

func do(t *testing.T, method, url, body string, h map[string]string) (int, string) {
	t.Helper()
	r, _ := http.NewRequest(method, url, strings.NewReader(body))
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
	return res.StatusCode, string(b)
}

func TestAccess(t *testing.T) {
	a, s := testApp(t)
	ck := cookieName + "=" + a.cfg.UIToken
	bear := "Bearer " + a.cfg.MCPToken
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, c := range []struct {
		name, method, path, body string
		h                        map[string]string
		want                     int
	}{
		{"page without session", "GET", "/", "", nil, 401},
		{"page with session", "GET", "/", "", map[string]string{"Cookie": ck}, 200},
		{"other host name", "GET", "/", "", map[string]string{"Cookie": ck, "Host": "evil.example"}, 403},
		{"wrong login", "GET", "/login?k=nope", "", nil, 401},
		{"login", "GET", "/login?k=" + a.cfg.UIToken, "", nil, 303},
		{"post without origin", "POST", "/api/undo", "", map[string]string{"Cookie": ck}, 403},
		{"post from sandboxed panel", "POST", "/api/undo", "", map[string]string{"Cookie": ck, "Origin": "null"}, 403},
		{"post from other site", "POST", "/api/quit", "", map[string]string{"Cookie": ck, "Origin": "https://evil.example"}, 403},
		{"mcp without key", "POST", "/mcp", ping, nil, 401},
		{"mcp with ui key", "POST", "/mcp", ping, map[string]string{"Authorization": "Bearer " + a.cfg.UIToken}, 401},
		{"mcp from a web page", "POST", "/mcp", ping, map[string]string{"Authorization": bear, "Origin": s.URL}, 401},
		{"mcp", "POST", "/mcp", ping, map[string]string{"Authorization": bear}, 200},
		{"mcp get", "GET", "/mcp", "", map[string]string{"Authorization": bear}, 405},
	} {
		if got, b := do(t, c.method, s.URL+c.path, c.body, c.h); got != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, got, c.want, b)
		}
	}
	_, b := do(t, "GET", s.URL+"/api/settings", "", map[string]string{"Cookie": ck})
	if strings.Contains(b, a.cfg.MCPToken) || strings.Contains(b, a.cfg.UIToken) {
		t.Error("settings leak a key")
	}
}

func TestTools(t *testing.T) {
	a, _ := testApp(t)
	call := func(name, args string, ok bool) string {
		t.Helper()
		s, err := a.callTool(name, json.RawMessage(args))
		if (err == nil) != ok {
			t.Fatalf("%s %s: %v", name, args, err)
		}
		return s
	}
	n := len(a.cfg.Panels)
	call("set_panel", `{"id":"hello","type":"note","title":"Hi","text":"x"}`, true)
	if p := a.cfg.Panels[n]; p.Row != 13 || p.Col != 1 {
		t.Errorf("placed at %d,%d", p.Col, p.Row)
	}
	call("set_panel", `{"id":"hello","title":"Renamed"}`, true)
	if p := a.cfg.Panels[n]; p.Title != "Renamed" || p.Text != "x" || p.Row != 13 {
		t.Errorf("partial update lost data: %+v", p)
	}
	call("set_panel", `{"id":"hello","col":1,"row":1}`, false)
	call("set_panel", `{"id":"hello","col":22}`, false)
	call("set_panel", `{"id":"Bad Id","type":"clock"}`, false)
	call("set_panel", `{"id":"w","type":"web","url":"javascript:alert(1)"}`, false)
	call("set_panel", `{"id":"w","type":"web","url":"http://127.0.0.1:8770/"}`, false)
	call("set_panel", `{"id":"w","type":"clock","surprise":1}`, false)
	call("remove_panel", `{"id":"gpu"}`, true)
	call("undo", `{}`, true)
	if indexPanel(a.cfg.Panels, "gpu") < 0 {
		t.Error("undo didn't restore the panel")
	}
	call("set_service", `{"name":"X","url":"tcp://my-server:25565"}`, true)
	call("set_service", `{"name":"X","url":"file:///c:/"}`, false)
	call("get_history", `{"metric":"cpu.usage"}`, true)
	call("get_history", `{"metric":"nope"}`, false)
	if s := call("get_status", ``, true); strings.Contains(s, a.cfg.MCPToken) {
		t.Error("status leaks a key")
	}
	again, err := loadConfig()
	if err != nil || len(again.Panels) != n+1 || len(again.Services) != 1 {
		t.Errorf("not saved: %v", err)
	}
}

func TestGamePages(t *testing.T) {
	a, s := testApp(t)
	h := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	is := func(when string, hand bool) {
		t.Helper()
		word := map[bool]string{false: "auto", true: "hand"}[hand]
		st, err := a.callTool("get_status", nil)
		saved, _ := loadConfig()
		_, set := do(t, "GET", s.URL+"/api/settings", "", h)
		if err != nil || a.layoutLocked().PagesByHand != hand || saved.PagesByHand != hand || !strings.Contains(st, `"gamePages": "`+word+`"`) || !strings.Contains(set, fmt.Sprintf(`"openPages":%v`, !hand)) {
			t.Error(when, "should say", word)
		}
	}
	is("a new or older setup", false)
	save := func(change func(map[string]any)) {
		t.Helper()
		var v map[string]any
		_, b := do(t, "GET", s.URL+"/api/settings", "", h)
		json.Unmarshal([]byte(b), &v)
		delete(v, "cores")
		v["games"] = []obj{{"name": "Some game", "exes": []string{"some.exe"}, "url": "https://example.com/map"}}
		change(v)
		body, _ := json.Marshal(v)
		if st, b := do(t, "POST", s.URL+"/api/settings", string(body), h); st != 200 {
			t.Fatal(st, b)
		}
	}
	save(func(v map[string]any) { v["openPages"] = false })
	is("Settings", true)
	if g := a.config().Games; len(g) != 1 || len(g[0].Exes) != 1 { // colors, cores and the rest go by the program
		t.Error("the game lost its program:", g)
	}
	save(func(v map[string]any) { delete(v, "openPages") })
	is("a save that doesn't mention it", true)
	if _, err := a.callTool("set_game_pages", json.RawMessage(`{"mode":"auto"}`)); err != nil {
		t.Error(err)
	}
	is("Claude", false)
	for _, bad := range []string{`{}`, `{"mode":"off"}`} {
		if _, err := a.callTool("set_game_pages", json.RawMessage(bad)); err == nil {
			t.Error("took", bad)
		}
	}
	is("a refused call", false)
}

func TestBridge(t *testing.T) {
	_, s := testApp(t)
	in := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":"two","method":"tools/call","params":{"name":"get_status"}}
`
	var out bytes.Buffer
	if err := runBridge(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"2025-03-26"`) || !strings.Contains(lines[2], `"id":"two"`) || !strings.Contains(lines[2], "12.3") {
		t.Fatalf("got %q", lines)
	}
	s.Close()
	out.Reset()
	runBridge(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_status"}}`), &out)
	if !strings.Contains(out.String(), "isn't running") {
		t.Error(out.String())
	}
}

func TestConnectClaude(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "claude_desktop_config.json")
	os.WriteFile(p, []byte(`{"theme":"dark","mcpServers":{"mine":{"command":"a","env":{"K":"v"}}}}`), 0o600)
	if n, err := connectClaude([]string{d, d + "/missing"}, `C:\cc.exe`); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	b, _ := os.ReadFile(p)
	for _, w := range []string{`"theme"`, `"mine"`, `"K"`, `"command-center"`, `C:\\cc.exe`} {
		if !strings.Contains(string(b), w) {
			t.Errorf("missing %s in %s", w, b)
		}
	}
	os.WriteFile(p, []byte(`{broken`), 0o600)
	if _, err := connectClaude([]string{d}, "x"); err == nil {
		t.Error("overwrote a broken file")
	}
}

func TestHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for docker is a shell script")
	}
	d := t.TempDir()
	t.Setenv("COMMAND_CENTER_DIR", d)
	os.WriteFile(d+"/docker", []byte("#!/bin/sh\nif [ \"$1\" = ps ]; then echo '{\"Names\":\"tracker\",\"State\":\"running\",\"Status\":\"Up 2 hours\",\"Image\":\"t\"}'; else echo \"$@\" >> "+d+"/log; fi\n"), 0o755)
	t.Setenv("PATH", d+":"+os.Getenv("PATH"))
	s := httptest.NewServer(agentHandler("key", newSource(), newAMP("http://127.0.0.1:1")))
	defer s.Close()
	k := map[string]string{"Authorization": "Bearer key"}
	if c, _ := do(t, "GET", s.URL+"/report", "", nil); c != 401 {
		t.Error("no key accepted", c)
	}
	if c, b := do(t, "GET", s.URL+"/report", "", k); c != 200 || !strings.Contains(b, "tracker") {
		t.Error(c, b)
	}
	if c, _ := do(t, "POST", s.URL+"/restart/other", "", k); c != 404 {
		t.Error("restarted an unknown container", c)
	}
	if c, b := do(t, "POST", s.URL+"/restart/tracker", "", k); c != 200 {
		t.Error(c, b)
	}
	if b, _ := os.ReadFile(d + "/log"); strings.TrimSpace(string(b)) != "restart -- tracker" {
		t.Errorf("ran %q", b)
	}
	for ip, want := range map[string]bool{"192.168.1.4:1": true, "100.100.1.1:1": true, "8.8.8.8:1": false, "[::1]:1": true} {
		if privateClient(ip) != want {
			t.Error(ip)
		}
	}
}

func TestLHM(t *testing.T) {
	var n lhmNode
	json.Unmarshal([]byte(`{"Text":"Sensor","Children":[{"Text":"CPU","Children":[{"Text":"Core (Tctl/Tdie)","Value":"61,5 °C"},{"Text":"CCD1 (Tdie)","Value":"50.0 °C"}]},{"Text":"Fan #1","Value":"1024 RPM"},{"Text":"Fan #2","Value":"0 RPM"}]}`), &n)
	m := parseLHM(n)
	if m["cpu.temp"] != 61.5 || m["fan.fan_1"] != 1024 || len(m) != 2 {
		t.Error(m)
	}
}

func TestUpgrade(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	os.MkdirAll(dataDir(), 0o700)
	os.WriteFile(configPath(), []byte(`{"port":8770,"uiToken":"u","mcpToken":"m","agentToken":"keep","services":[{"name":"A","url":"http://a:1"}],"panels":[
	{"id":"gpu","type":"stat","col":1,"row":1,"w":6,"h":6,"metrics":["gpu.temp"]},{"id":"cpu","type":"stat","col":7,"row":1,"w":4,"h":6,"metrics":["cpu.usage"]},
	{"id":"memory","type":"meters","col":15,"row":1,"w":5,"h":8,"metrics":["disk.*"]},{"id":"services","type":"services","col":20,"row":1,"w":5,"h":4},
	{"id":"load","type":"chart","col":1,"row":7,"w":9,"h":6,"metrics":["gpu.usage"]},{"id":"server","type":"meters","col":15,"row":9,"w":5,"h":4,"metrics":["oldbox.cpu"]},
	{"id":"containers","type":"containers","col":20,"row":5,"w":5,"h":8},{"id":"gpu-power","type":"chart","col":11,"row":1,"w":4,"h":6,"metrics":["gpu.power"]}]}`), 0o600)
	c, err := loadConfig()
	if err != nil || c.UIToken != "u" || c.AgentToken != "keep" || len(c.Services) != 1 || len(c.Games) != 0 || c.Ver != configVer || len(c.Panels) != 10 || indexPanel(c.Panels, "now-playing") >= 0 {
		t.Fatalf("%v %+v", err, c)
	}
	for id, want := range map[string][2]int{"games": {10, 7}, "server": {15, 9}, "amp": {10, 10}} {
		p := c.Panels[indexPanel(c.Panels, id)]
		if p.Col != want[0] || p.Row != want[1] {
			t.Errorf("%s at %d,%d", id, p.Col, p.Row)
		}
	}
	for i := range c.Panels {
		for j := range c.Panels[:i] {
			if overlaps(c.Panels[i], c.Panels[j]) {
				t.Error("overlap", c.Panels[i].ID, c.Panels[j].ID)
			}
		}
	}
	if again, _ := loadConfig(); len(again.Panels) != 10 {
		t.Error("upgraded twice")
	}
	if m := c.Panels[indexPanel(c.Panels, "server")].Metrics[0]; m != "server.cpu" {
		t.Error("metric not renamed:", m)
	}
	if len(c.Panels[3].Metrics) != 0 {
		t.Error("defaults leaked into a saved panel")
	}
}

func TestAMP(t *testing.T) {
	logins, valid := 0, "s1"
	var did []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		json.NewDecoder(r.Body).Decode(&q)
		switch {
		case strings.HasSuffix(r.URL.Path, "Core/Login"):
			logins++
			if q["password"] != "right" {
				w.Write([]byte(`{"success":false,"resultReason":"Invalid"}`))
				return
			}
			w.Write([]byte(`{"success":true,"sessionID":"` + valid + `"}`))
		case q["SESSIONID"] != valid:
			w.Write([]byte(`{"Title":"Unauthorized Access","Message":"no"}`))
		case r.URL.Path == "/API/ADSModule/GetInstances":
			w.Write([]byte(`[{"AvailableInstances":[{"InstanceID":"a","FriendlyName":"ADS01","Module":"ADS","Running":true},
			{"InstanceID":"b","InstanceName":"Surv01","FriendlyName":"Survival","Module":"Minecraft","Running":true,"AppState":20,"Metrics":{"Active Users":{"RawValue":3,"MaxValue":20,"Percent":15,"Units":""}}},
			{"InstanceID":"c","InstanceName":"Crea01","FriendlyName":"Creative","Module":"Minecraft","Running":false,"AppState":-1}]}]`))
		default:
			did = append(did, r.URL.Path)
			w.Write([]byte(`{"Status":true}`))
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	c := newAMP(srv.URL + "/")
	if _, err := c.servers(ctx); err != errAMPNone {
		t.Error(err)
	}
	c.setLogin("me", "wrong")
	c.servers(ctx)
	if _, err := c.servers(ctx); err != errAMPLogin || logins != 1 {
		t.Error("kept retrying a bad login", err, logins)
	}
	c.setLogin("me", "right")
	s, err := c.servers(ctx)
	if err != nil || len(s) != 2 || s[0].Status != "3 of 20 players" || s[0].State != "up" || s[1].State != "down" {
		t.Fatal(s, err)
	}
	valid = "s2" // the session ran out
	if _, err := c.servers(ctx); err != nil {
		t.Error("didn't log in again:", err)
	}
	if c.restart(ctx, "b") != nil || c.restart(ctx, "c") != nil || c.restart(ctx, "zzz") == nil || c.stop(ctx, "b") != nil || c.stop(ctx, "c") == nil {
		t.Error("restart or stop")
	}
	if strings.Join(did, " ") != "/API/ADSModule/Servers/b/API/Core/Restart /API/ADSModule/StartInstance /API/ADSModule/Servers/b/API/Core/Stop" {
		t.Error(did)
	}
}

func TestAMPSetup(t *testing.T) {
	var made, set map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		json.NewDecoder(r.Body).Decode(&q)
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "Core/Login"):
			w.Write([]byte(`{"success":true,"sessionID":"s"}`))
		case strings.HasSuffix(p, "GetInstances"):
			w.Write([]byte(`[{"InstanceId":"tgt","CanCreate":true,"AvailableInstances":[{"InstanceID":"b","FriendlyName":"Old","Module":"Minecraft","Running":true,"AppState":20}]}]`))
		case strings.HasSuffix(p, "GetSupportedAppSummaries"):
			w.Write([]byte(`[{"Id":"mc","FriendlyName":"Minecraft Java Edition"},{"Id":"vh","FriendlyName":"Valheim"}]`))
		case strings.HasSuffix(p, "GetSettingsSpec"):
			w.Write([]byte(`{"Minecraft":[{"Node":"MinecraftModule.Minecraft.ServerType","Name":"Server Type","CurrentValue":"10","EnumValues":{"10":"Vanilla"}},{"Node":"Core.Login.UseAuthServer","Name":"Login"},{"Node":"MinecraftModule.Minecraft.EULA","Name":"EULA"}]}`))
		case strings.HasSuffix(p, "CreateInstanceFromSpec"):
			made = q
			w.Write([]byte(`{"Status":true}`))
		case strings.HasSuffix(p, "SetConfig"):
			set = q
			w.Write([]byte(`{"Status":true}`))
		}
	}))
	defer srv.Close()
	amp := newAMP(srv.URL)
	amp.setLogin("me", "right")
	helper := httptest.NewServer(agentHandler("key", newSource(), amp))
	defer helper.Close()
	a, _ := testApp(t)
	a.changeConfig(func(c *Config) error { c.AgentURL, c.AgentToken = helper.URL, "key"; return nil })
	call := func(n, args string, ok bool) string {
		t.Helper()
		s, err := a.callTool(n, json.RawMessage(args))
		if (err == nil) != ok {
			t.Errorf("%s %s: %q %v", n, args, s, err)
		}
		return s
	}
	if s := call("list_server_types", `{"find":"minecraft"}`, true); !strings.Contains(s, "mc") || strings.Contains(s, "Valheim") {
		t.Error(s)
	}
	call("create_server", `{"type":"mc","name":"Survival"}`, true)
	if made["SpecId"] != "mc" || made["TargetADSInstance"] != "tgt" || made["FriendlyName"] != "Survival" {
		t.Error(made)
	}
	call("create_server", `{"type":"nope","name":"x"}`, false)
	call("create_server", `{"type":"mc","name":"old"}`, false)
	if s := call("get_server_settings", `{"id":"b"}`, true); !strings.Contains(s, "ServerType") || strings.Contains(s, "Core.Login") || strings.Contains(s, "EULA") {
		t.Error(s)
	}
	call("set_server_setting", `{"id":"b","node":"MinecraftModule.Minecraft.ServerType","value":"10"}`, true)
	if set["value"] != "10" {
		t.Error(set)
	}
	call("set_server_setting", `{"id":"b","node":"MinecraftModule.Minecraft.EULA","value":"true"}`, false)
	call("set_server_setting", `{"id":"b","node":"MinecraftModule.Java.CustomOpts","value":"x"}`, false)
	call("set_server_setting", `{"id":"b","node":"Core.Security.X","value":"x"}`, false)
	call("start_server", `{"id":"b"}`, false) // already running
	call("start_server", `{}`, false)
}

func TestFrameHeaders(t *testing.T) {
	for _, c := range []struct {
		k, v string
		want bool
	}{{"X-Frame-Options", "SAMEORIGIN", true}, {"Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'", true}, {"Content-Security-Policy", "frame-ancestors *", false}, {"Server", "x", false}} {
		if h := (http.Header{c.k: {c.v}}); headerRefusesFrame(h) != c.want {
			t.Error(c)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.3.1", "0.3.0", true}, {"0.10.0", "0.9.9", true}, {"0.3.0", "0.3.0", false}, {"0.2.9", "0.3.0", false}, {"", "0.3.0", false}, {"1.0", "0.3.0", false}, {"9.9.9-x", "0.3.0", false}} {
		if newer(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

func TestFetch(t *testing.T) {
	repo = "someone/something"
	defer func() { repo = "" }()
	body, digest := "new program", "sha256:"
	sum := sha256.Sum256([]byte(body))
	digest += hex.EncodeToString(sum[:])
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			w.Write([]byte(body))
			return
		}
		if r.URL.Path != "/repos/someone/something/releases/latest" {
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(release{"v1.2.3", []asset{{appAsset, srv.URL + "/file", digest}}})
	}))
	defer srv.Close()
	u := &updater{srv.URL, srv.Client()}
	rel, err := u.latest(t.Context())
	if err != nil || rel.version() != "1.2.3" {
		t.Fatal(rel, err)
	}
	d := t.TempDir()
	exe, fresh := filepath.Join(d, "a.exe"), filepath.Join(d, "a.new.exe")
	os.WriteFile(exe, []byte("old program"), 0o755)
	if err := u.fetch(t.Context(), rel, appAsset, fresh); err != nil {
		t.Fatal(err)
	}
	if err := swap(exe, fresh); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != body {
		t.Error("not replaced")
	}
	body = "tampered"
	if u.fetch(t.Context(), rel, appAsset, fresh) == nil {
		t.Error("accepted a changed file")
	}
	if _, err := os.Stat(fresh); err == nil {
		t.Error("kept a bad download")
	}
	rel.Assets[0].Digest = ""
	if u.fetch(t.Context(), rel, appAsset, fresh) == nil {
		t.Error("accepted a file without a fingerprint")
	}
	rel.Assets[0].Digest = digest
	if (&updater{"https://api.github.com", srv.Client()}).fetch(t.Context(), rel, appAsset, fresh) == nil {
		t.Error("accepted a download from another site")
	}
}

func TestMediaPick(t *testing.T) {
	p := mediaPick{}
	sp := func(play bool) mediaSeen { return mediaSeen{App: "Spotify.exe", Playing: play, Paused: !play} }
	yt := func(play bool) mediaSeen { return mediaSeen{App: "MSEdge", Playing: play, Paused: !play} }
	for i, c := range []struct {
		s, y bool
		want int
	}{{true, false, 0}, {true, true, 1}, {true, false, 0}, {false, false, 0}, {false, true, 1}, {false, false, 1}, {true, true, -2}} {
		got := p.choose([]mediaSeen{sp(c.s), yt(c.y)})
		if c.want != -2 && got != c.want {
			t.Errorf("step %d: got %d want %d", i, got, c.want)
		}
	}
	if p.choose(nil) != -1 {
		t.Error("made something up")
	}
}

func TestPinnedPlayer(t *testing.T) {
	p := mediaPick{}
	both := func(a, b bool) []mediaSeen {
		return []mediaSeen{{App: "a", Playing: a, Paused: !a}, {App: "b", Playing: b, Paused: !b}}
	}
	p.choose(both(true, false))
	p.pinned = "b"
	if p.choose(both(true, false)) != 1 || p.choose(both(true, false)) != 1 {
		t.Error("didn't stay on the player picked by hand")
	}
	p.choose(both(false, false))
	if p.choose(both(true, false)) != 0 || p.pinned != "" {
		t.Error("didn't follow a player that started")
	}
}

func TestPositionTime(t *testing.T) {
	now := int64(1_798_000_000_000)
	if got := positionTime((now-3000)*10000+116444736000000000, 5, nil, now); got != now-3000 {
		t.Error(got)
	}
	if positionTime(0, 5, nil, now) != now || positionTime(0, 5, &NowPlaying{Position: 5, PositionAt: 7}, now) != 7 {
		t.Error("empty times")
	}
}

func TestFitBlank(t *testing.T) {
	left, right := Panel{ID: "l", Col: 1, Row: 1, W: 8, H: 12}, Panel{ID: "r", Col: 20, Row: 1, W: 5, H: 12}
	p := Panel{ID: "now-playing", Type: "media"}
	if !fitBlank(&p, []Panel{left, right}, 5, 11, 4, 7) || p.Col != 9 || p.Row != 1 || p.W != 11 || p.H != 7 {
		t.Errorf("%+v", p)
	}
	p = Panel{}
	if fitBlank(&p, []Panel{{Col: 1, Row: 1, W: 24, H: 12}}, 5, 11, 4, 7) {
		t.Error("placed on a full page")
	}
	a, _ := testApp(t)
	for _, o := range []mediaOrder{{Do: "seek", Seconds: -1}, {Do: "format"}} {
		if a.mediaDo(o) == nil {
			t.Error("accepted", o)
		}
	}
}

func TestCheckUpdate(t *testing.T) {
	a, _ := testApp(t)
	tag := "v99.0.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(release{Tag: tag}) }))
	defer srv.Close()
	repo, apiBase = "someone/something", srv.URL
	defer func() { repo, apiBase = "", github }()
	if u, err := a.checkUpdate(t.Context()); err != nil || u == nil || u.Version != "99.0.0" || !u.App || u.Helper {
		t.Error(u, err)
	}
	tag = "v" + version
	if u, err := a.checkUpdate(t.Context()); err != nil || u != nil {
		t.Error(u, err)
	}
	srv.Close()
	if _, err := a.checkUpdate(t.Context()); err == nil {
		t.Error("hid a failed check")
	}
}

func TestChannels(t *testing.T) {
	games := []Game{{Name: "My Game", Exes: []string{"Game-Win64.exe"}}}
	c := channels([]soundSeen{{"Spotify.exe", 0.3, false, true}, {"", 0.2, false, false}, {"discord.exe", 0.5, true, false}, {"Discord.exe", 0.9, false, true}, {"game-win64.EXE", 1, false, true}, {"steam.exe", 1, false, false}, {"steamwebhelper.exe", 0.24, false, false}}, games)
	got := []string{}
	for _, x := range c {
		got = append(got, fmt.Sprintf("%s=%d/%v/%v", x.Name, x.Volume, x.Muted, x.Active))
	}
	if s := strings.Join(got, " "); s != "My Game=100/false/true Discord=90/false/true Spotify=30/false/true Steam=24/false/false System sounds=20/false/false" {
		t.Error(s)
	}
	now := time.Now()
	heard := map[string]time.Time{"steam.exe": now.Add(-time.Hour), "system": now.Add(-time.Minute)}
	markRecent(c, heard, now)
	if !c[0].Recent || c[3].Recent || !c[4].Recent {
		t.Errorf("recent: %+v", c)
	}
	a, _ := testApp(t)
	v, m := 101, true
	for _, o := range []mixerOrder{{}, {Volume: &v}, {Volume: &v, Muted: &m}} {
		if a.mixerDo(o) == nil {
			t.Error("accepted", o)
		}
	}
}

func TestUpNext(t *testing.T) {
	now := time.Date(2030, 1, 10, 20, 0, 0, 0, time.UTC)
	var partway []map[string]any
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/alerts/") {
			w.Write([]byte(`[{"meta_id":"a","name":"Show A","poster":"https://x.example/a.jpg","season":2,"episode":6,"title":"Six","released":"` + time.Now().Format(time.RFC3339) + `"},{"meta_id":"a","name":"Show A","season":2,"episode":5,"released":"2030-01-03T00:00:00+00:00"}]`))
			return
		}
		if r.URL.Path == "/next-up" {
			w.Write([]byte(`[{"meta_id":"a","type":"series"}]`))
			return
		}
		json.NewEncoder(w).Encode(partway)
	}))
	defer srv.Close()
	partway = []map[string]any{{"meta_id": "m", "title": "Movie", "position": 600, "duration": 6000, "percent": 10, "poster": "javascript:x"}}
	a, _ := testApp(t)
	a.refreshUpNext(srv.Client())
	if hits != 0 || a.state.UpNextNote == "" {
		t.Error("asked without a key")
	}
	key, _ := protect([]byte("secret"))
	a.changeConfig(func(c *Config) error { c.TrackerURL, c.TrackerKey = srv.URL+"/", key; return nil })
	a.refreshUpNext(srv.Client())
	u := a.state.UpNext
	if len(u) != 2 || u[0].Line != "S2 E5 and 1 more" || !u[0].New || u[0].Detail != "New today" || u[1].Detail != "1 h 30 min left" || u[1].Poster != "" || u[1].Line != "" {
		t.Errorf("%+v", u)
	}
	bad, _ := protect([]byte("wrong"))
	a.changeConfig(func(c *Config) error { c.TrackerKey = bad; return nil })
	a.refreshUpNext(srv.Client())
	if !strings.Contains(a.state.UpNextNote, "rejected") {
		t.Error(a.state.UpNextNote)
	}
	if s := since("2030-01-09T03:00:00Z", now); s != "New yesterday" {
		t.Error(s)
	}
}

func TestStrip(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	os.MkdirAll(dataDir(), 0o700)
	b, _ := json.Marshal(Config{Ver: 4, Port: 1, Services: []Service{{"My tracker", "http://my-server:1"}}, Panels: []Panel{{ID: "a", Type: "clock", Col: 1, Row: 1, W: 4, H: 12}, {ID: "b", Type: "clock", Col: 5, Row: 1, W: 15, H: 6}, {ID: "c", Type: "clock", Col: 5, Row: 10, W: 15, H: 3}, {ID: "d", Type: "clock", Col: 20, Row: 1, W: 5, H: 12}}})
	os.WriteFile(configPath(), b, 0o600)
	c, err := loadConfig()
	if err != nil || len(c.Panels) != 6 || c.TrackerURL != "http://my-server:1" {
		t.Fatal(err, c)
	}
	m, u := c.Panels[4], c.Panels[5]
	if m.Type != "mixer" || m.Col != 5 || m.Row != 7 || m.W != 7 || m.H != 3 || u.Type != "upnext" || u.Col != 12 || u.W != 8 {
		t.Errorf("%+v %+v", m, u)
	}
}

func TestFirstTry(t *testing.T) {
	testApp(t)
	ok, done := firstTry("x")
	if again, _ := firstTry("x"); !ok || again {
		t.Error("a crash wasn't remembered")
	}
	done()
	if ok, _ := firstTry("x"); !ok {
		t.Error("a success wasn't remembered")
	}
}

func TestUpNextOrder(t *testing.T) {
	one := 1
	ep := func(id string) trackerVideo {
		return trackerVideo{MetaID: id, Name: id, Title: id, Season: &one, Episode: &one, Duration: 100}
	}
	var fresh, partway []trackerVideo
	for i := range 30 {
		fresh = append(fresh, ep(fmt.Sprint("followed", i)))
	}
	for i := range 10 {
		partway = append(partway, ep(fmt.Sprint("half", i)))
	}
	fresh = append(fresh, ep("watching"), ep("half3"))
	u := upNext(fresh, partway, []trackerVideo{ep("watching"), ep("half3")}, time.Now())
	if len(u) != 20 || u[0].Title != "watching" || u[1].Title != "half0" || u[4].Line != "S1 E1, new episode out" || u[4].New || u[8].Title != "half7" || u[9].Title != "followed0" {
		t.Errorf("%+v", u)
	}
	zero := 0
	if s := episodeLine(trackerVideo{Season: &zero, Episode: &one}); s != "Special 1" {
		t.Error(s)
	}
}

func TestWallpaperEngine(t *testing.T) {
	d := t.TempDir()
	conf := "\xef\xbb\xbf" + `{"me":{"general":{"wallpaperconfig":{"selectedwallpapers":{"//?/DISPLAY#AAA1#5&1#{x}":{"file":"one"},"//?/DISPLAY#BBB2#5&2#{x}":{"file":"two"}}}}}}`
	saved, err := savedWallpapers([]byte(conf))
	if err != nil || len(saved) != 2 {
		t.Fatal(saved, err)
	}
	for _, c := range []struct {
		saved map[string]string
		s     screen
		want  string
	}{
		{saved, screen{names: []string{`\\?\DISPLAY#BBB2#5&2#{X}`}}, "two name"},
		{saved, screen{names: []string{`\\?\DISPLAY#BBB2#7&9#{X}`}}, "two model"},
		{saved, screen{names: []string{"other"}}, " "},
		{map[string]string{"Monitor0": "a", "Monitor2": "b"}, screen{index: 2}, "b number"},
		{map[string]string{"Layout[0,0]": "a", "Layout[-3440,120]": "b"}, screen{left: -3440, top: 120, index: -1}, "b position"},
		{map[string]string{"anything": "a"}, screen{index: -1}, "a only one"},
	} {
		if f, how := pickWallpaper(c.saved, c.s); f+" "+how != c.want {
			t.Errorf("%+v: %s %s", c.s, f, how)
		}
	}
	os.WriteFile(d+"/preview.gif", []byte("GIF89a"), 0o600)
	os.WriteFile(d+"/project.json", []byte(`{"title":"Sea","type":"scene","file":"scene.json","preview":"../../secret.jpg"}`), 0o600)
	if title, video, preview := describe(d + "/scene.pkg"); title != "Sea" || video != "" || filepath.Base(preview) != "preview.gif" {
		t.Error(title, video, preview)
	}
	os.WriteFile(d+"/sea.mp4", []byte("x"), 0o600)
	os.WriteFile(d+"/project.json", []byte(`{"title":"Sea","file":"sea.mp4","preview":"preview.gif"}`), 0o600)
	if _, video, _ := describe(d + "/project.json"); filepath.Base(video) != "sea.mp4" {
		t.Error(video)
	}
}

func TestLook(t *testing.T) {
	flat := image.NewRGBA(image.Rect(0, 0, 344, 144))
	if _, blank := look(flat); !blank {
		t.Error("an empty photo passed")
	}
	pic := func(shift int) *image.RGBA {
		m := image.NewRGBA(image.Rect(0, 0, 344, 144))
		for i := 0; i < len(m.Pix); i += 4 {
			m.Pix[i] = uint8((i/4%344 + shift) % 200)
		}
		return m
	}
	a, blank := look(pic(0))
	b, _ := look(pic(4))
	if blank || differs(a, b) || !differs(a, [48]int{}) {
		t.Error("can't tell wallpapers apart")
	}
}

func TestBackground(t *testing.T) {
	a, s := testApp(t)
	h := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	if c, _ := do(t, "POST", s.URL+"/api/background/clear", "{}", h); c != 200 || a.cfg.Background != "clear" {
		t.Error(c)
	}
	if c, _ := do(t, "POST", s.URL+"/api/background/loud", "{}", h); c != 400 {
		t.Error(c)
	}
	if c, _ := do(t, "POST", s.URL+"/api/background-picture", "not a picture", h); c != 400 {
		t.Error(c)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2400, 1000)), nil)
	if c, m := do(t, "POST", s.URL+"/api/background-picture", b.String(), h); c != 200 || a.cfg.BackgroundFrom != "picture" {
		t.Error(c, m)
	}
	a.setWallpaper(&Wallpaper{ID: "abc", Kind: "image"}, wallpaperFile{path: ownPicture()}, "")
	if c, m := do(t, "GET", s.URL+"/api/wallpaper/abc", "", h); c != 200 || m != b.String() {
		t.Error(c)
	}
	a.setWallpaper(&Wallpaper{ID: "bad", Kind: "image"}, wallpaperFile{path: configPath()}, "")
	if c, _ := do(t, "GET", s.URL+"/api/wallpaper/bad", "", h); c != 404 {
		t.Error("served something that isn't a picture")
	}
	if _, err := a.callTool("set_background", json.RawMessage(`{"style":"blur","solid":60}`)); err != nil || a.cfg.SolidBlur != 60 || a.cfg.SolidClear != 55 {
		t.Error(err)
	}
}

func TestAlwaysMuted(t *testing.T) {
	a, s := testApp(t)
	if _, err := a.callTool("set_always_muted", json.RawMessage(`{"programs":["Wallpaper32.exe","noisy.exe","NOISY.exe"]}`)); err != nil || len(a.cfg.AlwaysMuted) != 2 || a.cfg.AlwaysMuted[0] != "wallpaper64.exe" {
		t.Fatal(err, a.cfg.AlwaysMuted)
	}
	rest, mute := keepMuted([]soundSeen{{exe: "wallpaper64.exe"}, {exe: "noisy.exe", muted: true}, {exe: "song.exe"}, {}}, a.cfg.AlwaysMuted)
	if len(rest) != 2 || rest[0].exe != "song.exe" || len(mute) != 1 || mute[0] != "wallpaper64.exe" {
		t.Error(rest, mute)
	}
	for _, bad := range []string{`{"programs":[""]}`, `{"programs":["system"]}`, `{}`} {
		if _, err := a.callTool("set_always_muted", json.RawMessage(bad)); err == nil {
			t.Error("accepted", bad)
		}
	}
	h := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken}
	if _, m := do(t, "GET", s.URL+"/api/settings", "", h); !strings.Contains(m, `{"id":"wallpaper64.exe","name":"Wallpaper Engine"}`) {
		t.Error(m)
	}
}

func TestStartApp(t *testing.T) {
	a, s := testApp(t)
	h := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer up.Close()
	a.cfg.Games = []Game{{Name: "Map", URL: up.URL, Exes: []string{}}, {Name: "Far", URL: "https://example.com"}}
	if c, m := do(t, "POST", s.URL+"/api/start-app/Map", "{}", h); c != 400 || !strings.Contains(m, "yourself") {
		t.Error(c, m)
	}
	a.cfg.Apps = map[string]string{up.URL: "/nowhere/map.exe", "https://example.com": "/nowhere/x.exe"}
	if c, m := do(t, "POST", s.URL+"/api/start-app/Map", "{}", h); c != 200 { // it's already up
		t.Error(c, m)
	}
	if a.startApp("Far") == nil || a.startApp("Other") == nil {
		t.Error("started something it shouldn't")
	}
	if c, _ := do(t, "POST", s.URL+"/api/start-app/Map", "{}", nil); c == 200 {
		t.Error("started without the window's cookie")
	}
	for p, want := range map[string]bool{`C:\Users\me\Downloads\MapThing.exe`: true, `C:\Program Files\nodejs\node.exe`: false, `C:\Windows\System32\svchost.exe`: false, `C:\x\run.bat`: false} {
		if startable(p) != want {
			t.Error(p)
		}
	}
	if checkOptions("--no-open --mode=small -q") != nil || checkOptions("--x=a&b") == nil || checkOptions("C:/x.exe") == nil {
		t.Error("options")
	}
	if localPort("http://localhost:81/x") != 81 || localPort("http://127.0.0.1") != 80 || localPort("http://example.com:81") != 0 {
		t.Error("ports")
	}
}

func TestSniffer(t *testing.T) {
	for p, ok := range map[string]bool{"": true, `D:\My Tools\SpaceSniffer.exe`: true, `D:\x\spacesniffer (1).exe`: true, `D:\x\cmd.exe`: false, `SpaceSniffer.exe`: false, `\\\\pc\\x\\SpaceSniffer.exe`: false, `D:\x\SpaceSniffer.exe" & calc.exe`: false} {
		if (checkSniffer(p) == nil) != ok {
			t.Error(p)
		}
	}
	reg := "    D:\\Old Stuff\\SpaceSniffer.exe.FriendlyAppName    REG_SZ    SpaceSniffer\r\n    C:\\a b\\spacesniffer_x64.exe.ApplicationCompany    REG_SZ    x"
	if m := sniffPath.FindAllString(reg, -1); len(m) != 2 || m[0] != `D:\Old Stuff\SpaceSniffer.exe` || m[1] != `C:\a b\spacesniffer_x64.exe` {
		t.Errorf("%q", m)
	}
	d := t.TempDir()
	os.MkdirAll(d+"/a/b/c/d/e", 0o700)
	os.WriteFile(d+"/a/b/c/d/e/SpaceSniffer.exe", nil, 0o600)
	soon := time.Now().Add(time.Minute)
	if p := searchSniffer([]string{"", d + "/none", d}, 3, soon); p != "" {
		t.Error("looked too deep", p)
	}
	os.WriteFile(d+"/a/b/SpaceSniffer.exe", nil, 0o600)
	if p := searchSniffer([]string{d}, 3, soon); filepath.Base(filepath.Dir(p)) != "b" {
		t.Error("missed it", p)
	}
	a, s := testApp(t)
	a.state.Metrics["disk.c"] = 90
	h := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	for _, x := range []string{"z", "cc", "1"} {
		if c, _ := do(t, "POST", s.URL+"/api/sniff/"+x, "{}", h); c != 400 {
			t.Error(x, c)
		}
	}
}

func testICC(name string, vcgt []byte) []byte {
	desc := append(append([]byte("desc\x00\x00\x00\x00"), 0, 0, 0, byte(len(name)+1)), name+"\x00"...)
	b := make([]byte, 132+24)
	copy(b[12:], "mntr")
	copy(b[36:], "acsp")
	b[131] = 2
	put := func(at int, sig string, d []byte) {
		copy(b[at:], sig)
		binary.BigEndian.PutUint32(b[at+4:], uint32(len(b)))
		binary.BigEndian.PutUint32(b[at+8:], uint32(len(d)))
		b = append(b, d...)
	}
	put(132, "desc", desc)
	put(144, "vcgt", vcgt)
	return b
}

func TestColors(t *testing.T) {
	table := []byte("vcgt\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x03\x00\x01\x00\xc0\xff") // one curve: 0, 192, 255
	b := testICC("Bright", table)
	r, ok := iccRamp(b)
	if iccName(b) != "Bright" || !ok || r[0][0] != 0 || r[2][255] != 65535 || r[1][128] < 192*257 {
		t.Error(iccName(b), ok, r[1][128])
	}
	formula := []byte("vcgt\x00\x00\x00\x00\x00\x00\x00\x01")
	for range 3 {
		formula = append(formula, 0, 0, 0x80, 0, 0, 0, 0, 0, 0, 1, 0, 0) // gamma 0.5
	}
	if r, ok := iccRamp(testICC("F", formula)); !ok || r[0][64] < 32000 || r[0][64] > 33500 {
		t.Error(ok, r[0][64])
	}
	for i := range b { // damaged files
		iccRamp(b[:i])
		iccName(b[:i])
	}
	games := []Game{{Name: "G", Exes: []string{"Game.exe"}}, {Name: "H", Exes: []string{"h.exe"}}}
	c := Colors{Normal: "n.icc", Games: map[string]string{"G": "g.icc"}}
	if c.wantedProfile(games, map[string]bool{"game.exe": true}) != "g.icc" || c.wantedProfile(games, map[string]bool{"h.exe": true}) != "n.icc" {
		t.Error("wrong profile")
	}
	ps := []colorProfile{{"aw.icm", "Alien Screen Color Profile, D6500"}, {"3f.icc", "x"}}
	if f, _ := findProfile(ps, "alien screen color profile,D6500"); f != "aw.icm" {
		t.Error(f)
	}
	if f, _ := findProfile(ps, "3F.icc"); f != "3f.icc" {
		t.Error(f)
	}
	if checkColors(&Colors{Games: map[string]string{"G": "g.icc"}}) == nil || checkColors(&Colors{Normal: `..\\x.icc`}) == nil || checkColors(&Colors{Games: map[string]string{"G": ""}}) != nil {
		t.Error("checks")
	}
}

func TestCores(t *testing.T) {
	games := []Game{{Name: "A", Exes: []string{"A.exe", "A Launcher.exe"}}, {Name: "B", Exes: []string{"b.exe"}}, {Name: "C", Exes: []string{"a.EXE"}}, {Name: "D"}}
	want, err := wantedCores(games, map[string]string{"A": "cache", "B": "fast"})
	if err != nil || len(want) != 3 || want["A.exe"] != halfCache || want["A Launcher.exe"] != halfCache || want["b.exe"] != halfFast {
		t.Error(want, err)
	}
	if back, err := unpackCores(packCores(want)); err != nil || len(back) != 3 || back["A Launcher.exe"] != halfCache {
		t.Error(back, err)
	}
	if _, err := wantedCores(games, map[string]string{"A": "cache", "C": "fast"}); err == nil {
		t.Error("one program can't be on both halves")
	}
	for _, bad := range []map[string]uint32{{`..\\x.exe`: 1}, {"x": 1}, {"x.exe": 2}, {`"x.exe`: 0}} {
		if _, err := unpackCores(packCores(bad)); err == nil {
			t.Error("took ", bad)
		}
	}
	for _, bad := range []string{"", "!", "bnVsbA"} { // the last is "null"
		if _, err := unpackCores(bad); err == nil {
			t.Error("took ", bad)
		}
	}

	a, s := testApp(t)
	login := map[string]string{"Cookie": cookieName + "=" + a.cfg.UIToken, "Origin": s.URL}
	a.changeConfig(func(c *Config) error {
		c.Games = []Game{{"A", []string{"a.exe"}, "https://example.com", ""}}
		return nil
	})
	save := func(cores string) (int, string) {
		_, now := do(t, "GET", s.URL+"/api/settings", "", login)
		var m map[string]any
		if json.Unmarshal([]byte(now), &m) != nil {
			t.Fatal(now)
		}
		m["cores"] = json.RawMessage(cores)
		b, _ := json.Marshal(m)
		return do(t, "POST", s.URL+"/api/settings", string(b), login)
	}
	if code, b := save(`{"state":"ok","games":{"A":"fast","Gone":"cache"}}`); code != 200 || len(a.config().Cores) != 1 || a.config().Cores["A"] != "fast" {
		t.Error(code, b, a.config().Cores)
	}
	if code, _ := save(`{"state":"ok","games":{"A":"both"}}`); code != 400 || a.config().Cores["A"] != "fast" {
		t.Error("took nonsense")
	}
	a.respell([]string{"A.exe", "other.exe"})
	if g := a.config().Games[0]; g.Exes[0] != "A.exe" {
		t.Error(g)
	}
	if code, _ := save(`{"state":"ok","games":{"A":""}}`); code != 200 || len(a.config().Cores) != 0 {
		t.Error("not back to normal", a.config().Cores)
	}

	// A game that was found on the PC and has no page
	a.changeConfig(func(c *Config) error { c.Games[0].Name = "My game"; return nil })
	if code, b := save(`{"state":"ok","games":{"My game":"","Found":"fast","Not picked":"","Same":"cache"},"more":[{"name":"Found","exes":["Found.exe"]},{"name":"Not picked","exes":["n.exe"]},{"name":"Same","exes":["a.exe"]}]}`); code != 200 {
		t.Error(b)
	}
	if c := a.config(); len(c.CoreGames) != 1 || c.CoreGames[0].Exes[0] != "Found.exe" || len(c.Games) != 1 || len(c.Cores) != 2 || c.Cores["My game"] != "cache" || c.Cores["Found"] != "fast" {
		t.Errorf("%+v %v", c.CoreGames, c.Cores)
	}
	if s := a.coreSettings(); len(s.More) != 1 || s.More[0].Name != "Found" {
		t.Errorf("%+v", s)
	}
	a.on = map[string]bool{"Found": true}
	if g, ok := a.runningGame(); !ok || g.name != "Found" || !g.is(7, "found.EXE") {
		t.Error("the bound label misses it")
	}
	if len(a.state.Games) != 0 { // so the game panel has no page to open for it
		t.Error(a.state.Games)
	}
	a.changeConfig(func(c *Config) error {
		c.Games = append(c.Games, Game{"Its page", []string{"found.exe"}, "https://example.com", ""})
		return nil
	})
	if s := a.coreSettings(); len(s.More) != 0 || s.Games["Its page"] != "fast" {
		t.Errorf("not carried over to the page: %+v", s)
	}
	if code, _ := save(`{"state":"ok","games":{"My game":"","Its page":""}}`); code != 200 || len(a.config().Cores)+len(a.config().CoreGames) != 0 {
		t.Error("not back to normal", a.config().Cores)
	}
	a.changeConfig(func(c *Config) error { c.Games = c.Games[:1]; c.Games[0].Name = "A"; return nil })
	a.on = nil

	play := func(on bool, n int) {
		a.mu.Lock()
		a.state.Games = []GameState{{Name: "A", Running: on}}
		a.mu.Unlock()
		for range n {
			a.tick(map[string]float64{"cores.cache": 45, "cores.fast": 5}, "", true, time.Second)
		}
	}
	play(true, 20)
	play(false, 5)
	if n := a.coreSettings().Notes["A"]; !strings.Contains(n, "90% of the PC's work") {
		t.Error(n)
	}
	play(true, 3)
	if n := a.coreSettings().Notes["A"]; n != "" {
		t.Error("too early to say: ", n)
	}
}

func TestFindGames(t *testing.T) {
	d := t.TempDir()
	put := func(size int, parts ...string) string {
		p := filepath.Join(append([]string{d}, parts...)...)
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, make([]byte, size), 0o600)
		return p
	}
	text := func(s string, parts ...string) { os.WriteFile(put(0, parts...), []byte(s), 0o600) }
	quoted := func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

	text(`"libraryfolders" { "0" { "path" "`+quoted(filepath.Join(d, "steam"))+`" } "1" { "path" "`+quoted(filepath.Join(d, "lib two"))+`" } }`, "steam", "steamapps", "libraryfolders.vdf")
	app := func(lib, id, name, dir string) {
		text(`"AppState" { "appid" "`+id+`" "name" "`+name+`" "installdir" "`+dir+`" "UserConfig" { "language" "english" } }`, lib, "steamapps", "appmanifest_"+id+".acf")
	}
	app("steam", "1", "Unreal Thing™", "UnrealThing")
	put(200, "steam", "steamapps", "common", "UnrealThing", "UnrealThing.exe")
	put(9000, "steam", "steamapps", "common", "UnrealThing", "Thing", "Binaries", "Win64", "Thing-Win64-Shipping.exe")
	put(90000, "steam", "steamapps", "common", "UnrealThing", "Engine", "Extras", "UEPrereqSetup_x64.exe")
	app("lib two", "2", "Farm Days", "farm")
	put(100, "lib two", "steamapps", "common", "farm", "FD.exe")
	put(100, "lib two", "steamapps", "common", "farm", "FD_Data", "x.assets")
	put(5000, "lib two", "steamapps", "common", "farm", "UnityCrashHandler64.exe")
	put(9000, "lib two", "steamapps", "common", "farm", "tool.exe")
	app("lib two", "3", "Gone", "gone") // still listed, but its folder is empty
	app("steam", "228980", "Steamworks Common Redistributables", "Steamworks Shared")
	put(10, "steam", "steamapps", "common", "Steamworks Shared", "x.exe")
	shops := steamGames(filepath.Join(d, "steam"))
	if len(shops) != 3 {
		t.Errorf("%+v", shops)
	}

	put(10, "epic", "Rocket", "Bin", "Rocket.exe")
	text(`{"DisplayName":"Rocket Ball","InstallLocation":"`+quoted(filepath.Join(d, "epic", "Rocket"))+`","LaunchExecutable":"Bin/Rocket.exe","AppCategories":["public","games"]}`, "manifests", "a.item")
	text(`{"DisplayName":"An engine","InstallLocation":"x","LaunchExecutable":"e.exe","AppCategories":["engines"]}`, "manifests", "b.item")
	put(10, "xbox", "Sky Sim", "Content", "Sky.exe")
	text(`<Game><ExecutableList><Executable Name="Dev.exe" IsDevOnly="true"/><Executable Name="Sky.exe" Id="Game"/></ExecutableList><ShellVisuals DefaultDisplayName="Sky Simulator" /></Game>`, "xbox", "Sky Sim", "Content", "MicrosoftGame.config")
	shops = append(append(shops, epicGames(filepath.Join(d, "manifests"))...), xboxGames(filepath.Join(d, "xbox"))...)

	demons := filepath.Join(d, "Demons IV")
	put(9000, "Demons IV", "Demons IV Launcher.exe")
	put(8000, "Demons IV", "Demons IV.exe")
	put(9900, "Demons IV", "BlizzardError.exe")
	shops = append(shops, installed{"Demons IV", demons, ""})

	played := []string{`C:\Games\Escape\EscapeRoom.exe`, `C:\Browser\firefox.exe`, `C:\x\Some Launcher.exe`, `D:\Old\escaperoom.exe`}
	got := mergeGames(shops, played, time.Now().Add(time.Minute))
	want := map[string]string{"Unreal Thing": "Thing-Win64-Shipping.exe", "Farm Days": "FD.exe", "Rocket Ball": "Rocket.exe", "Sky Simulator": "Sky.exe", "Demons IV": "Demons IV.exe", "Escape Room": "EscapeRoom.exe"}
	if len(got) != len(want) {
		t.Errorf("%+v", got)
	}
	for _, g := range got {
		if want[g.Name] != g.Exes[0] {
			t.Errorf("%+v", g)
		}
	}
	// With no time to search folders, what Windows saw running still counts
	got = mergeGames([]installed{{"Mystery", `C:\Games\Mystery`, ""}, {"Unknown", d, ""}}, []string{`c:\games\mystery\bin\mlaunch.exe`, `C:\Games\Mystery\CrashReportClient.exe`}, time.Time{})
	if len(got) != 1 || got[0].Name != "Mystery" || got[0].Exes[0] != "mlaunch.exe" {
		t.Errorf("%+v", got)
	}
	for exe, want := range map[string]string{"EscapeFromCity.exe": "Escape From City", "Pal-Win64-Shipping.exe": "Pal", "game_x64.exe": "Game", "x64.exe": "X64", "RPG2.exe": "RPG2"} {
		if n := niceName(exe); n != want {
			t.Errorf("%s: %q", exe, n)
		}
	}
}
