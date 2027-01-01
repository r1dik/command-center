package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The background is a still picture of the wallpaper on the dashboard's screen, or a picture
// the user picked. It never moves: redrawing the whole screen all the time would cost games frames.

type Wallpaper struct {
	ID    string `json:"id"`   // changes when the picture does
	Kind  string `json:"kind"` // video (the page takes one frame) or image
	Title string `json:"title,omitempty"`
	From  string `json:"from"` // video, photo of the live wallpaper, preview or your picture
}

// wallpaperFile is what the server hands out: a file on disk, or a picture in memory.
type wallpaperFile struct {
	path, preview string
	photo         []byte
}

var videoTypes = map[string]bool{".mp4": true, ".webm": true, ".m4v": true, ".mov": true, ".mkv": true, ".avi": true, ".wmv": true}
var pictureTypes = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true}

func displayID(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, `\`, "/"))
	return strings.TrimLeft(s, "/?.")
}

// screen is what is known about the dashboard's screen, to find it in Wallpaper Engine's settings.
type screen struct {
	names     []string // Windows' names for it, best first
	index     int      // its place in Windows' list
	left, top int
}

var numbers = regexp.MustCompile(`-?\d+`)

// savedWallpapers lists the wallpaper set for each screen in Wallpaper Engine's settings.
func savedWallpapers(config []byte) (map[string]string, error) {
	var root any
	if err := json.Unmarshal(bytes.TrimPrefix(config, []byte("\xef\xbb\xbf")), &root); err != nil {
		return nil, err
	}
	found := map[string]string{}
	var walk func(any)
	walk = func(v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		if sel, ok := m["selectedwallpapers"].(map[string]any); ok {
			for k, w := range sel {
				switch w := w.(type) {
				case string:
					if w != "" {
						found[k] = w
					}
				case map[string]any:
					if f, ok := w["file"].(string); ok && f != "" {
						found[k] = f
					}
				}
			}
		}
		for _, c := range m {
			walk(c)
		}
	}
	walk(root)
	return found, nil
}

// pickWallpaper chooses the entry for one screen. Wallpaper Engine can name screens by device,
// by number or by position, depending on its settings. how says which one matched.
func pickWallpaper(saved map[string]string, s screen) (file, how string) {
	keys := make([]string, 0, len(saved))
	for k := range saved {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	model := func(id string) string { // DISPLAY#MODEL#where it's plugged in
		if p := strings.Split(displayID(id), "#"); len(p) >= 3 && strings.HasPrefix(p[0], "display") {
			return p[1]
		}
		return ""
	}
	try := func(how string, match func(string) bool) (string, string) {
		for _, k := range keys {
			if match(k) {
				return saved[k], how
			}
		}
		return "", ""
	}
	for _, n := range s.names {
		if f, h := try("name", func(k string) bool { return displayID(k) == displayID(n) }); f != "" {
			return f, h
		}
	}
	for _, n := range s.names {
		if m := model(n); m != "" {
			if f, h := try("model", func(k string) bool { return model(k) == m }); f != "" {
				return f, h
			}
		}
	}
	if f, h := try("position", func(k string) bool {
		n := numbers.FindAllString(k, -1)
		return !strings.Contains(k, "#") && len(n) >= 2 && n[0] == strconv.Itoa(s.left) && n[1] == strconv.Itoa(s.top)
	}); f != "" {
		return f, h
	}
	if f, h := try("number", func(k string) bool { return strings.EqualFold(k, "Monitor"+strconv.Itoa(s.index)) }); f != "" {
		return f, h
	}
	if len(keys) == 1 {
		return saved[keys[0]], "only one"
	}
	return "", ""
}

// describe reads a wallpaper's project file for its title, type and preview picture.
func describe(file string) (title, video, preview string) {
	file = filepath.FromSlash(file)
	dir := filepath.Dir(file)
	var p struct{ Title, File, Preview, Type string }
	readJSON(filepath.Join(dir, "project.json"), &p)
	inside := func(name string) string { // project files come from other people: stay in their folder
		if name == "" || !filepath.IsLocal(filepath.FromSlash(name)) {
			return ""
		}
		f := filepath.Join(dir, filepath.FromSlash(name))
		if st, err := os.Stat(f); err != nil || !st.Mode().IsRegular() {
			return ""
		}
		return f
	}
	if ext := strings.ToLower(filepath.Ext(file)); videoTypes[ext] {
		video = inside(filepath.Base(file))
	} else if videoTypes[strings.ToLower(filepath.Ext(p.File))] {
		video = inside(p.File)
	}
	for _, n := range []string{p.Preview, "preview.jpg", "preview.png", "preview.gif"} {
		if f := inside(n); f != "" && pictureTypes[strings.ToLower(filepath.Ext(f))] {
			preview = f
			break
		}
	}
	return p.Title, video, preview
}

// look boils a picture down to a few colors, to tell a new wallpaper from the same one moving.
func look(img *image.RGBA) (out [48]int, blank bool) {
	b := img.Bounds()
	lo, hi := 255, 0
	for i := range 16 {
		x0, y0 := b.Dx()*(i%4)/4, b.Dy()*(i/4)/4
		n := 0
		for y := y0; y < y0+b.Dy()/4; y += 1 + b.Dy()/80 {
			for x := x0; x < x0+b.Dx()/4; x += 1 + b.Dx()/160 {
				p := img.Pix[img.PixOffset(x, y):]
				for c := range 3 {
					v := int(p[c])
					out[i*3+c] += v
					lo, hi = min(lo, v), max(hi, v)
				}
				n++
			}
		}
		for c := range 3 {
			out[i*3+c] /= max(n, 1)
		}
	}
	return out, hi-lo < 6
}

func differs(a, b [48]int) bool {
	sum := 0
	for i := range a {
		d := a[i] - b[i]
		sum += max(d, -d)
	}
	return sum/len(a) > 18
}

const wallpaperStuck = "the wallpaper didn't respond"

func pictureID(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:6])
}

func ownPicture() string { return filepath.Join(dataDir(), "background.jpg") }

func (a *App) setWallpaper(w *Wallpaper, f wallpaperFile, note string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.state.WallpaperNote = note
	if (w == nil && a.state.Wallpaper == nil) || (w != nil && a.state.Wallpaper != nil && *w == *a.state.Wallpaper) {
		return
	}
	a.state.Wallpaper, a.wallFile = w, f
	a.send(event("wallpaper", w))
}

// wallpaperFinder keeps what is known between looks.
type wallpaperFinder struct {
	choice    string
	saved     time.Time // when Wallpaper Engine last saved its settings
	file, how string
	trace     string // how the search went, for finding out why it failed

	photos, triedPhotos bool
	photo               []byte
	photoID             string
	photoAt             time.Time
	photoLook           [48]int
	photoTrace          string

	sceneOf, sceneID, sceneTrace string // the still made from a scene's own artwork
	scene                        []byte
}

func (f *wallpaperFinder) forget() {
	*f = wallpaperFinder{photos: f.photos, triedPhotos: f.triedPhotos}
}

// choice is a screen's name in Wallpaper Engine's settings when the user picked one, or empty to work it out.
func (f *wallpaperFinder) readSettings(choice string) {
	path, looked := wallpaperEngineConfig()
	if path == "" {
		f.file, f.trace = "", "Wallpaper Engine's settings weren't found; looked in "+strings.Join(looked, ", ")
		return
	}
	st, err := os.Stat(path)
	if err != nil || (st.ModTime().Equal(f.saved) && choice == f.choice) {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		f.trace = "can't read " + path + ": " + err.Error()
		return
	}
	saved, err := savedWallpapers(b)
	if err != nil {
		f.trace = "can't understand " + path + ": " + err.Error() // perhaps half written; look again
		return
	}
	f.saved, f.choice = st.ModTime(), choice
	s := thisScreen()
	file, how := saved[choice], "your choice"
	if file == "" {
		file, how = pickWallpaper(saved, s)
	}
	if file != f.file {
		f.photo, f.photoAt, f.photoLook = nil, time.Time{}, [48]int{}
	}
	keys := []string{}
	for k, v := range saved {
		keys = append(keys, k+" = "+v)
	}
	sort.Strings(keys)
	f.file, f.how = file, how
	f.trace = fmt.Sprintf("settings: %s; this screen: %+v; matched by: %q; saved: %s", path, s, how, strings.Join(keys, " | "))
}

// takePhoto photographs the live wallpaper now and then, never during a game. A playlist can
// change it without Wallpaper Engine saving that, so it looks again every 15 minutes.
func (f *wallpaperFinder) takePhoto(gaming bool) {
	if gaming {
		if f.photo == nil {
			f.photoTrace = "waiting for the game to close"
		}
		return
	}
	if !f.photos || time.Since(f.photoAt) < 15*time.Minute {
		return
	}
	f.photoAt = time.Now()
	done := func() {}
	if !f.triedPhotos {
		f.triedPhotos = true
		if f.photos, done = firstTry("wallpaper-first-run"); !f.photos {
			f.photoTrace = "turned off after a crash"
			return
		}
	}
	img, why := photographWallpaper()
	done()
	f.photoTrace = why
	if why == wallpaperStuck {
		f.photos = false // asking again would only pile up
	}
	if img == nil {
		return
	}
	defer debug.FreeOSMemory()
	l, blank := look(img)
	if blank {
		f.photoTrace = "the photo came out empty"
		return
	}
	if f.photo != nil && !differs(l, f.photoLook) {
		return
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}) == nil {
		f.photo, f.photoLook, f.photoID = buf.Bytes(), l, pictureID("photo", time.Now().String())
	}
}

// readScene makes the still once for each wallpaper, also when its file changes.
func (f *wallpaperFinder) readScene(preview string) {
	file := filepath.FromSlash(f.file)
	st, err := os.Stat(file)
	if err != nil || strings.ToLower(filepath.Ext(file)) != ".pkg" {
		f.scene, f.sceneOf, f.sceneTrace = nil, "", "not a scene file"
		return
	}
	of := pictureID(file, st.ModTime().String())
	if of == f.sceneOf {
		return
	}
	defer debug.FreeOSMemory()
	f.sceneOf, f.sceneID = of, pictureID("scene", of)
	if f.scene, f.sceneTrace, err = scenePicture(file, preview); err != nil {
		f.sceneTrace = err.Error()
	}
}

// wallpaperChoices lists what's on each screen, to pick from in Settings.
func wallpaperChoices() []wallpaperChoice {
	out := []wallpaperChoice{}
	path, _ := wallpaperEngineConfig()
	if path == "" {
		return out
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	saved, _ := savedWallpapers(b)
	for k, file := range saved {
		title, _, _ := describe(file)
		if title == "" {
			title = k
		}
		out = append(out, wallpaperChoice{k, title})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

type wallpaperChoice struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// setBackgroundFrom takes "wallpaper", "wallpaper:<screen>" or "picture".
func setBackgroundFrom(c *Config, from string) error {
	if from != "picture" && from != "wallpaper" && !strings.HasPrefix(from, "wallpaper:") || len(from) > 500 || hasControl(from) {
		return errors.New("the background comes from the wallpaper or a picture")
	}
	c.BackgroundFrom = from
	return nil
}

func (f *wallpaperFinder) find(gaming bool, choice string) (*Wallpaper, wallpaperFile, string) {
	f.readSettings(choice)
	title, video, preview := "", "", ""
	if f.file != "" {
		title, video, preview = describe(f.file)
	}
	if video != "" {
		return &Wallpaper{ID: pictureID(video), Kind: "video", Title: title, From: "video"}, wallpaperFile{path: video, preview: preview}, f.trace
	}
	if f.file != "" {
		f.readScene(preview)
	}
	f.takePhoto(gaming)
	note := fmt.Sprintf("%s; title: %q; preview: %q; photo: %s; artwork: %s", f.trace, title, preview, f.photoTrace, f.sceneTrace)
	if f.photo != nil {
		return &Wallpaper{ID: f.photoID, Kind: "image", Title: title, From: "photo of the live wallpaper"}, wallpaperFile{photo: f.photo}, note
	}
	if f.scene != nil && f.file != "" {
		return &Wallpaper{ID: f.sceneID, Kind: "image", Title: title, From: "artwork"}, wallpaperFile{photo: f.scene}, note
	}
	if preview != "" {
		return &Wallpaper{ID: pictureID(preview), Kind: "image", Title: title, From: "preview"}, wallpaperFile{path: preview}, note
	}
	return nil, wallpaperFile{}, note
}

func (a *App) wallpaperLoop() {
	f := &wallpaperFinder{photos: true}
	for {
		cfg := a.config()
		gaming := a.isBusy(cfg.GameMode) // a photo during a film could make it stutter
		switch {
		case cfg.Background == "off":
			f.forget()
			a.setWallpaper(nil, wallpaperFile{}, "off")
		case cfg.BackgroundFrom == "picture":
			f.forget()
			if st, err := os.Stat(ownPicture()); err == nil {
				a.setWallpaper(&Wallpaper{ID: pictureID("own", st.ModTime().String()), Kind: "image", From: "your picture"}, wallpaperFile{path: ownPicture()}, "")
			} else {
				a.setWallpaper(nil, wallpaperFile{}, "no picture chosen yet")
			}
		default:
			_, choice, _ := strings.Cut(cfg.BackgroundFrom, ":")
			a.setWallpaper(f.find(gaming, choice))
		}
		pause := 20 * time.Second
		if gaming {
			pause = time.Minute
		}
		select {
		case <-a.quit:
			return
		case <-a.wallWake:
		case <-time.After(pause):
		}
	}
}

func (a *App) serveWallpaper(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	f, cur := a.wallFile, a.state.Wallpaper
	a.mu.Unlock()
	if cur == nil || r.PathValue("id") != cur.ID {
		http.NotFound(w, r)
		return
	}
	path := f.path
	if r.URL.Query().Has("preview") {
		path = f.preview
	} else if f.photo != nil {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(f.photo)
		return
	}
	if ext := strings.ToLower(filepath.Ext(path)); !videoTypes[ext] && !pictureTypes[ext] {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, path)
}

func setBackground(c *Config, style string, solid int) error {
	if style != "off" && style != "blur" && style != "clear" {
		return errors.New("background must be off, blur or clear")
	}
	if solid < 0 || solid > 100 {
		return errors.New("panel strength goes from 0 to 100")
	}
	c.Background = style
	if solid > 0 && style == "blur" {
		c.SolidBlur = solid
	} else if solid > 0 && style == "clear" {
		c.SolidClear = solid
	}
	return nil
}

func (a *App) saveOwnPicture(r *http.Request) error {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return errors.New("that picture is too large")
	}
	if _, err := jpeg.DecodeConfig(bytes.NewReader(b)); err != nil {
		return errors.New("that isn't a picture I can use")
	}
	tmp := ownPicture() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, ownPicture()); err != nil {
		return err
	}
	err = a.changeConfig(func(c *Config) error { c.BackgroundFrom = "picture"; return nil })
	wake(a.wallWake)
	return err
}
