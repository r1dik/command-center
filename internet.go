package main

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// The internet panel says whether the connection works, and if not, where it stops: at the router,
// or past it. Every two seconds one tiny packet goes to an address outside that's always up, and now
// and then one to the router and one that only gets as far as the provider. When something doesn't
// come back, all of them are asked at once. Nothing runs without the panel.

const (
	netEvery   = 2 * time.Second  // twice that in game mode, and faster while something is missing
	netPatient = time.Second      // longer than this counts as lost
	netLook    = 30 * time.Minute // the way out rarely changes
	netBar     = 2 * time.Minute  // one bar of the chart
	netBars    = 90               // three hours
	netKept    = 200              // drops kept in the file
	netDown    = 3                // rounds in a row without any answer
)

// Two companies' addresses, so trouble at one of them isn't taken for yours.
var netOutside = [2]netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("8.8.8.8")}

type echo struct {
	from    netip.Addr // who answered
	ms      float64
	ok      bool // the address itself answered
	expired bool // it got as many steps as allowed, and the one there answered
}

// Cable modems answer here, also behind a router.
var modemAddr = netip.MustParseAddr("192.168.100.1")

// ping sends one packet that may pass through this many routers, 0 for no limit.
type pingFunc func(to netip.Addr, steps int, wait time.Duration) echo

type netPath struct {
	router   netip.Addr
	modemAt  netip.Addr   // if it can be asked by address
	modem    int          // or how many steps away it is
	provider int          // 0 if it can't be seen
	first    []netip.Addr // the provider's first few routers, for its name
}

// A private address close by, between the router and the provider, is a modem that is a router too.
// Some providers use private addresses themselves, but those are milliseconds away.
func atHome(e echo) bool { return e.from.IsPrivate() && e.ms < 4 }

func findPath(ping pingFunc, router netip.Addr) netPath {
	p := netPath{router: router}
	if router != modemAddr && ping(modemAddr, 0, 300*time.Millisecond).ok {
		p.modemAt = modemAddr
	}
	for step := 2; step <= 6 && len(p.first) < 3; step++ {
		for range 2 {
			e := ping(netOutside[0], step, 800*time.Millisecond)
			if e.ok {
				return p
			}
			if !e.expired {
				continue
			}
			if p.provider == 0 && atHome(e) {
				if e.from != router {
					p.modem = step
				}
				break
			}
			if p.provider == 0 {
				p.provider = step
			}
			p.first = append(p.first, e.from)
			break
		}
	}
	return p
}

var providerWord = regexp.MustCompile(`^[a-z][a-z-]{2,20}$`)

// providerFrom makes a name out of what the provider calls its routers: a.b.example.net is Example.
func providerFrom(host string) string {
	w := strings.Split(strings.ToLower(strings.TrimSuffix(host, ".")), ".")
	i := len(w) - 2
	if i > 0 && len(w[i]) <= 3 && len(w[i+1]) == 2 { // as in .co.uk
		i--
	}
	if i < 0 || !providerWord.MatchString(w[i]) {
		return ""
	}
	return strings.ToUpper(w[i][:1]) + w[i][1:]
}

func lookUpProvider(first []netip.Addr) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for _, a := range first {
		names, _ := net.DefaultResolver.LookupAddr(ctx, a.String())
		for _, n := range names {
			if s := providerFrom(n); s != "" {
				return s
			}
		}
	}
	return ""
}

// netRound is one look. A step that wasn't asked has asked false.
type netSample struct {
	asked, ok bool
	ms        float64
}

type netRound struct {
	at                      time.Time
	cut                     bool // this PC had no way out
	lost                    bool // the packet outside didn't come back
	reach                   bool // but a second one elsewhere may have
	ms                      float64
	router, modem, provider netSample
}

type NetDrop struct {
	From int64   `json:"from"`
	Secs float64 `json:"secs"`
	Who  string  `json:"who"` // pc, router, modem, provider, or empty if it couldn't be told
}

type NetStep struct {
	Name  string  `json:"name"`
	State string  `json:"state"` // ok, bad or unknown
	MS    float64 `json:"ms"`
}

type Internet struct {
	State  string       `json:"state"` // checking, ok, slow or down
	Says   string       `json:"says"`
	Why    string       `json:"why,omitempty"`
	Since  int64        `json:"since,omitempty"` // when it went down
	Ping   float64      `json:"ping"`
	Jitter float64      `json:"jitter"`
	Loss   float64      `json:"loss"`
	Steps  []NetStep    `json:"steps"`
	Bars   [][3]float64 `json:"bars,omitempty"`  // usual ping, longest and percent lost; the last one is now. -1 is nothing known
	Drops  []NetDrop    `json:"drops"`           // the latest first
	Week   int          `json:"week"`            // how many in seven days
	Who    string       `json:"blame,omitempty"` // while it's down or slow, as in a drop
	Name   string       `json:"provider,omitempty"`
}

type netBin struct {
	slot         int64
	n, lost, got int
	sum, worst   float64
}

type netSaved struct {
	Provider string    `json:"provider,omitempty"`
	Drops    []NetDrop `json:"drops"`
}

type netWatch struct {
	mu      sync.Mutex
	saved   netSaved
	path    netPath
	pathAt  time.Time
	answers bool       // the router does answer; not all do
	rounds  []netRound // the last five minutes
	bins    []netBin
	began   time.Time // or when the PC woke up
	good    bool      // it worked since then
	down    time.Time // zero while it works
	misses  []netRound
	backs   int
	backAt  time.Time
	n       int
}

func netFile() string { return filepath.Join(dataDir(), "internet.json") }

func newNetWatch() *netWatch {
	w := &netWatch{}
	readJSON(netFile(), &w.saved)
	return w
}

// look does one round. route gives the router's address, or nothing when this PC has no way out.
func (w *netWatch) look(ping pingFunc, route func() (netip.Addr, bool), name func([]netip.Addr) string, at time.Time) {
	router, ok := route()
	if !ok {
		w.add(netRound{at: at, lost: true, cut: true})
		return
	}
	w.mu.Lock()
	if w.path.router != router { // another network
		w.path, w.pathAt, w.answers = netPath{router: router}, time.Time{}, false
	}
	path, calm, every := w.path, w.down.IsZero() && len(w.misses) == 0, w.n%5 == 0
	stale := at.Sub(w.pathAt) > netLook
	w.n++
	w.mu.Unlock()
	r := netRound{at: at}
	e := ping(netOutside[0], 0, netPatient)
	if r.lost, r.reach, r.ms = !e.ok, e.ok, e.ms; r.lost {
		e = ping(netOutside[1], 0, netPatient)
		r.reach, r.ms = e.ok, e.ms
	}
	if calm && stale && !r.lost { // only while it works
		path = findPath(ping, router)
		who := name(path.first)
		w.mu.Lock()
		if w.path, w.pathAt = path, at; who != "" && who != w.saved.Provider {
			w.saved.Provider = who
			writeJSON(netFile(), w.saved)
		}
		w.mu.Unlock()
	}
	if r.lost || every || !calm {
		var wg sync.WaitGroup
		ask := func(into *netSample, to netip.Addr, steps int) {
			if !to.IsValid() || to == netOutside[0] && steps == 0 {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				e := ping(to, steps, netPatient)
				*into = netSample{true, e.ok || e.expired, e.ms}
			}()
		}
		ask(&r.router, path.router, 0)
		if ask(&r.provider, netOutside[0], path.provider); path.modem > 0 {
			ask(&r.modem, netOutside[0], path.modem)
		} else {
			ask(&r.modem, path.modemAt, 0)
		}
		wg.Wait()
	}
	w.add(r)
}

func (w *netWatch) add(r netRound) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.answers = w.answers || r.router.ok; !w.answers {
		r.router.asked = false
	}
	if n := len(w.rounds); n == 0 || r.at.Sub(w.rounds[n-1].at) > 20*time.Second { // the PC was asleep
		w.rounds, w.misses, w.down, w.backs, w.good, w.began = nil, nil, time.Time{}, 0, false, r.at
	}
	w.rounds = append(w.rounds, r)
	for r.at.Sub(w.rounds[0].at) > 5*time.Minute {
		w.rounds = w.rounds[1:]
	}
	slot := r.at.Unix() / int64(netBar/time.Second)
	if n := len(w.bins); n == 0 || w.bins[n-1].slot != slot {
		w.bins = append(w.bins, netBin{slot: slot})
		w.bins = w.bins[max(0, len(w.bins)-netBars):]
	}
	b := &w.bins[len(w.bins)-1]
	if b.n++; r.lost {
		b.lost++
	}
	if r.reach {
		b.got++
		b.sum += r.ms
		b.worst = max(b.worst, r.ms)
		if w.misses, w.good = nil, true; w.down.IsZero() {
			return
		}
		if w.backs++; w.backs == 1 {
			w.backAt = r.at
		}
		if w.backs >= 2 {
			w.saved.Drops = append(w.saved.Drops, NetDrop{w.down.UnixMilli(), math.Round(w.backAt.Sub(w.down).Seconds()), w.blame()})
			w.saved.Drops = w.saved.Drops[max(0, len(w.saved.Drops)-netKept):]
			writeJSON(netFile(), w.saved)
			w.down, w.backs, w.pathAt = time.Time{}, 0, time.Time{}
		}
		return
	}
	w.backs = 0
	w.misses = append(w.misses, r)
	// After waking up the network needs a moment.
	if w.down.IsZero() && len(w.misses) >= netDown && (w.good || r.at.Sub(w.began) > 30*time.Second) {
		w.down = w.misses[0].at
	}
	w.misses = w.misses[max(0, len(w.misses)-netDown):]
}

// seen sums up what one step did.
type seen struct {
	ms         []float64
	bad, asked int
}

func (s *seen) mostly() bool { return s.asked > 0 && s.bad*2 > s.asked }

// steps sums up the rounds since then, and only the ones without any answer if it's for blame.
func (w *netWatch) steps(since time.Time, out bool) (router, modem, provider seen) {
	for _, r := range w.rounds {
		if r.at.Before(since) || out && r.reach {
			continue
		}
		for _, x := range []struct {
			s netSample
			t *seen
		}{{r.router, &router}, {r.modem, &modem}, {r.provider, &provider}} {
			if !x.s.asked {
				continue
			}
			if x.t.asked++; x.s.ok {
				x.t.ms = append(x.t.ms, x.s.ms)
			} else {
				x.t.bad++
			}
		}
	}
	return
}

// blame goes by every round since it went down.
func (w *netWatch) blame() string {
	router, modem, _ := w.steps(w.down, true)
	out, cut := 0, 0
	for _, r := range w.rounds {
		if r.reach || r.at.Before(w.down) {
			continue
		}
		if out++; r.cut {
			cut++
		}
	}
	switch {
	case cut*2 > out:
		return "pc"
	case router.asked == 0:
		return ""
	case router.mostly():
		return "router"
	case modem.mostly():
		return "modem"
	}
	return "provider"
}

func average(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(max(1, len(v)))
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	v = slices.Clone(v)
	slices.Sort(v)
	return v[len(v)/2]
}

func (w *netWatch) view(now time.Time) *Internet {
	w.mu.Lock()
	defer w.mu.Unlock()
	one := func(x float64) float64 { return math.Round(x*10) / 10 }
	v := &Internet{State: "ok", Says: "Working", Steps: []NetStep{}, Drops: []NetDrop{}, Name: w.saved.Provider}
	who, whose := v.Name, v.Name+"'s line"
	if who == "" {
		who, whose = "Your provider", "the line"
	}
	for i := len(w.saved.Drops) - 1; i >= 0; i-- {
		d := w.saved.Drops[i]
		if now.UnixMilli()-d.From < 7*24*3600*1000 {
			v.Week++
		}
		if len(v.Drops) < 8 {
			v.Drops = append(v.Drops, d)
		}
	}
	last, usual := now.Unix()/int64(netBar/time.Second), []float64{}
	v.Bars = make([][3]float64, netBars)
	for i := range v.Bars {
		v.Bars[i] = [3]float64{-1, -1, 0}
	}
	for _, b := range w.bins {
		i := netBars - 1 - int(last-b.slot)
		if i < 0 || i >= netBars || b.n == 0 {
			continue
		}
		v.Bars[i] = [3]float64{0, 0, math.Round(100 * float64(b.lost) / float64(b.n))}
		if b.got > 0 {
			v.Bars[i][0], v.Bars[i][1] = math.Round(b.sum/float64(b.got)), math.Round(b.worst)
			usual = append(usual, b.sum/float64(b.got))
		}
	}

	minute, jitter := []float64{}, []float64{}
	lost, lostNow, n := 0, 0, 0
	for i, r := range w.rounds {
		recent := now.Sub(r.at) <= time.Minute
		if recent {
			n++
		}
		if r.lost {
			if lost++; recent {
				lostNow++
			}
			continue
		}
		if recent {
			minute = append(minute, r.ms)
			if i > 0 && !w.rounds[i-1].lost {
				jitter = append(jitter, math.Abs(r.ms-w.rounds[i-1].ms))
			}
		}
	}
	v.Ping, v.Jitter = one(average(minute)), one(average(jitter))
	if len(w.rounds) > 0 {
		v.Loss = one(100 * float64(lost) / float64(len(w.rounds)))
	}
	since := now.Add(-time.Minute)
	if !w.down.IsZero() {
		since = w.down
	}
	router, modem, provider := w.steps(since, !w.down.IsZero())
	step := func(name string, s seen) {
		x := NetStep{name, "ok", one(median(s.ms))}
		if s.asked == 0 || len(s.ms) == 0 && w.down.IsZero() { // some don't always answer, and that's fine
			x.State = "unknown"
		} else if s.mostly() {
			x.State, x.MS = "bad", 0
		}
		v.Steps = append(v.Steps, x)
	}
	step("Router", router)
	if w.path.modem > 0 || w.path.modemAt.IsValid() {
		step("Modem", modem)
	}
	step(who, provider)
	out := NetStep{"Internet", "ok", one(median(minute))}
	if !w.down.IsZero() {
		out.State, out.MS = "bad", 0
	}
	v.Steps = append(v.Steps, out)

	switch {
	case w.down.IsZero() && (len(w.rounds) < 3 || !w.good):
		v.State, v.Says = "checking", "Checking"
	case !w.down.IsZero():
		v.State, v.Since, v.Who = "down", w.down.UnixMilli(), w.blame()
		switch v.Who {
		case "pc":
			v.Says, v.Why = "This PC isn't connected", "Windows has no way out to the network. Check the cable or the Wi-Fi."
		case "router":
			v.Says, v.Why = "Your router isn't answering", "The trouble is at home, between this PC and the router."
		case "modem":
			v.Says, v.Why = "Your modem isn't answering", "Your router is fine. Check the modem's power and cables."
		case "provider":
			v.Says, v.Why = who+" is down", "Your router is fine, so it's the modem or "+whose+"."
			if modem.asked > 0 {
				v.Why = "Your router and modem both answer, so it's past them."
			}
		default:
			v.Says, v.Why = "No internet", "Nothing outside answers."
		}
	case n >= 12:
		avg, base, part := average(minute), median(usual), float64(lostNow)/float64(n)
		slow := len(usual) >= 3 && avg > base*2 && avg > base+40
		if part < .07 && !slow {
			break
		}
		v.State = "slow"
		if v.Says = fmt.Sprintf("Losing %.0f%% of packets", 100*part); part < .07 {
			v.Says = fmt.Sprintf("Slow: %.0f ms, usually %.0f", avg, base)
		}
		if near := average(router.ms); router.bad > 1 && float64(router.bad)/float64(router.asked) >= part/2 || near > 20 && near > avg/3 {
			v.Who, v.Why = "router", "It's already bad between this PC and your router."
		} else {
			v.Who, v.Why = "provider", "Your router answers fine, so it's past there. A big download at home can do this too."
		}
	}
	return v
}

func (a *App) setInternet(v *Internet) {
	vals := map[string]float64{}
	if v != nil && v.State != "checking" && v.State != "down" {
		vals["net.ping"], vals["net.loss"] = v.Ping, v.Loss
	}
	a.setSlow("net.", vals)
	a.mu.Lock()
	defer a.mu.Unlock()
	was := a.state.Internet
	a.state.Internet = v
	if v != nil && (was == nil || was.State != v.State) { // don't wait for the next tick
		a.send(event("state", a.state))
	}
}

func (a *App) internetLoop() {
	var w *netWatch
	for {
		began, pause := time.Now(), 3*time.Second
		if a.hasPanel("internet") {
			if w == nil {
				w = newNetWatch()
			}
			w.look(pingOnce, defaultRoute, lookUpProvider, began)
			v := w.view(time.Now())
			a.setInternet(v)
			a.mu.Lock()
			gaming := a.state.Gaming
			a.mu.Unlock()
			if pause = netEvery; len(w.misses) > 0 || v.State == "down" {
				pause /= 2
			} else if gaming {
				pause *= 2
			}
			pause = max(200*time.Millisecond, pause-time.Since(began))
		} else if w != nil {
			w = nil
			a.setInternet(nil)
		}
		select {
		case <-a.quit:
			return
		case <-time.After(pause):
		}
	}
}
