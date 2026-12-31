package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// ampStandIn takes the password "right" and has one server.
func ampStandIn(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(r.URL.Path, "Core/Login") {
			json.NewEncoder(w).Encode(obj{"success": in["password"] == "right", "sessionID": "s"})
			return
		}
		w.Write([]byte(`[{"AvailableInstances":[{"InstanceID":"a","FriendlyName":"World","Module":"Minecraft","Running":true,"AppState":20}]}]`))
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func testHelper(t *testing.T) *helper {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	cfg, err := loadHelper()
	if err != nil {
		t.Fatal(err)
	}
	cfg.AMPURL = ampStandIn(t)
	return &helper{cfg: cfg, amp: newAMP(cfg.AMPURL), since: time.Now(), quit: make(chan string, 1), exe: "ServerHelper.exe"}
}

func TestHelperPage(t *testing.T) {
	h := testHelper(t)
	u, err := h.openPage()
	if err != nil {
		t.Fatal(err)
	}
	defer h.page.Close()
	base := h.pageURL
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	ask := func(c *http.Client, method, u, origin, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, u, strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if n, _ := ask(c, "GET", base+"/api/state", "", ""); n != 401 {
		t.Error("the page answers without its cookie", n)
	}
	if n, _ := ask(c, "GET", base+"/open?k=x", "", ""); n != 401 {
		t.Error("any entry accepted", n)
	}
	if n, b := ask(c, "GET", u, "", ""); n != 200 || !strings.Contains(b, "/helper.js") {
		t.Error(n, b)
	}
	if n, _ := ask(&http.Client{}, "GET", u, "", ""); n != 401 {
		t.Error("the entry worked twice", n)
	}
	state := func() (s helperState) {
		t.Helper()
		n, b := ask(c, "GET", base+"/api/state", "", "")
		if n != 200 || json.Unmarshal([]byte(b), &s) != nil {
			t.Error(n, b)
		}
		return
	}
	if s := state(); s.Key != h.cfg.Token || !strings.HasSuffix(s.Address, ":8771") || s.AMP != "none" {
		t.Error(s)
	}
	if n, _ := ask(c, "POST", base+"/api/amp", "http://evil.example", `{"user":"me","pass":"right"}`); n != 403 {
		t.Error("another site's request accepted", n)
	}
	req, _ := http.NewRequest("GET", base+"/api/state", nil)
	req.Host = "evil.example"
	if r, err := c.Do(req); err != nil || r.StatusCode != 403 {
		t.Error("another name accepted")
	}

	if n, _ := ask(c, "POST", base+"/api/amp", base, `{"user":"me","pass":"right"}`); n != 200 {
		t.Error("login refused", n)
	}
	if s := state(); s.Servers != 1 || s.AMPUser != "me" || s.AMP != "" {
		t.Error(s)
	}
	if n, b := ask(c, "POST", base+"/api/amp", base, `{"user":"other","pass":"wrong"}`); n != 400 || !strings.Contains(b, "didn't accept") {
		t.Error(n, b)
	}
	if s := state(); s.Servers != 1 || s.AMPUser != "me" {
		t.Error("a wrong login replaced the one that works", s)
	}
	saved, _ := loadHelper()
	if p, err := unprotect(saved.AMPPass); err != nil || string(p) != "right" || saved.Token != h.cfg.Token {
		t.Error("not saved", err)
	}
}

func TestHelperLocal(t *testing.T) {
	h := testHelper(t)
	rest := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("rest")) })
	ask := func(from, key, path string) (int, string) {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = from
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.local(rest).ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	key := h.cfg.Token
	if n, b := ask("127.0.0.1:5", key, "/local/hello"); n != 200 || !strings.Contains(b, version) {
		t.Error(n, b)
	}
	for _, c := range [][2]string{{"192.168.1.5:5", key}, {"100.100.1.1:5", key}, {"127.0.0.1:5", "x"}} {
		if n, _ := ask(c[0], c[1], "/local/hello"); n != 401 {
			t.Error("answered", c[0], n)
		}
	}
	if _, b := ask("192.168.1.5:5", key, "/report"); b != "rest" {
		t.Error(b)
	}
}

func TestHelperLog(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	note("Couldn't start: x")
	note("Couldn't start: x")
	note("Started version 1")
	if l := lastLines(9); len(l) != 2 || !strings.HasSuffix(l[1], "Started version 1") {
		t.Error(l)
	}
	os.WriteFile(helperLogPath(), []byte(strings.Repeat("x", 129<<10)), 0o600)
	note("fresh")
	if l := lastLines(9); len(l) != 1 {
		t.Error("the log keeps growing")
	}
	boot := time.Date(2026, 12, 31, 4, 0, 0, 0, time.Local)
	for line, want := range map[string]string{
		"2026-12-31 03:00:00 Started version 1":      " after Windows restarted",
		"2026-12-31 05:00:00 Started version 1":      ". Before that it closed without being asked to",
		"2026-12-31 03:00:00 Stopped with Windows":   "",
		"2026-12-31 05:00:00 Updated to version 1.1": "",
		"garbage": "",
	} {
		if got := whyStopped(line, boot); got != want {
			t.Errorf("%s: %q", line, got)
		}
	}
}

func TestHelperSilent(t *testing.T) {
	up := []ServiceState{{Name: "AMP", URL: "http://My-Server:8080", Up: true}}
	if s := helperSilent("http://my-server:8771", up); !strings.Contains(s, "helper isn't answering") {
		t.Error(s)
	}
	up[0].Up = false
	if s := helperSilent("http://my-server:8771", up); !strings.Contains(s, "server isn't answering") {
		t.Error(s)
	}
}
