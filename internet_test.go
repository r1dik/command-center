package main

import (
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// home is a made-up network: this PC, a router, a cable modem, the provider and the internet.
type home struct {
	cut, router, modem, line bool // what's broken
	quiet                    bool // the router never answers pings
	twice                    bool // the modem is a router too
	lose                     int  // one in so many packets gets lost past the router
	slow                     float64
	n                        int
	at                       time.Time
}

var homeRouter, homeModem = netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("10.0.0.1")

func (h *home) route() (netip.Addr, bool) { return homeRouter, !h.cut }
func (h *home) name(first []netip.Addr) string {
	return map[bool]string{true: "Example"}[len(first) > 0]
}

func (h *home) ping(to netip.Addr, steps int, _ time.Duration) echo {
	if h.cut || h.router {
		return echo{}
	}
	if to == homeRouter {
		return echo{from: to, ms: .4, ok: !h.quiet}
	}
	if to == modemAddr {
		return echo{from: to, ms: .9, ok: !h.modem && !h.twice}
	}
	hops := []echo{{from: homeRouter, ms: .5}}
	if h.twice {
		hops = append(hops, echo{from: homeModem, ms: 1})
	}
	for _, a := range []string{"10.9.0.1", "203.0.113.1", "203.0.113.9"} { // the first one private, but far
		hops = append(hops, echo{from: netip.MustParseAddr(a), ms: 9})
	}
	if steps == 1 || h.twice && steps == 2 && !h.modem {
		e := hops[steps-1]
		e.expired = true
		return e
	}
	if h.modem || h.line {
		return echo{}
	}
	if steps > 0 && steps <= len(hops) {
		e := hops[steps-1]
		e.expired = true
		return e
	}
	if h.n++; h.lose > 0 && h.n%h.lose == 0 {
		return echo{}
	}
	return echo{from: to, ms: 12 + h.slow, ok: true}
}

func (h *home) run(w *netWatch, rounds int) *Internet {
	for range rounds {
		w.look(h.ping, h.route, h.name, h.at)
		h.at = h.at.Add(2 * time.Second)
	}
	return w.view(h.at)
}

func TestInternet(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	h := &home{at: time.Now().Add(-time.Hour)}
	w := newNetWatch()
	if v := h.run(w, 2); v.State != "checking" {
		t.Error("too sure after two rounds:", v.Says)
	}
	v := h.run(w, 60)
	if v.State != "ok" || v.Ping != 12 || v.Jitter != 0 || v.Loss != 0 || v.Name != "Example" || len(v.Steps) != 4 || len(v.Drops) != 0 {
		t.Fatalf("working: %+v", v)
	}
	if w.path.modemAt != modemAddr || w.path.modem != 0 || w.path.provider != 2 {
		t.Errorf("the way out: %+v", w.path)
	}
	if v.Bars[netBars-1][0] != 12 || v.Bars[0][0] != -1 {
		t.Error("bars", v.Bars[0], v.Bars[netBars-1])
	}

	for _, c := range []struct {
		who, says, why string
		set            func(*home, bool)
	}{
		{"provider", "Example is down", "Your router and modem both answer", func(h *home, on bool) { h.line = on }},
		{"modem", "Your modem isn't", "Your router is fine", func(h *home, on bool) { h.modem = on }},
		{"router", "Your router isn't", "at home", func(h *home, on bool) { h.router = on }},
		{"pc", "This PC isn't", "cable", func(h *home, on bool) { h.cut = on }},
	} {
		c.set(h, true)
		if v = h.run(w, 2); v.State == "down" {
			t.Error(c.who, "down after two rounds")
		}
		v = h.run(w, 20)
		if v.State != "down" || v.Who != c.who || !strings.HasPrefix(v.Says, c.says) || !strings.Contains(v.Why, c.why) || v.Since == 0 {
			t.Errorf("%s: %s %s, %s. %s", c.who, v.State, v.Who, v.Says, v.Why)
		}
		for _, s := range v.Steps {
			bad := s.Name == "Internet" || s.Name == "Router" && c.who == "router" || s.Name == "Modem" && (c.who == "modem" || c.who == "router") || s.Name == "Example" && c.who != "pc"
			if (s.State == "bad") != bad {
				t.Errorf("%s: %s is %s", c.who, s.Name, s.State)
			}
		}
		c.set(h, false)
		v = h.run(w, 60)
		if v.State != "ok" || len(v.Drops) == 0 || v.Drops[0].Who != c.who || math.Abs(v.Drops[0].Secs-44) > 3 {
			t.Errorf("%s, back: %s %+v", c.who, v.State, v.Drops)
		}
	}
	if v.Week != 4 {
		t.Error("drops in a week:", v.Week)
	}
	if again := newNetWatch().view(h.at); again.State != "checking" || len(again.Drops) != 4 || again.Name != "Example" {
		t.Errorf("after a restart: %+v", again)
	}

	// Asleep for an hour, and the network needs a few seconds.
	h.at = h.at.Add(time.Hour)
	h.cut = true
	h.run(w, 5)
	h.cut = false
	if v = h.run(w, 40); v.State != "ok" || v.Week != 4 {
		t.Error("waking up counted as a drop:", v.State, v.Week)
	}
	h.lose = 6
	if v = h.run(w, 60); v.State != "slow" || v.Who != "provider" || !strings.Contains(v.Says, "Losing") {
		t.Errorf("losing packets: %s %s, %s", v.State, v.Who, v.Says)
	}
	h.lose, h.slow = 0, 130
	if v = h.run(w, 200); v.State != "ok" && v.State != "slow" {
		t.Error(v.State)
	}
}

func TestInternetHomes(t *testing.T) {
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	// A router that never answers can't be blamed.
	h := &home{at: time.Now(), quiet: true}
	w := newNetWatch()
	if v := h.run(w, 40); v.Steps[0].State != "unknown" || v.State != "ok" {
		t.Errorf("a quiet router: %+v", v)
	}
	h.line = true
	if v := h.run(w, 10); v.State != "down" || v.Who == "router" || v.Steps[0].State != "unknown" {
		t.Errorf("a quiet router, down: %+v", v)
	}
	// A modem that is a router too.
	h = &home{at: time.Now(), twice: true}
	w = newNetWatch()
	h.run(w, 10)
	if w.path.modem != 2 || w.path.provider != 3 || w.path.modemAt.IsValid() {
		t.Errorf("two routers: %+v", w.path)
	}
	h.modem = true
	if v := h.run(w, 10); v.Who != "modem" {
		t.Errorf("two routers, modem off: %s", v.Who)
	}
	// Slow from one minute to the next.
	h = &home{at: time.Now()}
	w = newNetWatch()
	h.run(w, 400)
	h.slow = 90
	if v := h.run(w, 40); v.State != "slow" || v.Says != "Slow: 102 ms, usually 12" || v.Who != "provider" {
		t.Errorf("slow: %s, %s %s", v.State, v.Says, v.Who)
	}
	for host, want := range map[string]string{"po-1-2.rur01.town.mi.example.net.": "Example", "core1.isp-name.co.uk.": "Isp-name", "x.rr.com.": "", "1.2.3.4": "", "localhost": "", "": ""} {
		if got := providerFrom(host); got != want {
			t.Errorf("%q is from %q, want %q", host, got, want)
		}
	}
}
