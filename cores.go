package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// On processors where one half of the cores has the extra cache and the other runs at higher clocks,
// AMD's own driver keeps a list of which half each program should get. Command Center only edits its
// own lines in that list. It never opens a game or changes anything in it, which is what anti-cheat
// software watches for, so there's no difference between games with and without it.

const (
	halfFast  = uint32(0) // the driver's own numbers
	halfCache = uint32(1)

	coreMark = "CommandCenter " // starts the name of every line that's ours
)

var coreProgram = regexp.MustCompile(`(?i)^[^\\/:*?"<>|\x00-\x1f]{1,96}\.exe$`)

// coreLine is one line of the driver's list.
type coreLine struct {
	Program string // the driver compares this with the end of a program's name
	Half    uint32
}

// coreList is the driver's list. Ours is by program, the rest by name.
type coreList struct {
	Driver bool // AMD's driver is installed
	Ours   map[string]uint32
	Others map[string]coreLine
}

type coreSettings struct {
	State string            `json:"state"` // empty when both halves are the same, no-driver, or ok
	Games map[string]string `json:"games"` // game name to cache or fast
	More  []FoundGame       `json:"more"`  // the ones that aren't in the list with pages
	Notes map[string]string `json:"notes,omitempty"`
}

// split adds up how busy each half was while a game ran, to show whether the choice took.
type split struct {
	cache, fast float64
	readings    int
	on          bool
}

func checkCores(choices map[string]string) error {
	for g, c := range choices {
		if c == "" {
			delete(choices, g)
		} else if c != "cache" && c != "fast" || len(g) > 200 {
			return errors.New("choose the extra cache cores or the faster ones")
		}
	}
	return nil
}

// wantedCores turns the choice for each game into lines for its programs.
func wantedCores(games []Game, choices map[string]string) (map[string]uint32, error) {
	out, from := map[string]uint32{}, map[string]string{}
	for _, g := range games {
		c := choices[g.Name]
		if c == "" {
			continue
		}
		half := halfFast
		if c == "cache" {
			half = halfCache
		}
		for _, e := range g.Exes {
			if !coreProgram.MatchString(e) {
				return nil, fmt.Errorf("%q can't be used as a program name", e)
			}
			low := strings.ToLower(e)
			if first, ok := from[low]; ok {
				if choices[first] != c {
					return nil, fmt.Errorf("%s and %s share %s, so they need the same cores", first, g.Name, e)
				}
				continue
			}
			from[low], out[e] = g.Name, half
		}
	}
	return out, nil
}

// settleCores keeps only games with a choice. One that has a page by now, going by its program,
// goes by the name it has there.
func settleCores(games []Game, found []FoundGame, choices map[string]string) ([]Game, map[string]string, error) {
	more, out := []Game(nil), map[string]string{}
	for _, g := range games {
		if c := choices[g.Name]; c != "" {
			out[g.Name] = c
		}
	}
	for _, f := range found {
		c := choices[f.Name]
		if c == "" {
			continue
		}
		if f.Name == "" || len(f.Name) > 200 || hasControl(f.Name) || len(f.Exes) == 0 || len(f.Exes) > 6 {
			return nil, nil, errors.New("that game needs a name and a program")
		}
		same := func(g Game) bool {
			return slices.ContainsFunc(g.Exes, func(e string) bool {
				return slices.ContainsFunc(f.Exes, func(x string) bool { return strings.EqualFold(e, x) })
			})
		}
		if i := slices.IndexFunc(games, same); i >= 0 {
			if n := games[i].Name; n != f.Name && out[n] == "" {
				out[n] = c
			}
			continue
		}
		if slices.ContainsFunc(games, func(g Game) bool { return g.Name == f.Name }) || slices.ContainsFunc(more, func(g Game) bool { return g.Name == f.Name }) {
			return nil, nil, fmt.Errorf("there are two games called %s", f.Name)
		}
		more, out[f.Name] = append(more, Game{Name: f.Name, Exes: f.Exes}), c
	}
	if len(more) > 100 {
		return nil, nil, errors.New("that's too many games to choose cores for")
	}
	return more, out, nil
}

// packCores and unpackCores carry the list to the copy that runs as administrator, as one plain word.
func packCores(want map[string]uint32) string {
	b, _ := json.Marshal(want)
	return base64.RawURLEncoding.EncodeToString(b)
}

func unpackCores(s string) (map[string]uint32, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	want := map[string]uint32{}
	if err != nil || json.Unmarshal(b, &want) != nil || want == nil {
		return nil, errors.New("couldn't read the list")
	}
	for e, half := range want {
		if !coreProgram.MatchString(e) || half > halfCache {
			return nil, errors.New("that isn't a list of programs")
		}
	}
	return want, nil
}

// saveCores hands the choices to AMD's driver and then remembers them. Windows asks first, and only
// when something is different.
func (a *App) saveCores(choices map[string]string, found []FoundGame) error {
	if choices == nil {
		choices = map[string]string{}
	}
	if err := checkCores(choices); err != nil {
		return err
	}
	cfg := a.config()
	more, choices, err := settleCores(cfg.Games, found, choices)
	if err != nil {
		return err
	}
	all := append(slices.Clone(cfg.Games), more...)
	want, err := wantedCores(all, choices)
	if err != nil {
		return err
	}
	if !a.demo {
		list := readCores()
		if !list.Driver && len(want) > 0 {
			return errors.New("AMD's 3D V-Cache driver isn't installed")
		}
		if !maps.Equal(list.Ours, want) {
			// A game keeps the cores it started on, so wait for it, and stay away while it runs.
			for _, n := range processNames() {
				for _, m := range []map[string]uint32{list.Ours, want} {
					for e := range m {
						old, had := list.Ours[e]
						half, has := want[e]
						if strings.EqualFold(e, n) && (had != has || old != half) {
							return fmt.Errorf("close %s first, because a game keeps the cores it started on", strings.TrimSuffix(n, ".exe"))
						}
					}
				}
			}
			if err := changeCores(want); err != nil {
				return err
			}
			if !maps.Equal(readCores().Ours, want) {
				return errors.New("AMD's driver didn't take the change")
			}
		}
	}
	return a.changeConfig(func(c *Config) error { c.Cores, c.CoreGames = choices, more; return nil })
}

func (a *App) coreSettings() coreSettings {
	cfg := a.config()
	s := coreSettings{Games: map[string]string{}, More: []FoundGame{}, Notes: map[string]string{}}
	list := coreList{Driver: true}
	if !a.demo {
		if fastCores() == 0 {
			return s
		}
		if list = readCores(); !list.Driver {
			s.State = "no-driver"
			return s
		}
	}
	s.State = "ok"
	a.mu.Lock()
	defer a.mu.Unlock()
	before := []FoundGame{}
	for _, g := range cfg.CoreGames {
		before = append(before, FoundGame{g.Name, g.Exes})
	}
	more, choices, err := settleCores(cfg.Games, before, cfg.Cores)
	if err != nil { // a page was given the name of another game
		more, choices = cfg.CoreGames, cfg.Cores
	}
	s.Games = choices
	for _, g := range more {
		s.More = append(s.More, FoundGame{g.Name, g.Exes})
	}
	for _, g := range append(slices.Clone(cfg.Games), more...) {
		s.Notes[g.Name] = coreNote(g, choices[g.Name], list, a.splits[g.Name], a.demo)
	}
	return s
}

func coreNote(g Game, choice string, list coreList, sp *split, demo bool) string {
	notes := []string{}
	want, _ := wantedCores([]Game{g}, map[string]string{g.Name: choice})
	missing, clash := false, ""
	for e, half := range want {
		got, ok := list.Ours[e]
		missing = missing || !demo && (!ok || got != half)
		for _, o := range list.Others {
			if o.Half != half && o.Program != "" && strings.HasSuffix(strings.ToLower(e), strings.ToLower(o.Program)) {
				clash = e
			}
		}
	}
	if missing {
		notes = append(notes, "AMD's driver doesn't have this yet. Save settings to set it.")
	}
	if clash != "" {
		notes = append(notes, "AMD's driver also has a line from elsewhere that says the opposite for "+clash+".")
	}
	if sp != nil && sp.readings >= 12 && sp.cache+sp.fast > 0 {
		notes = append(notes, fmt.Sprintf("Latest session: %.0f%% of the PC's work was on the extra cache cores.", 100*sp.cache/(sp.cache+sp.fast)))
	}
	return strings.Join(notes, " ")
}

// countSplit is called with a.mu held, after each reading.
func (a *App) countSplit(m map[string]float64) {
	cache, ok := m["cores.cache"]
	if !ok {
		return
	}
	count := func(name string, running bool) {
		sp := a.splits[name]
		if running && (sp == nil || !sp.on) {
			if sp = (&split{on: true}); a.splits == nil {
				a.splits = map[string]*split{}
			}
			a.splits[name] = sp
		}
		if sp == nil {
			return
		}
		if sp.on = running; sp.on {
			sp.cache, sp.fast, sp.readings = sp.cache+cache, sp.fast+m["cores.fast"], sp.readings+1
		}
	}
	for _, g := range a.state.Games {
		count(g.Name, g.Running)
	}
	for _, g := range a.cfg.CoreGames {
		count(g.Name, a.on[g.Name])
	}
}

// respell gives a game's programs the capitals Windows shows, since the driver may care about them.
func (a *App) respell(names []string) {
	shown := map[string]string{}
	for _, n := range names {
		shown[strings.ToLower(n)] = n
	}
	fix := func(gs []Game) (changed bool) {
		for i := range gs {
			exes := slices.Clone(gs[i].Exes)
			for j, e := range exes {
				if n := shown[strings.ToLower(e)]; n != "" && n != e {
					exes[j], changed = n, true
				}
			}
			gs[i].Exes = exes
		}
		return changed
	}
	cfg := a.config()
	if g, more := fix(slices.Clone(cfg.Games)), fix(slices.Clone(cfg.CoreGames)); g || more {
		a.changeConfig(func(c *Config) error {
			c.CoreGames = slices.Clone(c.CoreGames)
			fix(c.Games)
			fix(c.CoreGames)
			return nil
		})
	}
}
