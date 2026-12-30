package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func osrsSample(name string, at time.Time, xp int64, extra string) string {
	return fmt.Sprintf(`{"schemaVersion":"1.6.0","timestamp":%d,"rsn":%q,"combatLevel":80,"totalLevel":900,"totalXp":%d,"accountTypeName":"normal","knownAccountValueWithGeEstimate":2000000,
	"skills":{"Magic":{"level":70,"xp":%d},"Hitpoints":{"level":60,"xp":300000}},
	"inventory":{"loaded":true,"items":[{"name":"Coins","quantity":500000,"price":1}]},"equipment":{"loaded":true,"items":[]},
	"bank":{"loaded":true,"lastSeenTimestamp":1,"items":[{"name":"Platinum token","quantity":100,"price":1000}%s]},
	"quests":{"finished":1,"total":3,"entries":[{"name":"Cook's Assistant","state":"FINISHED"},{"name":"Mourning's End Part II","state":"IN_PROGRESS"}]},
	"achievementDiaries":{"regions":[{"name":"Varrock","easy":{"complete":true,"tasksCompleted":14,"tasksTotal":14},"medium":{"tasksCompleted":5,"tasksTotal":13},"hard":{"tasksTotal":10},"elite":{"tasksTotal":5}}]},
	"combatAchievements":{"completed":1,"total":3,"tiers":[{"name":"Easy","completed":1,"total":2,"tasks":[{"name":"A","completed":true},{"name":"B","completed":false}]},{"name":"Medium","completed":0,"total":1,"tasks":[{"name":"C","completed":false}]}]},
	"slayer":{"currentTask":{"hasTask":true,"name":"Trolls","amountRemaining":12}}}`, at.UnixMilli(), name, xp, xp-300000, extra)
}

func TestOSRSXP(t *testing.T) {
	for level, want := range map[int]int64{1: 0, 2: 83, 60: 273742, 70: 737627, 83: 2673114, 99: 13034431} {
		if got := osrsXP(level); got != want {
			t.Errorf("level %d: %d, want %d", level, got, want)
		}
	}
}

func TestOSRS(t *testing.T) {
	a, s := testApp(t)
	dir := t.TempDir()
	file := func(name, body string, at time.Time) {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), 0o600)
		os.Chtimes(p, at, at)
	}
	now := time.Now()
	then := now.AddDate(0, 0, -3)
	if err := a.osrsFolder(dir); err != nil {
		t.Fatal(err)
	}
	file("Tester.json", osrsSample("Tester", then, 1000000, `,{"name":"Yew logs","quantity":100,"price":300}`), then)
	file("latest.json", osrsSample("Other", now, 5, ""), now)
	file("half.json", `{"rsn":"Half`, now)
	file("other.json", `[]`, then)
	look := func() osrsView {
		t.Helper()
		a.osrs.mu.Lock()
		defer a.osrs.mu.Unlock()
		a.showOSRS()
		if len(a.osrs.last.Accounts) != 1 {
			t.Fatalf("%+v", a.osrs.last)
		}
		return a.osrs.last.Accounts[0]
	}
	if v := look(); v.Live || v.Today != 0 || v.Coins != 600000 || v.Quests != [2]int{1, 3} || v.Slayer != "Trolls, 12 left" {
		t.Errorf("%+v", v)
	}
	if a.osrs.stamps["other.json"].IsZero() || !a.osrs.stamps["half.json"].IsZero() {
		t.Error("an old file that isn't an export is read only once; one being written is tried again")
	}
	file("Tester.json", osrsSample("Tester", now, 1050000, `,{"name":"Dragon bones","quantity":10,"price":2000}`), now)
	v := look()
	if !v.Live || v.Today != 50000 || v.Week != 50000 || v.WeekFrom != dayOf(then) || len(v.Moves) != 2 || v.Moves[0].Value != -30000 || v.Moves[1].Value != 20000 {
		t.Errorf("%+v", v)
	}
	if len(v.NearDiary) != 1 || v.NearDiary[0] != (osrsNear{"Varrock medium", 5, 13}) || v.NearTier != "Easy" || v.PointsFor != "Easy" || v.PointsLeft != 1 {
		t.Errorf("near: %+v", v)
	}

	h := map[string]string{"Origin": s.URL, "Cookie": cookieName + "=" + a.config().UIToken}
	goals := `{"accounts":[{"name":"tester","wishes":[{"item":"Abyssal whip"}],"goals":[
	{"id":"elves","title":"Elves","parts":[{"skill":"Magic","level":70},{"skill":"Magic","level":71},{"quest":"Mourning's End Part II"},{"quest":"cooks assistant"},{"diary":"Varrock","tier":"Medium"},{"tier":"Easy"},{"buy":"Abyssal whip"},{"item":"Dragon bones","count":20},{"text":"By hand"},{"quest":"Too new"},{"task":"a"},{"task":"B"},{"task":"Too new"}]},
	{"id":"hand","title":"A boss","group":"Bosses"}],
	"wheel":{"categories":["Quests","Skills"],"active":{"category":"Quests","title":"Old","steps":[{"text":"One"}]},"pool":[{"category":"Skills","title":"New"}]}}]}`
	if c, b := do(t, "POST", s.URL+"/api/osrs/import", goals, h); c != 200 {
		t.Fatal(c, b)
	}
	if !a.hasPanel("osrs") {
		t.Error("goals were loaded, but there's no panel to see them on")
	}
	v = look()
	var got []string
	for _, p := range v.Goals[0].Parts {
		got = append(got, fmt.Sprintf("%s|%s|%v", p.Text, p.Left, p.Done))
	}
	want := []string{"Magic 70||true", "Magic 71|now 70, 64k XP to go|false", "Mourning's End Part II|started|false", "cooks assistant||true", "Varrock medium|5 of 13|false", "Easy combat achievements|1 of 2 points|false", "Abyssal whip||false", "Dragon bones × 20|10 of 20|false", "By hand||false",
		"Too new|not in the export|false", "a||true", "B||false", "Too new|not in the export|false"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	for body, code := range map[string]int{`{"account":"Tester","goal":"elves","part":8,"done":true}`: 200, `{"account":"Tester","goal":"elves","part":0,"done":true}`: 400, `{"account":"Tester","goal":"elves","part":99,"done":true}`: 400,
		`{"account":"Tester","goal":"hand","part":-1,"done":true}`: 200, `{"account":"Tester","goal":"wheel","part":0,"done":true}`: 200, `{"account":"Nobody","goal":"hand","done":true}`: 400} {
		if c, b := do(t, "POST", s.URL+"/api/osrs/tick", body, h); c != code {
			t.Error(body, c, b)
		}
	}
	if v = look(); !v.Goals[0].Parts[8].Done || !v.Goals[1].Done || !v.Wheel.Active.Done {
		t.Errorf("ticks: %+v", v)
	}

	last := func(n int) int { return n - 1 }
	wheel := func(do string) *osrsWheel {
		t.Helper()
		drew, err := a.osrsWheelDo("Tester", do, last)
		if err != nil {
			t.Fatal(do, err)
		}
		w := a.osrs.plan.find("Tester").Wheel
		if do == "spin" && (w.Offer == nil || drew != w.Offer.Category) || do != "spin" && drew != "" {
			t.Errorf("%s: the page is told %q, drawn was %+v", do, drew, w.Offer) // or the wheel stops somewhere else
		}
		return w
	}
	if w := wheel("spin"); w.Offer == nil || w.Offer.Title != "New" || w.Active.Title != "Old" {
		t.Errorf("%+v", w)
	}
	if w := wheel("accept"); w.Active.Title != "New" || w.Offer != nil || len(w.Pool) != 1 || w.Pool[0].Title != "Old" || !w.Pool[0].Steps[0].Done {
		t.Errorf("%+v", w)
	}
	wheel("spin") // nothing left in Skills
	if w := wheel("accept"); w.Wanted != "Skills" || w.Active.Title != "New" {
		t.Errorf("%+v", w)
	}
	wheel("veto")
	if w := wheel("finish"); w.Wanted != "" || w.Active != nil || len(w.Log) != 3 {
		t.Errorf("%+v", w)
	}

	// What Claude can do, and that a refused change leaves everything alone.
	for _, bad := range []string{`{"id":"x","title":"X","parts":[{"skill":"Magic","level":120}]}`, `{"id":"wheel","title":"X"}`} {
		if _, err := a.osrsTool("set_osrs", json.RawMessage(`{"account":"Tester","goals":[`+bad+`]}`)); err == nil || len(a.osrs.plan.find("Tester").Goals) != 2 {
			t.Error("took", bad)
		}
	}
	if _, err := a.osrsTool("set_osrs", json.RawMessage(`{"account":"Tester","goals":[{"id":"x","title":"X"}]}`)); err != nil || a.osrs.plan.find("Tester").Wheel == nil {
		t.Error("lost the wheel", err)
	}
	if b, err := a.osrsTool("get_osrs", json.RawMessage(`{"account":"tester"}`)); err != nil || !strings.Contains(b, `"plan"`) {
		t.Error(b, err)
	}
	if c, _ := do(t, "POST", s.URL+"/api/osrs/import", `{"accounts":[{"name":"Tester","oops":1}]}`, h); c != 400 {
		t.Error("took a file it doesn't understand")
	}

	// Closed and opened again: days, goals and ticks are still there.
	a.osrs.keep(true)
	b := newApp(a.cfg, true)
	b.osrs.mu.Lock()
	b.showOSRS()
	b.osrs.mu.Unlock()
	if v := b.osrs.last.Accounts[0]; v.Today != 50000 || len(v.Goals) != 1 || len(v.Days) != 2 {
		t.Errorf("%+v", v)
	}
}

// Claude can load a goals file one account at a time, with the same result as the button.
func TestOSRSGoalsByClaude(t *testing.T) {
	type account = map[string]any
	file := struct {
		Accounts []account `json:"accounts"`
	}{}
	if p := os.Getenv("OSRS_GOALS"); p != "" { // a real one, kept out of this public repo
		if err := readJSON(p, &file); err != nil {
			t.Fatal(err)
		}
	} else {
		long := []any{}
		for i := range 120 {
			long = append(long, obj{"id": fmt.Sprintf("g-%d", i), "title": fmt.Sprintf("Kourend & Kebos <%d>", i), "group": "Bosses", "note": "You're next", "parts": []obj{{"task": fmt.Sprintf("Task's %d", i)}}})
		}
		file.Accounts = []account{
			{"name": "First", "goals": []obj{{"id": "a", "title": "A", "note": "N", "parts": []obj{{"skill": "Magic", "level": 83}, {"quest": "Q"}}}}, "wishes": []obj{{"item": "Whip", "note": "W"}, {"item": "Claws"}}},
			{"name": "Second", "goals": []obj{{"id": "b", "title": "B", "parts": []obj{{"buy": "Whip"}}}}, "wheel": obj{"categories": []string{"X", "Y"}, "active": obj{"category": "X", "title": "T", "steps": []obj{{"text": "S", "done": true}, {"quest": "Q", "text": "Finish Q"}}}, "pool": []obj{{"category": "Y", "title": "P", "steps": []obj{{"text": "S"}}}}}},
			{"name": "Third", "goals": long, "pick": true},
		}
	}

	button, s := testApp(t)
	b, _ := json.Marshal(file)
	if c, out := do(t, "POST", s.URL+"/api/osrs/import", string(b), map[string]string{"Origin": s.URL, "Cookie": cookieName + "=" + button.cfg.UIToken}); c != 200 {
		t.Fatal(c, out)
	}
	claude, s := testApp(t) // with a folder of its own
	if len(claude.osrs.plan.Accounts) != 0 {
		t.Fatal("not a fresh start")
	}
	for _, acc := range file.Accounts {
		args := obj{}
		for k, v := range acc {
			args[k] = v
		}
		args["account"] = acc["name"]
		delete(args, "name")
		q, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": obj{"name": "set_osrs", "arguments": args}})
		c, out := do(t, "POST", s.URL+"/mcp", string(q), map[string]string{"Authorization": "Bearer " + claude.cfg.MCPToken, "Content-Type": "application/json"})
		if c != 200 || strings.Contains(out, `"isError":true`) || !strings.Contains(out, "Saved.") {
			t.Fatal(acc["name"], c, out)
		}
	}
	if !claude.hasPanel("osrs") {
		t.Error("no panel to see them on")
	}
	x, _ := json.Marshal(button.osrs.plan)
	y, _ := json.Marshal(claude.osrs.plan)
	if string(x) != string(y) || !reflect.DeepEqual(button.osrs.plan, claude.osrs.plan) || len(claude.osrs.plan.Accounts) != len(file.Accounts) {
		t.Errorf("the button gave\n%s\nand Claude\n%s", x, y)
	}
	t.Logf("%d accounts, %d bytes", len(file.Accounts), len(b))
}

func TestOSRSSession(t *testing.T) {
	var r osrsRun
	var e osrsExport
	at := time.Now().Add(-time.Hour)
	for i := range 361 { // an hour at 60,000 XP an hour, read every 10 seconds
		json.Unmarshal([]byte(osrsSample("T", at.Add(time.Duration(i)*10*time.Second), 1100000+int64(i*60000/360), "")), &e)
		r = r.add(&e)
	}
	s := r.session(&e)
	left := float64(osrsXP(72)-(800000+60000)) / 60000 * 3600
	if s.Skill != "Magic" || s.Rate < 59000 || s.Rate > 61000 || s.Gained != 60000 || len(r) > 220 {
		t.Errorf("%+v, %d readings", s, len(r))
	}
	if s.Level != 71 || s.ETA < left-60 || s.ETA > left+60 {
		t.Errorf("%+v, want %.0f s to 72", s, left)
	}
	e.Timestamp += (10 * time.Minute).Milliseconds()
	if r = r.add(&e); len(r) != 1 {
		t.Error("a break should start a new session")
	}
}

func TestOSRSPrices(t *testing.T) {
	maps := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.UserAgent(), "Command Center") {
			t.Error("no name given")
		}
		if r.URL.Path == "/mapping" {
			maps++
			w.Write([]byte(`[{"id":4151,"name":"Abyssal whip","limit":70},{"id":2,"name":"Other"}]`))
			return
		}
		w.Write([]byte(`{"data":{"4151":{"high":689357,"highTime":1,"low":null,"lowTime":null}}}`))
	}))
	defer srv.Close()
	old := osrsPricesURL
	osrsPricesURL = srv.URL
	defer func() { osrsPricesURL = old }()
	p, err := osrsPrices{}.fetch(srv.Client(), []string{"Abyssal whip", "No such thing"})
	if err != nil || p.cost["abyssalwhip"] != 689357 || p.cost["nosuchthing"] != 0 {
		t.Fatal(p, err)
	}
	if p, err = p.fetch(srv.Client(), []string{"Abyssal whip", "No such thing"}); err != nil || maps != 1 {
		t.Error("asked for the names again", maps, err)
	}
}

func TestOSRSPanel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := defaultConfig()
	if addOSRS(c); indexPanel(c.Panels, "osrs") >= 0 {
		t.Error("added without the plugin")
	}
	os.MkdirAll(osrsHome(), 0o700)
	addOSRS(c)
	addOSRS(c)
	i := indexPanel(c.Panels, "osrs")
	if i != len(c.Panels)-1 || checkPanel(&c.Panels[i]) != nil {
		t.Fatal(c.Panels)
	}
	for _, p := range c.Panels[:i] {
		if overlaps(p, c.Panels[i]) {
			t.Error("overlaps", p.ID)
		}
	}
	// An older dashboard gets it once; removed by hand, it stays away.
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	c.Ver, c.Panels = 5, c.Panels[:i]
	writeJSON(configPath(), c)
	c, err := loadConfig()
	if err != nil || c.Ver != configVer || indexPanel(c.Panels, "osrs") < 0 {
		t.Fatal(c, err)
	}
	c.Panels = c.Panels[:i]
	writeJSON(configPath(), c)
	if c, err = loadConfig(); err != nil || indexPanel(c.Panels, "osrs") >= 0 {
		t.Error("came back", err)
	}
}
