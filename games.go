package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Finding the games on this PC, so nobody has to type program names. It reads the lists that
// Windows, Steam, Epic, GOG and Xbox keep, and file names in the games' folders. It never opens a
// game's program, running or not.

type FoundGame struct {
	Name string   `json:"name"`
	Exes []string `json:"exes"`
}

type foundGames struct {
	Games   []FoundGame `json:"games"`
	Running []string    `json:"running"` // other programs with a window open
	Partly  bool        `json:"partly"`  // a game is running, so folders weren't searched
}

// installed is a game as its shop lists it. Exe is the program the shop starts, if it says so.
type installed struct{ Name, Dir, Exe string }

type exeFile struct {
	path  string
	size  int64
	deep  int
	unity bool // its data folder is next to it
}

var (
	notTheGame = regexp.MustCompile(`(?i)crash_?(handler|report|pad|sender|dump|client)|crs-|redist|setup|install|^unins|updater?|patcher|launcher|helper|service|easyanticheat|^eac|battleye|^be(service)?(_x64)?\.exe|cefprocess|subprocess|webview|prereq|^vc_|^dx(setup|webkit|diag)|^dotnet|touchup|cleanup|dedicated|editor|config|bugsplat|sendrpt|blizzarderror|ffmpeg|^java|^python|^7z|^node\.exe|^curl`)
	notAGame   = regexp.MustCompile(`(?i)^(msedge|msedgewebview2|chrome|firefox|brave|opera|vivaldi|vlc|mpc-\w+|mpv|plex.*|stream ?player|stremlike|stremio.*|jellyfin.*|emby.*|kodi|potplayer.*|wmplayer|smplayer|microsoft\.media\.player|video\.ui|netflix|spotify|discord\w*|obs(64)?|steam|steamwebhelper|epicgameslauncher|battle\.net|galaxyclient|eadesktop|upc|ubisoftconnect|riotclient.*|bsglauncher|jagexlauncher|wallpaper(32|64)|ui32|explorer|applicationframehost|systemsettings|textinputhost|shellexperiencehost|startmenuexperiencehost|searchhost|taskmgr|lockapp|commandcenter|serverhelper|claude|code|notepad|cmd|powershell|windowsterminal|conhost|nvidia.*|photos|spacesniffer.*|teams|ms-teams|slack|photoshop|premiere.*|blender|devenv|mstsc)\.exe$`)
	skipFolder = regexp.MustCompile(`(?i)^(_?commonredist|_?redist.*|__installer|directx|dotnet.*|engine|support|jre\d*|jdk\d*|java|monobleedingedge|easyanticheat|battleye|logs?|cache|.*_data)$`)
	steamPair  = regexp.MustCompile(`"([^"]+)"\s+"((?:[^"\\]|\\.)*)"`)
	xboxExe    = regexp.MustCompile(`<Executable\s[^>]*>`)
	xboxName   = regexp.MustCompile(`DefaultDisplayName="([^"]+)"`)
	attrName   = regexp.MustCompile(`\sName="([^"]+)"`)
	engineTail = regexp.MustCompile(`(?i)([-_ ]?(win64|win32|wingdk|x64|x86|64bit|dx11|dx12|vulkan|shipping|final|retail))+$`)
)

// steamValues reads the "name" "value" pairs of Steam's text files, without their nesting.
func steamValues(b []byte, key string) (out []string) {
	for _, m := range steamPair.FindAllSubmatch(b, -1) {
		if strings.EqualFold(string(m[1]), key) {
			out = append(out, strings.ReplaceAll(strings.ReplaceAll(string(m[2]), `\\`, `\`), `\"`, `"`))
		}
	}
	return out
}

func steamGames(steam string) (out []installed) {
	libs := []string{steam}
	if b, err := os.ReadFile(filepath.Join(steam, "steamapps", "libraryfolders.vdf")); err == nil {
		libs = append(libs, steamValues(b, "path")...)
	}
	seen := map[string]bool{}
	for _, lib := range libs {
		files, _ := filepath.Glob(filepath.Join(lib, "steamapps", "appmanifest_*.acf"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			id, name, dir := steamValues(b, "appid"), steamValues(b, "name"), steamValues(b, "installdir")
			if err != nil || len(id) == 0 || len(name) == 0 || len(dir) == 0 || seen[id[0]] {
				continue
			}
			seen[id[0]] = true
			if id[0] == "228980" || id[0] == "431960" || strings.Contains(name[0], "Dedicated Server") || strings.Contains(name[0], "Soundtrack") || strings.HasPrefix(name[0], "SteamVR") {
				continue // shared parts and Wallpaper Engine
			}
			out = append(out, installed{Name: name[0], Dir: filepath.Join(lib, "steamapps", "common", dir[0])})
		}
	}
	return out
}

func epicGames(manifests string) (out []installed) {
	files, _ := filepath.Glob(filepath.Join(manifests, "*.item"))
	for _, f := range files {
		var m struct {
			DisplayName, InstallLocation, LaunchExecutable string
			AppCategories                                  []string
		}
		if readJSON(f, &m) != nil || m.DisplayName == "" || m.InstallLocation == "" || len(m.AppCategories) > 0 && !slices.Contains(m.AppCategories, "games") {
			continue
		}
		g := installed{Name: m.DisplayName, Dir: m.InstallLocation}
		if m.LaunchExecutable != "" {
			g.Exe = filepath.Join(m.InstallLocation, m.LaunchExecutable)
		}
		out = append(out, g)
	}
	return out
}

func xboxGames(root string) (out []installed) {
	files, _ := filepath.Glob(filepath.Join(root, "*", "Content", "MicrosoftGame.config"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		g := installed{Dir: filepath.Dir(f), Name: filepath.Base(filepath.Dir(filepath.Dir(f)))}
		if m := xboxName.FindSubmatch(b); m != nil && !strings.HasPrefix(string(m[1]), "ms-resource") {
			g.Name = string(m[1])
		}
		for _, e := range xboxExe.FindAll(b, -1) {
			if m := attrName.FindSubmatch(e); m != nil && !strings.Contains(string(e), `IsDevOnly="true"`) && !notTheGame.MatchString(baseName(string(m[1]))) {
				g.Exe = filepath.Join(g.Dir, filepath.FromSlash(strings.ReplaceAll(string(m[1]), `\`, "/")))
				break
			}
		}
		out = append(out, g)
	}
	return out
}

// listExes looks for programs in a game's folder, leaving out folders that never hold the game itself.
func listExes(dir string, until time.Time) (out []exeFile) {
	left := 20000
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if left--; left < 0 || time.Now().After(until) {
			return filepath.SkipAll
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		deep := strings.Count(rel, string(filepath.Separator))
		if d.IsDir() {
			if p != dir && (deep >= 5 || skipFolder.MatchString(d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && strings.EqualFold(filepath.Ext(p), ".exe") {
			e := exeFile{path: p, deep: deep}
			if st, err := d.Info(); err == nil {
				e.size = st.Size()
			}
			st, err := os.Stat(p[:len(p)-4] + "_Data")
			e.unity = err == nil && st.IsDir()
			out = append(out, e)
		}
		return nil
	})
	return out
}

func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// pickExe guesses which program is the game: the one an engine marks as such, then the one named
// like the game, then the largest.
func pickExe(title, dir string, files []exeFile) string {
	best, most := "", -1.0
	names := []string{plain(title), plain(baseName(dir))}
	for _, f := range files {
		name := baseName(f.path)
		score := 1 + float64(min(f.size, 400<<20))/(400<<20) - float64(f.deep)*.05
		if notTheGame.MatchString(name) {
			score -= .9 // only if there's nothing else
		} else {
			if strings.Contains(strings.ToLower(name), "-shipping") {
				score += 8
			}
			if f.unity {
				score += 6
			}
			own := plain(engineTail.ReplaceAllString(name[:len(name)-4], ""))
			for _, n := range names {
				if own != "" && own == n {
					score += 3
					break
				} else if len(own) > 3 && len(n) > 3 && (strings.Contains(n, own) || strings.Contains(own, n)) {
					score += 1.5
					break
				}
			}
		}
		if score > most {
			best, most = f.path, score
		}
	}
	return best
}

// niceName makes a name out of a program's: EscapeRoom-Win64-Shipping.exe is Escape Room.
func niceName(exe string) string {
	s := strings.TrimSuffix(exe, exe[max(0, len(exe)-4):])
	if t := engineTail.ReplaceAllString(s, ""); len(t) > 1 {
		s = t
	}
	var out []rune
	last := rune(0)
	for _, r := range strings.ReplaceAll(s, "_", " ") {
		if unicode.IsUpper(r) && unicode.IsLower(last) {
			out = append(out, ' ')
		}
		if len(out) == 0 {
			r = unicode.ToUpper(r)
		}
		out, last = append(out, r), r
	}
	return strings.TrimSpace(string(out))
}

func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || strings.ContainsRune("™®©|", r) {
			return -1
		}
		return r
	}, s))
	for len(s) > 80 {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:len(r)-1]))
	}
	return s
}

func inside(path, dir string) bool {
	low := func(s string) string { return strings.TrimRight(strings.ToLower(strings.ReplaceAll(s, "/", `\`)), `\`) }
	return dir != "" && strings.HasPrefix(low(path), low(dir)+`\`)
}

// mergeGames puts the shops' lists together with played, the programs Windows has seen running as games.
func mergeGames(shops []installed, played []string, until time.Time) []FoundGame {
	out, have := []FoundGame{}, map[string]bool{}
	add := func(name, path string) {
		exe := baseName(path)
		name = cleanName(name)
		if low := strings.ToLower(exe); path != "" && name != "" && !have[low] && coreProgram.MatchString(exe) && !notAGame.MatchString(exe) {
			have[low] = true
			out = append(out, FoundGame{name, []string{exe}})
		}
	}
	used := map[string]bool{}
	for _, g := range shops {
		seen := []exeFile{}
		for _, p := range played {
			if inside(p, g.Dir) {
				used[p] = true
				if !notTheGame.MatchString(baseName(p)) {
					seen = append(seen, exeFile{path: p})
				}
			}
		}
		path := pickExe(g.Name, g.Dir, seen)
		if path == "" {
			if files := listExes(g.Dir, until); len(files) > 0 {
				path = pickExe(g.Name, g.Dir, files)
			}
			if g.Exe != "" && !strings.Contains(strings.ToLower(path), "-shipping") { // small starters are common with that one
				path = g.Exe
			}
		}
		add(g.Name, path)
	}
	for _, p := range played {
		if !used[p] && !notTheGame.MatchString(baseName(p)) {
			add(niceName(baseName(p)), p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out[:min(len(out), 400)]
}

func (a *App) findGames() foundGames {
	a.finding.Lock()
	defer a.finding.Unlock()
	if a.demo {
		return foundGames{Games: []FoundGame{{"A farming game", []string{"Farm.exe"}}, {"A racing game with quite a long name", []string{"Racing-Win64-Shipping.exe"}}, {"Some shooter", []string{"Shooter.exe"}}, {"Space trader", []string{"Trader.exe"}}}, Running: []string{"Another Game.exe"}}
	}
	_, playing := a.runningGame()
	if a.found == nil || time.Since(a.foundAt) > 10*time.Minute && !playing {
		until := time.Now().Add(12 * time.Second)
		if playing {
			until = time.Time{}
		}
		shops, played := gameLists()
		a.found, a.foundAt = mergeGames(shops, played, until), time.Now()
		if playing {
			a.foundAt = time.Time{} // look properly next time
		}
	}
	out := foundGames{Games: a.found, Running: []string{}, Partly: a.foundAt.IsZero()}
	for _, n := range windowPrograms() {
		if coreProgram.MatchString(n) && !notAGame.MatchString(n) && !slices.ContainsFunc(out.Running, func(x string) bool { return strings.EqualFold(x, n) }) {
			out.Running = append(out.Running, n)
		}
	}
	sort.Strings(out.Running)
	return out
}
