package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Old School RuneScape accounts, read from the files RuneLite's Account Data Exporter plugin keeps.
// It only reads those files, never the game or RuneLite itself. A file is read again only when it
// changed. Goals live in osrs.json, and what's needed to compare days in osrs-days.json.

const (
	osrsLiveFor  = 3 * time.Minute // the plugin writes at least every 2 minutes while logged in
	osrsKeepDays = 400
	osrsKeepBags = 9 // days of item counts, for the week's gains and losses
	osrsMaxFile  = 16 << 20
)

var osrsPricesURL = "https://prices.runescape.wiki/api/v2/osrs" // the OSRS Wiki's

// ---- the plugin's file ----

type osrsItem struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Price    int64  `json:"price"`
}

type osrsBag struct {
	Loaded bool       `json:"loaded"` // also when it's the plugin's own copy from the last time it was open
	Seen   int64      `json:"lastSeenTimestamp"`
	Items  []osrsItem `json:"items"`
}

type osrsTier struct {
	Complete bool `json:"complete"`
	AllDone  bool `json:"allTasksDone"`
	Done     int  `json:"tasksCompleted"`
	Total    int  `json:"tasksTotal"`
}

type osrsRegion struct {
	Name   string   `json:"name"`
	Easy   osrsTier `json:"easy"`
	Medium osrsTier `json:"medium"`
	Hard   osrsTier `json:"hard"`
	Elite  osrsTier `json:"elite"`
}

type osrsTask struct {
	Name      string `json:"name"`
	Completed bool   `json:"completed"`
}

type osrsExport struct {
	Timestamp int64  `json:"timestamp"`
	RSN       string `json:"rsn"`
	Combat    int    `json:"combatLevel"`
	Total     int    `json:"totalLevel"`
	XP        int64  `json:"totalXp"`
	Kind      string `json:"accountTypeName"`
	Value     int64  `json:"knownAccountValueWithGeEstimate"`
	Skills    map[string]struct {
		Level int   `json:"level"`
		XP    int64 `json:"xp"`
	} `json:"skills"`
	Inventory osrsBag `json:"inventory"`
	Equipment osrsBag `json:"equipment"`
	Bank      osrsBag `json:"bank"`
	Quests    *struct {
		Finished int `json:"finished"`
		Total    int `json:"total"`
		Entries  []struct{ Name, State string }
	} `json:"quests"`
	Diaries *struct {
		Regions []osrsRegion `json:"regions"`
	} `json:"achievementDiaries"`
	Combats *struct {
		Completed int `json:"completed"`
		Total     int `json:"total"`
		Tiers     []struct {
			Name      string     `json:"name"`
			Completed int        `json:"completed"`
			Total     int        `json:"total"`
			Tasks     []osrsTask `json:"tasks"`
		} `json:"tiers"`
	} `json:"combatAchievements"`
	Slayer *struct {
		Points int `json:"points"`
		Task   struct {
			Has    bool   `json:"hasTask"`
			Name   string `json:"name"`
			Boss   string `json:"bossName"`
			Remain int    `json:"amountRemaining"`
		} `json:"currentTask"`
	} `json:"slayer"`
}

func (e *osrsExport) at() time.Time { return time.UnixMilli(e.Timestamp) }

func (e *osrsExport) bags() []osrsBag { return []osrsBag{e.Bank, e.Inventory, e.Equipment} }

func (e *osrsExport) have(name string) (n int64) {
	for _, b := range e.bags() {
		for _, i := range b.Items {
			if osrsKey(i.Name) == osrsKey(name) {
				n += i.Quantity
			}
		}
	}
	return n
}

func (e *osrsExport) coins() int64 { return e.have("Coins") + 1000*e.have("Platinum token") }

func osrsKey(s string) string { return slugRe.ReplaceAllString(strings.ToLower(s), "") }

// ---- goals, set by the user or by Claude ----

// osrsPart is one thing a goal needs. Skill, Quest, Item, Diary, Tier and Buy tick themselves off
// from the export. A part with only a Text is ticked by hand.
type osrsPart struct {
	Skill string `json:"skill,omitempty"`
	Level int    `json:"level,omitempty"`
	Quest string `json:"quest,omitempty"`
	Item  string `json:"item,omitempty"`
	Count int64  `json:"count,omitempty"`
	Diary string `json:"diary,omitempty"` // region, with Tier; Tier alone is a combat achievement tier
	Tier  string `json:"tier,omitempty"`
	Task  string `json:"task,omitempty"` // a combat achievement
	Buy   string `json:"buy,omitempty"`  // an item to save up for: done once it's owned
	Text  string `json:"text,omitempty"` // shown instead of the usual words
	Done  bool   `json:"done,omitempty"` // only for parts ticked by hand
}

type osrsGoal struct {
	ID    string     `json:"id"`
	Title string     `json:"title"`
	Note  string     `json:"note,omitempty"`
	Group string     `json:"group,omitempty"` // goals with one go in the checklist, the rest get a bar on top
	Parts []osrsPart `json:"parts,omitempty"`
	Done  bool       `json:"done,omitempty"` // only for goals without parts
}

type osrsChore struct {
	Category string     `json:"category"`
	Title    string     `json:"title"`
	Note     string     `json:"note,omitempty"`
	Steps    []osrsPart `json:"steps,omitempty"`
}

// osrsWheel draws a category, then waits for Accept or Veto.
type osrsWheel struct {
	Categories []string    `json:"categories"`
	Active     *osrsChore  `json:"active,omitempty"`
	Offer      *osrsChore  `json:"offer,omitempty"`  // without a title there's no task in that category yet
	Wanted     string      `json:"wanted,omitempty"` // an accepted category that Claude should write a task for
	Pool       []osrsChore `json:"pool,omitempty"`
	Log        []string    `json:"log,omitempty"`
}

type osrsWish struct {
	Item string `json:"item"`
	Note string `json:"note,omitempty"`
}

type osrsAccount struct {
	Name   string     `json:"name"`
	Goals  []osrsGoal `json:"goals,omitempty"`
	Wishes []osrsWish `json:"wishes,omitempty"`
	Wheel  *osrsWheel `json:"wheel,omitempty"`
	Pick   bool       `json:"pick,omitempty"` // shows the button that picks something to do
}

type osrsPlan struct {
	Folder   string        `json:"folder,omitempty"` // empty: where RuneLite keeps it
	Accounts []osrsAccount `json:"accounts"`
}

func (p *osrsPlan) find(name string) *osrsAccount {
	for i := range p.Accounts {
		if strings.EqualFold(p.Accounts[i].Name, name) {
			return &p.Accounts[i]
		}
	}
	return nil
}

// ---- what the page shows ----

type osrsPartView struct {
	Text string  `json:"text"`
	Left string  `json:"left,omitempty"`
	Pct  float64 `json:"pct"`
	Done bool    `json:"done"`
	Hand bool    `json:"hand,omitempty"`
}

type osrsGoalView struct {
	ID    string         `json:"id"`
	Title string         `json:"title"`
	Note  string         `json:"note,omitempty"`
	Group string         `json:"group,omitempty"`
	Pct   float64        `json:"pct"`
	Done  bool           `json:"done"`
	Hand  bool           `json:"hand,omitempty"`
	Parts []osrsPartView `json:"parts,omitempty"`
}

type osrsMove struct {
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Value    int64  `json:"value"`
}

type osrsDayView struct {
	Day   string `json:"day"`
	Value int64  `json:"value"`
}

type osrsSession struct {
	Skill  string  `json:"skill"`
	Level  int     `json:"level"`
	Rate   float64 `json:"rate"`          // XP an hour, in that skill
	ETA    float64 `json:"eta,omitempty"` // seconds to the next level
	Gained int64   `json:"gained"`        // in all skills since logging in
}

type osrsWishView struct {
	Item  string `json:"item"`
	Note  string `json:"note,omitempty"`
	Price int64  `json:"price,omitempty"`
	Owned bool   `json:"owned,omitempty"`
}

type osrsNear struct {
	Name string `json:"name"`
	Done int    `json:"done"`
	Of   int    `json:"of"`
}

type osrsWheelView struct {
	Categories []string       `json:"categories"`
	Active     *osrsGoalView  `json:"active,omitempty"`
	Offer      *osrsChore     `json:"offer,omitempty"`
	Wanted     string         `json:"wanted,omitempty"`
	Pool       []osrsPoolView `json:"pool,omitempty"`
}

type osrsPoolView struct {
	Category string `json:"category"`
	Title    string `json:"title"`
}

type osrsView struct {
	Name       string         `json:"name"`
	Kind       string         `json:"kind,omitempty"`
	Missing    bool           `json:"missing,omitempty"` // it has goals, but no export yet
	Live       bool           `json:"live"`
	Seen       int64          `json:"seen"`
	Combat     int            `json:"combat"`
	Total      int            `json:"total"`
	Today      int64          `json:"today"`
	Week       int64          `json:"week"`
	WeekFrom   string         `json:"weekFrom,omitempty"` // when it hasn't been watched for a week yet
	Coins      int64          `json:"coins"`
	Value      int64          `json:"value,omitempty"`
	BankSeen   int64          `json:"bankSeen,omitempty"`
	Days       []osrsDayView  `json:"days,omitempty"`
	Moves      []osrsMove     `json:"moves,omitempty"`
	MovesFrom  string         `json:"movesFrom,omitempty"`
	Quests     [2]int         `json:"quests"`
	Diaries    [2]int         `json:"diaries"`
	Combats    [2]int         `json:"combats"`
	Slayer     string         `json:"slayer,omitempty"`
	Session    *osrsSession   `json:"session,omitempty"`
	Goals      []osrsGoalView `json:"goals"`
	Wishes     []osrsWishView `json:"wishes,omitempty"`
	NearDiary  []osrsNear     `json:"nearDiary,omitempty"`
	NearTasks  []string       `json:"nearTasks,omitempty"`
	NearTier   string         `json:"nearTier,omitempty"`
	PointsLeft int            `json:"pointsLeft,omitempty"` // to the next combat achievement reward
	PointsFor  string         `json:"pointsFor,omitempty"`
	Wheel      *osrsWheelView `json:"wheel,omitempty"`
	Pick       bool           `json:"pick,omitempty"`
}

type osrsState struct {
	Accounts []osrsView `json:"accounts"`
	Note     string     `json:"note,omitempty"`
}

// ---- XP ----

// osrsXP is the XP a level starts at.
func osrsXP(level int) int64 {
	sum := 0.0
	for l := 1; l < level; l++ {
		sum += math.Floor(float64(l) + 300*math.Pow(2, float64(l)/7))
	}
	return int64(sum / 4)
}

func osrsLevel(xp int64) int {
	l := 1
	for l < 99 && xp >= osrsXP(l+1) {
		l++
	}
	return l
}

func osrsShort(n int64) string {
	f := float64(n)
	switch {
	case n < 0:
		return "-" + osrsShort(-n)
	case n >= 999_500_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", f/1e9), ".0") + "B"
	case n >= 999_500:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", f/1e6), ".0") + "M"
	case n >= 1000:
		return fmt.Sprintf("%.0fk", f/1e3)
	}
	return fmt.Sprint(n)
}

// ---- goals against an export ----

var osrsTiers = []string{"Easy", "Medium", "Hard", "Elite", "Master", "Grandmaster"} // worth 1 to 6 points

func (r osrsRegion) tier(name string) (osrsTier, bool) {
	switch strings.ToLower(name) {
	case "easy":
		return r.Easy, true
	case "medium":
		return r.Medium, true
	case "hard":
		return r.Hard, true
	case "elite":
		return r.Elite, true
	}
	return osrsTier{}, false
}

func share(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	return math.Floor(1000*math.Max(0, math.Min(1, float64(a)/float64(b)))) / 10
}

func (p osrsPart) byHand() bool {
	return p.Skill == "" && p.Quest == "" && p.Item == "" && p.Diary == "" && p.Tier == "" && p.Task == "" && p.Buy == ""
}

const osrsUnknown = "not in the export" // misspelled, or newer than the plugin

func (p osrsPart) view(e *osrsExport, price func(string) int64) osrsPartView {
	v := osrsPartView{Text: p.Text}
	name := func(s string) {
		if v.Text == "" {
			v.Text = s
		}
	}
	switch {
	case p.byHand():
		v.Hand, v.Done = true, p.Done
	case p.Skill != "":
		name(fmt.Sprintf("%s %d", p.Skill, p.Level))
		if e != nil {
			for k, s := range e.Skills {
				if osrsKey(k) == osrsKey(p.Skill) {
					want := osrsXP(p.Level)
					if v.Done = s.XP >= want; !v.Done {
						v.Pct, v.Left = share(s.XP, want), fmt.Sprintf("now %d, %s XP to go", s.Level, osrsShort(want-s.XP))
					}
				}
			}
		}
	case p.Quest != "":
		name(p.Quest)
		if e != nil && e.Quests != nil {
			v.Left = osrsUnknown
			for _, q := range e.Quests.Entries {
				if osrsKey(q.Name) == osrsKey(p.Quest) {
					v.Left = ""
					if v.Done = q.State == "FINISHED"; !v.Done && q.State == "IN_PROGRESS" {
						v.Left = "started"
					}
				}
			}
		}
	case p.Task != "":
		name(p.Task)
		if e != nil && e.Combats != nil {
			v.Left = osrsUnknown
			for _, t := range e.Combats.Tiers {
				for _, k := range t.Tasks {
					if osrsKey(k.Name) == osrsKey(p.Task) {
						v.Left, v.Done = "", v.Done || k.Completed
					}
				}
			}
		}
	case p.Diary != "":
		name(p.Diary + " " + strings.ToLower(p.Tier))
		if e != nil && e.Diaries != nil {
			for _, r := range e.Diaries.Regions {
				if t, ok := r.tier(p.Tier); ok && osrsKey(r.Name) == osrsKey(p.Diary) {
					if v.Done = t.Complete || t.AllDone; !v.Done && t.Total > 0 {
						v.Pct, v.Left = share(int64(t.Done), int64(t.Total)), fmt.Sprintf("%d of %d", t.Done, t.Total)
					}
				}
			}
		}
	case p.Tier != "":
		name(p.Tier + " combat achievements")
		if e != nil {
			if have, need := e.points(p.Tier); need > 0 {
				if v.Done = have >= need; !v.Done {
					v.Pct, v.Left = share(int64(have), int64(need)), fmt.Sprintf("%d of %d points", have, need)
				}
			}
		}
	case p.Buy != "":
		name(p.Buy)
		if e != nil {
			if v.Done = e.have(p.Buy) > 0; !v.Done {
				if c, cost := e.coins(), price(p.Buy); cost > 0 {
					v.Pct = share(c, cost)
					if v.Left = osrsShort(cost-c) + " short"; c >= cost {
						v.Left = "you can afford it, " + osrsShort(cost)
					}
				}
			}
		}
	default:
		want := max(1, p.Count)
		if want == 1 {
			name(p.Item)
		} else {
			name(fmt.Sprintf("%s × %d", p.Item, want))
		}
		if e != nil {
			n := e.have(p.Item)
			if v.Done = n >= want; !v.Done && want > 1 {
				v.Pct, v.Left = share(n, want), fmt.Sprintf("%d of %d", n, want)
			}
		}
	}
	if v.Done {
		v.Pct, v.Left = 100, ""
	}
	return v
}

// points gives the combat achievement points so far, and those the reward for a tier takes: every
// task up to and including that tier is worth.
func (e *osrsExport) points(tier string) (have, need int) {
	if e.Combats == nil {
		return 0, 0
	}
	past := false
	for _, t := range e.Combats.Tiers {
		each := slices.Index(osrsTiers, t.Name) + 1
		have += t.Completed * each
		if !past {
			need += t.Total * each
		}
		past = past || strings.EqualFold(t.Name, tier)
	}
	if !past {
		need = 0
	}
	return have, need
}

func (g osrsGoal) view(e *osrsExport, price func(string) int64) osrsGoalView {
	v := osrsGoalView{ID: g.ID, Title: g.Title, Note: g.Note, Group: g.Group}
	if len(g.Parts) == 0 {
		v.Hand = true
		if v.Done = g.Done; v.Done {
			v.Pct = 100
		}
		return v
	}
	v.Done = true
	for _, p := range g.Parts {
		pv := p.view(e, price)
		v.Parts = append(v.Parts, pv)
		v.Pct += pv.Pct
		v.Done = v.Done && pv.Done
	}
	v.Pct = math.Min(100, math.Floor(10*v.Pct/float64(len(g.Parts)))/10)
	return v
}

// ---- days ----

type osrsDay struct {
	Day   string           `json:"day"`
	First int64            `json:"first"` // XP when this day was first seen; only used when there's no earlier day
	XP    int64            `json:"xp"`
	Value int64            `json:"value,omitempty"`
	Items map[string]int64 `json:"items,omitempty"` // by name: a noted item has another id
}

type osrsLedger struct {
	Days  []osrsDay        `json:"days"`
	Costs map[string]int64 `json:"costs"` // also of items that are gone since
}

func dayOf(t time.Time) string { return t.Format("2006-01-02") }

func (l *osrsLedger) add(e *osrsExport) {
	day := dayOf(e.at())
	n := len(l.Days)
	if n > 0 && l.Days[n-1].Day > day {
		return // an old copy was put back, or the clock changed
	}
	if n == 0 || l.Days[n-1].Day != day {
		l.Days = append(l.Days, osrsDay{Day: day, First: e.XP})
		n++
	}
	d := &l.Days[n-1]
	d.XP = max(d.XP, e.XP)
	if e.Bank.Loaded && e.Inventory.Loaded && e.Equipment.Loaded {
		d.Value, d.Items = e.Value, map[string]int64{}
		if l.Costs == nil {
			l.Costs = map[string]int64{}
		}
		for _, b := range e.bags() {
			for _, i := range b.Items {
				if i.Quantity > 0 {
					d.Items[i.Name] += i.Quantity
					if i.Price > 0 {
						l.Costs[i.Name] = i.Price
					}
				}
			}
		}
	}
	if n > osrsKeepDays {
		l.Days = append([]osrsDay(nil), l.Days[n-osrsKeepDays:]...)
	}
	used := map[string]bool{}
	for i := range l.Days {
		if len(l.Days)-i > osrsKeepBags {
			l.Days[i].Items = nil
		}
		for name := range l.Days[i].Items {
			used[name] = true
		}
	}
	for name := range l.Costs {
		if !used[name] {
			delete(l.Costs, name)
		}
	}
}

// gained is the XP since the end of the last day before from. When nothing that old is known it
// counts from the first thing that is, and says which day that was.
func (l *osrsLedger) gained(from string) (int64, string) {
	if len(l.Days) == 0 || l.Days[len(l.Days)-1].Day < from {
		return 0, ""
	}
	last := l.Days[len(l.Days)-1].XP
	for i := len(l.Days) - 1; i >= 0; i-- {
		if l.Days[i].Day < from {
			return last - l.Days[i].XP, ""
		}
	}
	first := l.Days[0]
	return last - first.First, first.Day
}

// moves compares the items with those a week ago, or as far back as is known.
func (l *osrsLedger) moves(from string) (out []osrsMove, since string) {
	var now, then *osrsDay
	for i := range l.Days {
		if d := &l.Days[i]; d.Items != nil {
			if now = d; then == nil || d.Day <= from {
				then = d
			}
		}
	}
	if now == nil || now == then {
		return nil, ""
	}
	names := map[string]bool{}
	for name := range now.Items {
		names[name] = true
	}
	for name := range then.Items {
		names[name] = true
	}
	for name := range names {
		if n := now.Items[name] - then.Items[name]; n != 0 {
			out = append(out, osrsMove{name, n, n * l.Costs[name]})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := math.Abs(float64(out[i].Value)), math.Abs(float64(out[j].Value))
		return a > b || a == b && out[i].Name < out[j].Name
	})
	var up, down int
	out = slices.DeleteFunc(out, func(m osrsMove) bool {
		n := &up
		if m.Value < 0 {
			n = &down
		}
		*n++
		return m.Value == 0 || *n > 4
	})
	return out, then.Day
}

// ---- the time since logging in ----

type osrsMoment struct {
	at     time.Time
	xp     int64
	skills map[string]int64
}

type osrsRun []osrsMoment

func (r osrsRun) add(e *osrsExport) osrsRun {
	m := osrsMoment{e.at(), e.XP, map[string]int64{}}
	for k, s := range e.Skills {
		m.skills[k] = s.XP
	}
	if n := len(r); n > 0 {
		gap := m.at.Sub(r[n-1].at)
		if gap <= 0 {
			return r
		}
		if gap > osrsLiveFor || m.xp < r[n-1].xp {
			return osrsRun{m}
		}
		if n > 1 && m.at.Sub(r[n-2].at) < 20*time.Second { // a reading every 20 seconds is plenty
			r[n-1] = m
			return r
		}
		for len(r) > 2 && m.at.Sub(r[1].at) > 35*time.Minute { // the first one stays, for the total
			r = append(r[:1], r[2:]...)
		}
	}
	return append(r, m)
}

// session works out the speed over the last half hour, in the skill that gained most lately.
func (r osrsRun) session(e *osrsExport) *osrsSession {
	if len(r) == 0 {
		return nil
	}
	now := r[len(r)-1]
	s := &osrsSession{Gained: now.xp - r[0].xp}
	back := func(d time.Duration) osrsMoment {
		for _, m := range r {
			if now.at.Sub(m.at) <= d {
				return m
			}
		}
		return now
	}
	was, best := back(10*time.Minute), int64(0)
	for _, k := range skillNames(e) {
		// Hitpoints comes along with every other combat skill, so it's only named on its own.
		if n := now.skills[k] - was.skills[k]; n > best && (k != "Hitpoints" || best == 0) || n > 0 && s.Skill == "Hitpoints" {
			s.Skill, best = k, n
		}
	}
	if s.Skill == "" {
		return s
	}
	from := back(30 * time.Minute)
	took := now.at.Sub(from.at)
	s.Level = osrsLevel(now.skills[s.Skill])
	if took < 2*time.Minute { // too short to say
		return s
	}
	s.Rate = math.Round(float64(now.skills[s.Skill]-from.skills[s.Skill]) / took.Hours())
	if s.Level < 99 && s.Rate > 0 {
		s.ETA = math.Round(float64(osrsXP(s.Level+1)-now.skills[s.Skill]) / s.Rate * 3600)
	}
	return s
}

func skillNames(e *osrsExport) []string {
	ks := make([]string, 0, len(e.Skills))
	for k := range e.Skills {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// ---- prices ----

// osrsPrices asks the Wiki for the prices of wished items. It sends nothing about the accounts:
// it fetches the whole list, as the Wiki asks.
type osrsPrices struct {
	ids  map[string]int
	cost map[string]int64
	at   time.Time
}

func osrsFetch(client *http.Client, path string, out any) error {
	req, err := http.NewRequest("GET", osrsPricesURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Command Center dashboard, item prices ("+repo+")")
	r, err := client.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("the Wiki answered with error %d", r.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(out)
}

// fetch gets what's missing for these items. Names it doesn't know stay without a price.
func (p osrsPrices) fetch(client *http.Client, names []string) (osrsPrices, error) {
	next := osrsPrices{map[string]int{}, map[string]int64{}, time.Now()}
	missing := false
	for _, n := range names {
		id, ok := p.ids[osrsKey(n)]
		next.ids[osrsKey(n)] = id
		missing = missing || !ok
	}
	if missing {
		var all []struct {
			ID   int
			Name string
		}
		if err := osrsFetch(client, "/mapping", &all); err != nil {
			return p, err
		}
		for _, i := range all {
			if _, ok := next.ids[osrsKey(i.Name)]; ok {
				next.ids[osrsKey(i.Name)] = i.ID
			}
		}
	}
	var latest struct {
		Data map[int]struct{ High, Low *float64 }
	}
	if err := osrsFetch(client, "/latest", &latest); err != nil {
		return p, err
	}
	for k, id := range next.ids {
		q := latest.Data[id]
		if q.High != nil { // what buying at once costs
			next.cost[k] = int64(*q.High)
		} else if q.Low != nil {
			next.cost[k] = int64(*q.Low)
		}
	}
	return next, nil
}

// ---- keeping it up to date ----

type osrsWatch struct {
	mu     sync.Mutex
	plan   osrsPlan
	ledger map[string]*osrsLedger
	stamps map[string]time.Time
	seen   map[string]*osrsExport
	runs   map[string]osrsRun
	prices osrsPrices
	asked  time.Time
	dirty  bool
	saved  time.Time
	sent   string
	last   osrsState
	ready  bool
}

func osrsPlanPath() string { return filepath.Join(dataDir(), "osrs.json") }
func osrsDaysPath() string { return filepath.Join(dataDir(), "osrs-days.json") }

func osrsHome() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".runelite", "account-data-exporter")
}

func (w *osrsWatch) load() {
	if w.ready {
		return
	}
	w.ready = true
	w.ledger, w.stamps, w.seen, w.runs = map[string]*osrsLedger{}, map[string]time.Time{}, map[string]*osrsExport{}, map[string]osrsRun{}
	for path, v := range map[string]any{osrsPlanPath(): &w.plan, osrsDaysPath(): &w.ledger} {
		if err := readJSON(path, v); err != nil && !errors.Is(err, os.ErrNotExist) {
			os.Rename(path, path+".broken") // kept, so nothing the user wrote is lost
		}
	}
	for k, l := range w.ledger {
		if l == nil {
			delete(w.ledger, k)
		}
	}
	if w.ledger == nil {
		w.ledger = map[string]*osrsLedger{}
	}
}

func (w *osrsWatch) folder() string {
	if w.plan.Folder != "" {
		return w.plan.Folder
	}
	return osrsHome()
}

// look reads the files that changed since the last look.
func (w *osrsWatch) look() (note string) {
	dir := w.folder()
	files, err := os.ReadDir(dir)
	if err != nil {
		return "Install the Account Data Exporter plugin in RuneLite and log in. Your accounts show up here by themselves."
	}
	for _, f := range files {
		name := f.Name()
		if f.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".json") || strings.EqualFold(name, "latest.json") {
			continue // latest.json is a copy of whichever account played last
		}
		st, err := f.Info()
		if err != nil || st.Size() > osrsMaxFile || st.ModTime().Equal(w.stamps[name]) {
			continue
		}
		var e osrsExport
		if readJSON(filepath.Join(dir, name), &e) != nil || e.RSN == "" || e.Timestamp <= 0 {
			if time.Since(st.ModTime()) > time.Minute { // it isn't being written, so it won't get better
				w.stamps[name] = st.ModTime()
			}
			continue
		}
		w.stamps[name] = st.ModTime()
		k := strings.ToLower(e.RSN)
		if old := w.seen[k]; old != nil && old.Timestamp > e.Timestamp {
			continue
		}
		w.seen[k] = &e
		w.runs[k] = w.runs[k].add(&e)
		if e.XP > 0 {
			if w.ledger[k] == nil {
				w.ledger[k] = &osrsLedger{}
			}
			w.ledger[k].add(&e)
			w.dirty = true
		}
	}
	if len(w.seen) == 0 {
		return "No accounts yet. Log in with the Account Data Exporter plugin on."
	}
	return ""
}

func (w *osrsWatch) keep(now bool) {
	if w.dirty && (now || time.Since(w.saved) > 2*time.Minute) {
		if writeJSON(osrsDaysPath(), w.ledger) == nil {
			w.dirty = false
		}
		w.saved = time.Now()
	}
}

func (w *osrsWatch) wished() (names []string) {
	buys := func(ps []osrsPart) {
		for _, p := range ps {
			if p.Buy != "" {
				names = append(names, p.Buy)
			}
		}
	}
	for _, a := range w.plan.Accounts {
		for _, i := range a.Wishes {
			names = append(names, i.Item)
		}
		for _, g := range a.Goals {
			buys(g.Parts)
		}
		if a.Wheel != nil && a.Wheel.Active != nil {
			buys(a.Wheel.Active.Steps)
		}
	}
	return names
}

func (w *osrsWatch) price(name string) int64 { return w.prices.cost[osrsKey(name)] }

func (w *osrsWatch) view(note string, now time.Time) osrsState {
	out := osrsState{Accounts: []osrsView{}, Note: note}
	done := map[string]bool{}
	for i := range w.plan.Accounts {
		a := &w.plan.Accounts[i]
		k := strings.ToLower(a.Name)
		done[k] = true
		out.Accounts = append(out.Accounts, w.account(a, w.seen[k], w.ledger[k], w.runs[k], now))
	}
	var more []string
	for k := range w.seen {
		if !done[k] {
			more = append(more, k)
		}
	}
	sort.Strings(more)
	for _, k := range more {
		out.Accounts = append(out.Accounts, w.account(&osrsAccount{Name: w.seen[k].RSN}, w.seen[k], w.ledger[k], w.runs[k], now))
	}
	return out
}

func (w *osrsWatch) account(a *osrsAccount, e *osrsExport, l *osrsLedger, r osrsRun, now time.Time) osrsView {
	v := osrsView{Name: a.Name, Goals: []osrsGoalView{}, Pick: a.Pick, Missing: e == nil}
	for _, g := range a.Goals {
		v.Goals = append(v.Goals, g.view(e, w.price))
	}
	for _, i := range a.Wishes {
		v.Wishes = append(v.Wishes, osrsWishView{i.Item, i.Note, w.price(i.Item), e != nil && e.have(i.Item) > 0})
	}
	if h := a.Wheel; h != nil {
		v.Wheel = &osrsWheelView{Categories: h.Categories, Offer: h.Offer, Wanted: h.Wanted}
		if h.Active != nil {
			g := osrsGoal{ID: "wheel", Title: h.Active.Title, Note: h.Active.Note, Group: h.Active.Category, Parts: h.Active.Steps}.view(e, w.price)
			v.Wheel.Active = &g
		}
		for _, c := range h.Pool {
			v.Wheel.Pool = append(v.Wheel.Pool, osrsPoolView{c.Category, c.Title})
		}
	}
	if e == nil {
		return v
	}
	v.Name, v.Kind, v.Seen, v.Combat, v.Total, v.Coins = e.RSN, strings.ReplaceAll(e.Kind, "_", " "), e.Timestamp, e.Combat, e.Total, e.coins()
	if v.Kind == "normal" {
		v.Kind = ""
	}
	if v.Live = now.Sub(e.at()) < osrsLiveFor; v.Live {
		v.Session = r.session(e)
	}
	if e.Bank.Loaded {
		v.Value, v.BankSeen = e.Value, e.Bank.Seen
	}
	if l != nil {
		v.Today, _ = l.gained(dayOf(now))
		week := dayOf(now.AddDate(0, 0, -6))
		v.Week, v.WeekFrom = l.gained(week)
		v.Moves, v.MovesFrom = l.moves(dayOf(now.AddDate(0, 0, -7)))
		for _, d := range l.Days[max(0, len(l.Days)-90):] {
			if d.Value > 0 {
				v.Days = append(v.Days, osrsDayView{d.Day, d.Value})
			}
		}
	}
	if q := e.Quests; q != nil {
		v.Quests = [2]int{q.Finished, q.Total}
	}
	if s := e.Slayer; s != nil && s.Task.Has {
		name := s.Task.Boss
		if name == "" {
			name = s.Task.Name
		}
		if name != "" {
			v.Slayer = fmt.Sprintf("%s, %d left", name, s.Task.Remain)
		}
	}
	if d := e.Diaries; d != nil {
		for _, r := range d.Regions {
			next := true // only the first open tier of each region
			for _, n := range osrsTiers[:4] {
				t, _ := r.tier(n)
				v.Diaries[1]++
				if t.Complete || t.AllDone {
					v.Diaries[0]++
				} else if next && t.Total > 0 {
					next = false
					v.NearDiary = append(v.NearDiary, osrsNear{r.Name + " " + strings.ToLower(n), t.Done, t.Total})
				}
			}
		}
		sort.SliceStable(v.NearDiary, func(i, j int) bool {
			return v.NearDiary[i].Of-v.NearDiary[i].Done < v.NearDiary[j].Of-v.NearDiary[j].Done
		})
		v.NearDiary = v.NearDiary[:min(4, len(v.NearDiary))]
	}
	if c := e.Combats; c != nil {
		v.Combats = [2]int{c.Completed, c.Total}
		for _, t := range c.Tiers {
			if have, need := e.points(t.Name); v.PointsFor == "" && need > have {
				v.PointsFor, v.PointsLeft = t.Name, need-have
			}
			if v.NearTier != "" {
				continue
			}
			for _, k := range t.Tasks {
				if !k.Completed {
					v.NearTier = t.Name
					if len(v.NearTasks) < 6 {
						v.NearTasks = append(v.NearTasks, k.Name)
					}
				}
			}
		}
	}
	return v
}

// showOSRS looks, and sends the page what changed. w.mu must be held.
func (a *App) showOSRS() {
	w := &a.osrs
	w.load()
	w.last = w.view(w.look(), time.Now())
	b, _ := json.Marshal(w.last)
	if string(b) != w.sent {
		w.sent = string(b)
		a.mu.Lock()
		a.send(event("osrs", w.last))
		a.mu.Unlock()
	}
}

func (a *App) osrsNow() osrsState {
	a.osrs.mu.Lock()
	defer a.osrs.mu.Unlock()
	if a.osrs.last.Accounts == nil {
		return osrsState{Accounts: []osrsView{}}
	}
	return a.osrs.last
}

func (a *App) osrsLoop() {
	client := &http.Client{Timeout: 30 * time.Second}
	w := &a.osrs
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.keep(true)
	}()
	for {
		pause := 30 * time.Second
		if a.hasPanel("osrs") {
			pause = 5 * time.Second
			w.mu.Lock()
			a.showOSRS()
			w.keep(false)
			names, old := w.wished(), w.prices
			known := true
			for _, n := range names {
				if _, ok := old.ids[osrsKey(n)]; !ok {
					known = false
				}
			}
			ask := len(names) > 0 && time.Since(w.asked) > 5*time.Minute && (!known || time.Since(old.at) > time.Hour)
			if ask {
				w.asked = time.Now()
			}
			w.mu.Unlock()
			if ask {
				if next, err := old.fetch(client, names); err == nil {
					w.mu.Lock()
					w.prices = next
					a.showOSRS()
					w.mu.Unlock()
				}
			}
		}
		select {
		case <-a.quit:
			return
		case <-a.osrsWake:
		case <-time.After(pause):
		}
	}
}

// ---- the panel ----

// withOSRS adds the panel to these if it isn't there. Without blank space it goes below the first
// screen; the OSRS button opens it from there.
func withOSRS(ps []Panel) []Panel {
	p := Panel{ID: "osrs", Type: "osrs", Title: "Old School RuneScape"}
	if indexPanel(ps, p.ID) >= 0 || len(ps) >= maxPanels || slices.ContainsFunc(ps, func(q Panel) bool { return q.Type == p.Type }) {
		return ps
	}
	if !fitBlank(&p, ps, 7, 14, 5, 12) {
		p.W, p.H = 12, 8
		place(&p, ps)
	}
	return append(ps, p)
}

// addOSRS adds it on PCs where RuneLite's export plugin has been used.
func addOSRS(c *Config) {
	if st, err := os.Stat(osrsHome()); err == nil && st.IsDir() {
		c.Panels = withOSRS(c.Panels)
	}
}

// openOSRS makes sure goals that were just loaded can be seen.
func (a *App) openOSRS() error {
	if a.hasPanel("osrs") {
		return nil
	}
	return a.changePanels(func(ps []Panel) ([]Panel, error) { return withOSRS(ps), nil })
}

// ---- changes ----

// changeOSRS edits the plan, saves it, and shows the result.
func (a *App) changeOSRS(fn func(*osrsPlan) error) error {
	w := &a.osrs
	w.mu.Lock()
	defer w.mu.Unlock()
	w.load()
	var next osrsPlan // a full copy, so a refused change leaves nothing behind
	b, _ := json.Marshal(w.plan)
	json.Unmarshal(b, &next)
	if err := fn(&next); err != nil {
		return err
	}
	if err := checkOSRS(&next); err != nil {
		return err
	}
	if err := writeJSON(osrsPlanPath(), next); err != nil {
		return err
	}
	if next.Folder != w.plan.Folder {
		w.stamps, w.seen, w.runs = map[string]time.Time{}, map[string]*osrsExport{}, map[string]osrsRun{}
	}
	w.plan = next
	for _, n := range w.wished() {
		if _, ok := w.prices.ids[osrsKey(n)]; !ok {
			w.asked = time.Time{} // a new item: don't wait to ask for its price
		}
	}
	a.showOSRS()
	wake(a.osrsWake)
	return nil
}

var osrsName = regexp.MustCompile(`^[A-Za-z0-9 _\-\x{00a0}]{1,12}$`)

func checkOSRS(p *osrsPlan) error {
	if p.Folder != "" && (hasControl(p.Folder) || !filepath.IsAbs(p.Folder)) {
		return errors.New("the RuneLite folder must be a full path")
	}
	if len(p.Accounts) > 12 {
		return errors.New("too many accounts")
	}
	parts := func(where string, ps []osrsPart) error {
		if len(ps) > 60 {
			return fmt.Errorf("%q has too many parts", where)
		}
		for _, q := range ps {
			if q.Skill != "" && (q.Level < 2 || q.Level > 99) {
				return fmt.Errorf("%q: a skill needs a level from 2 to 99", where)
			}
			if q.Diary != "" && !slices.ContainsFunc(osrsTiers[:4], func(t string) bool { return strings.EqualFold(t, q.Tier) }) {
				return fmt.Errorf("%q: a diary needs a tier: Easy, Medium, Hard or Elite", where)
			}
			if q.Tier != "" && !slices.ContainsFunc(osrsTiers, func(t string) bool { return strings.EqualFold(t, q.Tier) }) {
				return fmt.Errorf("%q: %q isn't a tier", where, q.Tier)
			}
			if q.byHand() && q.Text == "" {
				return fmt.Errorf("%q has an empty part", where)
			}
			if q.Count < 0 || len(q.Text) > 600 {
				return fmt.Errorf("%q has a part that isn't right", where)
			}
		}
		return nil
	}
	names := map[string]bool{}
	for i := range p.Accounts {
		acc := &p.Accounts[i]
		if k := strings.ToLower(acc.Name); !osrsName.MatchString(acc.Name) || names[k] {
			return fmt.Errorf("%q isn't an account name, or is there twice", acc.Name)
		} else {
			names[k] = true
		}
		if len(acc.Goals) > 300 || len(acc.Wishes) > 40 {
			return fmt.Errorf("%s has too many goals", acc.Name)
		}
		ids := map[string]bool{"wheel": true} // that one means the wheel's task
		for _, g := range acc.Goals {
			if !idRe.MatchString(g.ID) || ids[g.ID] {
				return fmt.Errorf("goal id %q must be lowercase letters, digits, - or _, used once, and not wheel", g.ID)
			}
			ids[g.ID] = true
			if g.Title == "" || len(g.Title) > 120 || len(g.Note) > 600 || len(g.Group) > 60 {
				return fmt.Errorf("goal %q needs a title, and shorter words", g.ID)
			}
			if err := parts(g.Title, g.Parts); err != nil {
				return err
			}
		}
		for _, x := range acc.Wishes {
			if x.Item == "" || len(x.Item) > 80 || len(x.Note) > 300 {
				return fmt.Errorf("%s has a wish that isn't right", acc.Name)
			}
		}
		if h := acc.Wheel; h != nil {
			if len(h.Categories) < 2 || len(h.Categories) > 12 || len(h.Pool) > 60 {
				return errors.New("a wheel needs 2 to 12 categories")
			}
			all := append([]osrsChore(nil), h.Pool...)
			if h.Active != nil {
				all = append(all, *h.Active)
			}
			for _, c := range all {
				if c.Title == "" || !slices.Contains(h.Categories, c.Category) {
					return fmt.Errorf("task %q needs a title and one of the wheel's categories", c.Title)
				}
				if err := parts(c.Title, c.Steps); err != nil {
					return err
				}
			}
			h.Log = h.Log[max(0, len(h.Log)-60):]
		}
	}
	return nil
}

type osrsOrder struct {
	Account string
	Goal    string // a goal's id, or "wheel" for the task being done
	Part    int    // -1 for a goal without parts
	Done    bool
}

func (a *App) osrsTick(o osrsOrder) error {
	return a.changeOSRS(func(p *osrsPlan) error {
		acc := p.find(o.Account)
		if acc == nil {
			return errors.New("no goals for that account")
		}
		var ps []osrsPart
		if o.Goal == "wheel" && acc.Wheel != nil && acc.Wheel.Active != nil {
			ps = acc.Wheel.Active.Steps
		}
		for i := range acc.Goals {
			if g := &acc.Goals[i]; g.ID == o.Goal {
				if len(g.Parts) == 0 {
					g.Done = o.Done
					return nil
				}
				ps = g.Parts
			}
		}
		if o.Part < 0 || o.Part >= len(ps) || !ps[o.Part].byHand() {
			return errors.New("that one can't be ticked by hand")
		}
		ps[o.Part].Done = o.Done
		return nil
	})
}

// osrsWheelDo spins, or answers what the wheel drew. After a spin it also returns the category, for the
// wheel on the page to stop at.
func (a *App) osrsWheelDo(account, do string, pick func(int) int) (drew string, err error) {
	if pick == nil {
		pick = rand.IntN
	}
	err = a.changeOSRS(func(p *osrsPlan) error {
		acc := p.find(account)
		if acc == nil || acc.Wheel == nil {
			return errors.New("that account has no wheel")
		}
		h := acc.Wheel
		note := func(s string) { h.Log = append(h.Log, dayOf(time.Now())+" "+s) }
		take := func(c osrsChore) {
			h.Pool = slices.DeleteFunc(h.Pool, func(x osrsChore) bool { return x.Title == c.Title && x.Category == c.Category })
		}
		switch do {
		case "spin":
			c := h.Categories[pick(len(h.Categories))]
			var in []osrsChore
			for _, x := range h.Pool {
				if x.Category == c {
					in = append(in, x)
				}
			}
			drew, h.Offer = c, &osrsChore{Category: c}
			if len(in) > 0 {
				x := in[pick(len(in))]
				h.Offer = &x
			}
		case "accept":
			if h.Offer == nil {
				return errors.New("spin the wheel first")
			}
			o := *h.Offer
			h.Offer = nil
			if o.Title == "" {
				h.Wanted = o.Category
				note("accepted " + o.Category + ", waiting for a task")
				return nil
			}
			if h.Active != nil {
				h.Pool = append(h.Pool, *h.Active) // back in the pool, with its ticks
			}
			take(o)
			h.Active, h.Wanted = &o, ""
			note("accepted " + o.Title)
		case "veto":
			if h.Offer != nil {
				note("vetoed " + strings.TrimSpace(h.Offer.Category+" "+h.Offer.Title))
			}
			h.Offer, h.Wanted = nil, ""
		case "finish":
			if h.Active == nil {
				return errors.New("there's no task to finish")
			}
			note("finished " + h.Active.Title)
			h.Active = nil
		default:
			return errors.New("unknown request")
		}
		return nil
	})
	return drew, err
}

// osrsImport takes a goals file. Accounts in it replace those with the same name, and others stay.
func (a *App) osrsImport(b []byte) (string, error) {
	var in osrsPlan
	d := json.NewDecoder(strings.NewReader(strings.TrimPrefix(string(b), "\ufeff")))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return "", errors.New("that isn't a goals file I can read: " + err.Error())
	}
	if len(in.Accounts) == 0 {
		return "", errors.New("that file has no accounts in it")
	}
	var names []string
	err := a.changeOSRS(func(p *osrsPlan) error {
		for _, x := range in.Accounts {
			names = append(names, x.Name)
			if old := p.find(x.Name); old != nil {
				*old = x
			} else {
				p.Accounts = append(p.Accounts, x)
			}
		}
		return nil
	})
	if err == nil {
		err = a.openOSRS()
	}
	return strings.Join(names, ", "), err
}

func (a *App) osrsFolderNow() *string {
	a.osrs.mu.Lock()
	defer a.osrs.mu.Unlock()
	a.osrs.load()
	dir := a.osrs.plan.Folder
	return &dir
}

func (a *App) osrsFolder(dir string) error {
	dir = strings.Trim(strings.TrimSpace(dir), `"`)
	if dir == *a.osrsFolderNow() {
		return nil
	}
	return a.changeOSRS(func(p *osrsPlan) error {
		p.Folder = dir
		return nil
	})
}

// ---- Claude ----

func osrsTools(ro, rw obj) []obj {
	return []obj{
		{"name": "get_osrs", "annotations": ro, "inputSchema": schema(obj{"account": str("Account name. Leave out for a short list of all of them")}),
			"description": "Old School RuneScape accounts on the dashboard, from RuneLite's Account Data Exporter: levels, XP today and this week, bank value and changes, and how far the goals are. With an account it also gives the plan behind it, to edit with set_osrs. When the wheel has wanted set, the user accepted that category and waits for a task: write one of at most 5 steps and set it as wheel.active, with wanted removed. Keep accounts apart; never use one account's data for another."},
		{"name": "set_osrs", "annotations": rw,
			"description": "Change one account's goals, wishes or wheel. Each field given replaces that whole field, so start from get_osrs. To load a goals file, {accounts: [{name, goals, wishes, wheel, pick}]}, call this once for each account in it, with its name as account and its other fields exactly as they are in the file. A goal has id, title, note, group and parts. Goals without a group get a progress bar at the top; the rest form a checklist by group. Parts tick themselves off from the export: {skill, level}, {quest}, {item, count}, {diary, tier}, {tier} for a combat achievement tier, {task} for one combat achievement, or {buy} for an item to save up for. A part with only text, or a goal without parts, is ticked by hand with done. Names must match the game's.",
			"inputSchema": schema(obj{
				"account": str("Account name"),
				"goals":   obj{"type": "array", "items": obj{"type": "object"}},
				"wishes":  obj{"type": "array", "items": obj{"type": "object"}, "description": "Items to buy: {item, note}. Shown with the Wiki's live price against the account's coins"},
				"wheel":   obj{"type": "object", "description": "{categories, active, pool, log}; tasks are {category, title, note, steps}"},
				"pick":    obj{"type": "boolean", "description": "Show the button that picks something to do from the checklist"},
			}, "account")},
	}
}

func (a *App) osrsTool(name string, args json.RawMessage) (string, error) {
	var in struct {
		Account string
		Goals   *[]osrsGoal
		Wishes  *[]osrsWish
		Wheel   *osrsWheel
		Pick    *bool
	}
	d := json.NewDecoder(strings.NewReader(string(args)))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return "", fmt.Errorf("bad arguments: %v", err)
	}
	if name == "set_osrs" {
		first, said := false, ""
		err := a.changeOSRS(func(p *osrsPlan) error {
			first = len(p.Accounts) == 0
			acc := p.find(in.Account)
			if acc == nil {
				p.Accounts = append(p.Accounts, osrsAccount{Name: in.Account})
				acc = &p.Accounts[len(p.Accounts)-1]
			}
			if in.Goals != nil {
				acc.Goals = *in.Goals
			}
			if in.Wishes != nil {
				acc.Wishes = *in.Wishes
			}
			if in.Wheel != nil {
				acc.Wheel = in.Wheel
			}
			if in.Pick != nil {
				acc.Pick = *in.Pick
			}
			said = fmt.Sprintf("Saved. %s now has %d goals and %d wishes", acc.Name, len(acc.Goals), len(acc.Wishes))
			if acc.Wheel != nil {
				said += fmt.Sprintf(", and a wheel with %d tasks waiting", len(acc.Wheel.Pool))
			}
			return nil
		})
		if err == nil && first {
			err = a.openOSRS()
		}
		return said + ".", err
	}
	a.osrs.mu.Lock()
	defer a.osrs.mu.Unlock()
	a.showOSRS()
	st := a.osrs.last
	if in.Account == "" {
		list := []obj{}
		for _, v := range st.Accounts {
			list = append(list, obj{"name": v.Name, "live": v.Live, "seen": v.Seen, "total": v.Total, "combat": v.Combat, "xpToday": v.Today, "xpWeek": v.Week, "value": v.Value, "goals": len(v.Goals), "wheelWanted": v.Wheel != nil && v.Wheel.Wanted != ""})
		}
		return pretty(obj{"accounts": list, "note": st.Note}), nil
	}
	for _, v := range st.Accounts {
		if strings.EqualFold(v.Name, in.Account) {
			return pretty(obj{"now": v, "plan": a.osrs.plan.find(in.Account)}), nil
		}
	}
	return "", errors.New("no account with that name")
}
