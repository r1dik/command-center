package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Claude's website reaches this PC through Tailscale Funnel: Tailscale gives the PC an https address
// and passes what arrives there to one port on this PC. Command Center only ever adds and removes its
// own entry, on a port of that address nothing else is using.

// Funnel works on these three only.
var funnelPorts = []int{443, 8443, 10000}

// tailscaleError is a problem the user can solve. Link is a page of Tailscale's that does it.
type tailscaleError struct{ msg, link string }

func (e *tailscaleError) Error() string { return e.msg }

var tailscalePath = func() string { // tests point this elsewhere
	if d := os.Getenv("ProgramFiles"); d != "" {
		p := filepath.Join(d, "Tailscale", "tailscale.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	p, err := exec.LookPath("tailscale")
	if err != nil {
		return ""
	}
	return p
}

// tailscale runs Tailscale's own command. The text it printed comes back with an error too.
func tailscale(ctx context.Context, wait time.Duration, args ...string) (string, error) {
	exe := tailscalePath()
	if exe == "" {
		return "", &tailscaleError{"Tailscale isn't installed on this PC. Install it, sign in with the account your server uses, then press Turn on again.", "https://tailscale.com/download/windows"}
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	c := exec.CommandContext(ctx, exe, args...)
	hideWindow(c)
	c.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if len(args) > 0 && args[len(args)-1] == "--json" {
		c.Stderr = nil // warnings would spoil the JSON
	}
	err := c.Run()
	return strings.TrimSpace(out.String()), err
}

// tailscaleHost is this PC's name on the internet, such as my-pc.tail1234.ts.net.
func tailscaleHost(ctx context.Context) (string, error) {
	out, err := tailscale(ctx, 15*time.Second, "status", "--peers=false", "--json")
	var te *tailscaleError
	if errors.As(err, &te) {
		return "", err
	}
	var st struct {
		BackendState string
		Self         struct{ DNSName string }
	}
	if json.Unmarshal([]byte(out), &st) != nil {
		return "", &tailscaleError{"Tailscale isn't answering. Open it on this PC, then try again.", ""}
	}
	host := strings.ToLower(strings.TrimSuffix(st.Self.DNSName, "."))
	switch {
	case st.BackendState == "NeedsLogin" || st.BackendState == "NoState":
		return "", &tailscaleError{"Tailscale isn't signed in on this PC. Sign in, then try again.", ""}
	case st.BackendState == "Starting":
		return "", &tailscaleError{"Tailscale is still starting on this PC. Try again in a minute.", ""}
	case st.BackendState != "Running":
		return "", &tailscaleError{"Tailscale is off on this PC. Connect it, then try again.", ""}
	case !hostRe.MatchString(host):
		return "", &tailscaleError{"Tailscale has no address for this PC. Turn on MagicDNS in Tailscale, then try again.", "https://login.tailscale.com/admin/dns"}
	}
	return host, nil
}

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+ts\.net$`)

// serveConfig is the part of Tailscale's list of open ports that matters here.
type serveConfig struct {
	TCP map[string]json.RawMessage
	Web map[string]struct {
		Handlers map[string]struct{ Proxy string }
	}
	AllowFunnel map[string]bool
	Foreground  map[string]*serveConfig
}

func (c *serveConfig) uses(port int) bool {
	if c == nil {
		return false
	}
	p := fmt.Sprint(port)
	if _, ok := c.TCP[p]; ok {
		return true
	}
	for h := range c.Web {
		if strings.HasSuffix(h, ":"+p) {
			return true
		}
	}
	for _, f := range c.Foreground {
		if f.uses(port) {
			return true
		}
	}
	return false
}

// ours reports whether the main page of that port is passed on to target.
func (c *serveConfig) ours(host string, port int, target string) bool {
	return target != "" && c.Web[fmt.Sprintf("%s:%d", host, port)].Handlers["/"].Proxy == target
}

func serveStatus(ctx context.Context) (*serveConfig, error) {
	out, err := tailscale(ctx, 15*time.Second, "funnel", "status", "--json")
	var te *tailscaleError
	if errors.As(err, &te) {
		return nil, err
	}
	c := &serveConfig{}
	if err != nil || json.Unmarshal([]byte(out), c) != nil {
		return nil, &tailscaleError{"Tailscale didn't say which addresses are in use. Update Tailscale on this PC, then try again.", ""}
	}
	return c, nil
}

// funnelOn passes https://host:port on to target and returns the port. It keeps the port it had
// before if it can, because the address in Claude depends on it.
func funnelOn(ctx context.Context, host string, before int, oldTarget, target string) (int, error) {
	st, err := serveStatus(ctx)
	if err != nil {
		return 0, err
	}
	port := 0
	for _, p := range append([]int{before}, funnelPorts...) {
		if p != 0 && (!st.uses(p) || st.ours(host, p, target) || st.ours(host, p, oldTarget)) {
			port = p
			break
		}
	}
	if port == 0 {
		return 0, &tailscaleError{"Tailscale's three public ports on this PC are all in use by something else.", ""}
	}
	if st.ours(host, port, target) && st.AllowFunnel[fmt.Sprintf("%s:%d", host, port)] {
		return port, nil
	}
	out, err := tailscale(ctx, 25*time.Second, "funnel", "--bg", fmt.Sprintf("--https=%d", port), "--set-path=/", target)
	if st, e := serveStatus(ctx); e == nil && st.ours(host, port, target) && st.AllowFunnel[fmt.Sprintf("%s:%d", host, port)] {
		return port, nil
	}
	if link := tailscaleLink(out); link != "" { // it prints a page to press Enable on, once per account
		return 0, &tailscaleError{"Tailscale needs your permission once to give this PC a public address. Allow it, then press Turn on again.", link}
	}
	why := strings.TrimSpace(strings.TrimPrefix(lastLine(out), "error:"))
	if why == "" && err != nil {
		why = err.Error()
	}
	return 0, &tailscaleError{"Tailscale didn't open the address: " + why, ""}
}

// funnelOff removes the entry funnelOn made, and nothing else on that port.
func funnelOff(ctx context.Context, host string, port int, target string) error {
	st, err := serveStatus(ctx)
	if err != nil {
		return err
	}
	if !st.ours(host, port, target) {
		return nil
	}
	out, err := tailscale(ctx, 15*time.Second, "funnel", fmt.Sprintf("--https=%d", port), "--set-path=/", "off")
	if err != nil {
		return &tailscaleError{"Tailscale didn't close the address: " + lastLine(out), ""}
	}
	return nil
}

// tailscaleLink finds a page of Tailscale's own in what its command printed.
func tailscaleLink(out string) string {
	for _, w := range strings.Fields(out) {
		if u, err := url.Parse(w); err == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" && u.User == nil {
			return u.String()
		}
	}
	return ""
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	t := strings.TrimSpace(l[len(l)-1])
	if len(t) > 200 {
		t = t[:200]
	}
	return t
}
