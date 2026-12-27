package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// repo is filled in by the release build with the GitHub repository that built it.
// Updates only ever come from there, and only when the user presses the button.
var repo = ""

const github = "https://api.github.com"

var apiBase = github // changed only when rehearsing an update

const (
	appAsset    = "CommandCenter.exe"
	helperAsset = "ServerHelper.exe"
)

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}

type release struct {
	Tag    string  `json:"tag_name"`
	Assets []asset `json:"assets"`
}

func (r release) version() string { return strings.TrimPrefix(r.Tag, "v") }

var versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// newer reports whether version a is later than b. Anything malformed counts as not newer.
func newer(a, b string) bool {
	if !versionRe.MatchString(a) || !versionRe.MatchString(b) {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range x {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

type updater struct {
	api  string // tests point this elsewhere
	http *http.Client
}

func newUpdater() *updater {
	return &updater{apiBase, &http.Client{Timeout: 5 * time.Minute}}
}

func (u *updater) latest(ctx context.Context) (release, error) {
	var rel release
	if repo == "" {
		return rel, errors.New("this copy wasn't built by a release, so it can't update itself")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u.api+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return rel, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	r, err := u.http.Do(req)
	if err != nil {
		return rel, errors.New("couldn't reach GitHub")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return rel, fmt.Errorf("GitHub answered with error %d", r.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&rel) != nil || !versionRe.MatchString(rel.version()) {
		return rel, errors.New("GitHub sent a release I can't read")
	}
	return rel, nil
}

// fetch downloads one file of a release and checks it against the fingerprint GitHub lists.
func (u *updater) fetch(ctx context.Context, rel release, name, to string) error {
	for _, a := range rel.Assets {
		if a.Name != name {
			continue
		}
		want, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || len(want) != 64 {
			return errors.New("the download has no fingerprint to check, so I didn't use it")
		}
		if p, err := url.Parse(a.URL); err != nil || (u.api == github && (p.Scheme != "https" || p.Host != "github.com" || !strings.HasPrefix(p.Path, "/"+repo+"/releases/download/"))) {
			return errors.New("the download points somewhere unexpected, so I didn't use it")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
		if err != nil {
			return err
		}
		r, err := u.http.Do(req)
		if err != nil {
			return errors.New("the download failed")
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return fmt.Errorf("the download failed with error %d", r.StatusCode)
		}
		f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, 64<<20))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil && hex.EncodeToString(h.Sum(nil)) != strings.ToLower(want) {
			err = errors.New("the download didn't match its fingerprint, so I threw it away")
		}
		if err != nil {
			os.Remove(to)
		}
		return err
	}
	return fmt.Errorf("the release has no %s", name)
}

// swap puts the new program in place of the running one. Windows allows renaming a running
// program but not overwriting it, so the old one is moved aside and deleted on a later start.
func swap(exe, fresh string) error {
	old := fmt.Sprintf("%s.old-%d", exe, time.Now().UnixNano())
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("couldn't replace the program: %w", err)
	}
	if err := os.Rename(fresh, exe); err != nil {
		os.Rename(old, exe)
		return fmt.Errorf("couldn't replace the program: %w", err)
	}
	return nil
}

func cleanOld() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	old, _ := filepath.Glob(exe + ".old-*")
	for _, f := range old {
		os.Remove(f) // fails while a copy is still running; the next start tries again
	}
}

func (u *updater) install(ctx context.Context, rel release, name string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	fresh := strings.TrimSuffix(exe, ".exe") + ".new.exe"
	if err := u.fetch(ctx, rel, name, fresh); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, fresh, "version") // make sure it runs before trusting it
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != rel.version() {
		os.Remove(fresh)
		return errors.New("the new version didn't start properly, so I kept this one")
	}
	return swap(exe, fresh)
}

type UpdateState struct {
	Version string `json:"version"`
	App     bool   `json:"app"`
	Helper  bool   `json:"helper"`
}

// checkUpdate asks GitHub for the newest release and returns what can be updated, or nil.
func (a *App) checkUpdate(ctx context.Context) (*UpdateState, error) {
	rel, err := newUpdater().latest(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.latest = rel
	a.state.Update = a.updateState()
	return a.state.Update, nil
}

func (a *App) updateLoop() {
	for {
		a.checkUpdate(context.Background())
		select {
		case <-a.quit:
			return
		case <-time.After(15 * time.Minute):
		}
	}
}

// updateState must be called with a.mu held.
func (a *App) updateState() *UpdateState {
	v := a.latest.version()
	s := UpdateState{v, newer(v, version), a.helperVersion != "" && newer(v, a.helperVersion)}
	if !s.App && !s.Helper {
		return nil
	}
	return &s
}

func (a *App) update(ctx context.Context) error {
	if !a.updating.TryLock() {
		return errors.New("already updating")
	}
	defer a.updating.Unlock()
	u := newUpdater()
	rel, err := u.latest(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.latest = rel
	s := a.updateState()
	cfg := *a.cfg
	a.mu.Unlock()
	if s == nil {
		return errors.New("everything is already up to date")
	}
	if s.Helper {
		if err := agentCall(&http.Client{Timeout: 3 * time.Minute}, cfg, "POST", "/update", nil, nil); err != nil {
			return fmt.Errorf("the server helper didn't update: %w", err)
		}
	}
	if s.App {
		if err := u.install(ctx, rel, appAsset); err != nil {
			return err
		}
		a.respawn.Store(true)
		a.mu.Lock()
		a.send(event("closing", nil)) // the page lets go of framed pages, which could ask before closing
		a.mu.Unlock()
		time.AfterFunc(300*time.Millisecond, a.stop)
	}
	return nil
}
