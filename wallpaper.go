package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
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

// selectedWallpaper finds the wallpaper set for a display in Wallpaper Engine's settings.
// ids are the names that display may go by, best first.
func selectedWallpaper(config []byte, ids []string) string {
	var root any
	if json.Unmarshal(config, &root) != nil {
		return ""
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
					found[displayID(k)] = w
				case map[string]any:
					if f, ok := w["file"].(string); ok && f != "" {
						found[displayID(k)] = f
					}
				}
			}
		}
		for _, c := range m {
			walk(c)
		}
	}
	walk(root)
	for _, id := range ids {
		if f := found[displayID(id)]; f != "" {
			return f
		}
	}
	if len(found) == 1 { // one wallpaper across every screen
		for _, f := range found {
			return f
		}
	}
	return ""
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

func pictureID(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:6])
}

func ownPicture() string { return filepath.Join(dataDir(), "background.jpg") }

func (a *App) setWallpaper(w *Wallpaper, f wallpaperFile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if (w == nil && a.state.Wallpaper == nil) || (w != nil && a.state.Wallpaper != nil && *w == *a.state.Wallpaper) {
		return
	}
	a.state.Wallpaper, a.wallFile = w, f
	a.send(event("wallpaper", w))
}

func (a *App) wallpaperLoop() {
	var lastConfig time.Time
	var lastPhoto time.Time
	var lastLook [48]int
	lastFile, from := "", ""
	photos, tried := true, false
	for {
		cfg := a.config()
		gaming := a.isGaming(cfg.GameMode)
		if cfg.BackgroundFrom != from { // start over when the source changes
			from, lastConfig, lastFile = cfg.BackgroundFrom, time.Time{}, ""
		}
		switch {
		case cfg.Background == "off":
			lastConfig, lastFile = time.Time{}, ""
			a.setWallpaper(nil, wallpaperFile{})
		case cfg.BackgroundFrom == "picture":
			if st, err := os.Stat(ownPicture()); err == nil {
				a.setWallpaper(&Wallpaper{ID: pictureID("own", st.ModTime().String()), Kind: "image", From: "your picture"}, wallpaperFile{path: ownPicture()})
			} else {
				a.setWallpaper(nil, wallpaperFile{})
			}
		default:
			path := wallpaperEngineConfig()
			st, err := os.Stat(path)
			if path == "" || err != nil {
				a.setWallpaper(nil, wallpaperFile{})
				break
			}
			if !st.ModTime().Equal(lastConfig) {
				b, err := os.ReadFile(path)
				if err != nil {
					break // being written; look again shortly
				}
				lastConfig = st.ModTime()
				if file := selectedWallpaper(b, displayNames()); file != lastFile {
					lastFile, lastPhoto, lastLook = file, time.Time{}, [48]int{}
				}
			}
			title, video, preview := "", "", ""
			if lastFile != "" {
				title, video, preview = describe(lastFile)
			}
			if video != "" {
				a.setWallpaper(&Wallpaper{ID: pictureID(video), Kind: "video", Title: title, From: "video"}, wallpaperFile{path: video, preview: preview})
				break
			}
			// Take a photo of the live wallpaper now and then, never during a game. A playlist can
			// change it without Wallpaper Engine saving that, so look again every 15 minutes.
			if photos && !gaming && time.Since(lastPhoto) > 15*time.Minute {
				lastPhoto = time.Now()
				done := func() {}
				if !tried {
					tried = true
					photos, done = firstTry("wallpaper-first-run")
				}
				if photos {
					img := photographWallpaper()
					done()
					if img != nil {
						l, blank := look(img)
						if !blank && differs(l, lastLook) {
							var buf bytes.Buffer
							if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}) == nil {
								lastLook = l
								a.setWallpaper(&Wallpaper{ID: pictureID("photo", time.Now().String()), Kind: "image", Title: title, From: "photo of the live wallpaper"}, wallpaperFile{photo: buf.Bytes()})
							}
						}
						img = nil
						debug.FreeOSMemory()
					}
				}
			}
			if lastLook == ([48]int{}) { // no photo of this one
				if preview != "" {
					a.setWallpaper(&Wallpaper{ID: pictureID(preview), Kind: "image", Title: title, From: "preview"}, wallpaperFile{path: preview})
				} else {
					a.setWallpaper(nil, wallpaperFile{})
				}
			}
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
