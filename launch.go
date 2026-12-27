package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A game page served from this PC only works while its app is open. The app that answers there is
// remembered, so the Open button can start it later. Only a program seen serving that page can be
// started, only by a press in the window, and there's no way to name another one.

// localPort is the port of a page on this PC, or 0.
func localPort(page string) int {
	u, err := url.Parse(page)
	if err != nil || !isLoopbackHost(u.Hostname()) {
		return 0
	}
	if u.Port() == "" {
		return map[string]int{"http": 80, "https": 443}[u.Scheme]
	}
	n, _ := strconv.Atoi(u.Port())
	return n
}

var optionsRe = regexp.MustCompile(`^--?[A-Za-z0-9][\w-]*(=[\w.-]+)?$`)

func checkOptions(s string) error {
	f := strings.Fields(s)
	for _, o := range f {
		if !optionsRe.MatchString(o) {
			return errors.New("start options look like --quiet or --mode=small")
		}
	}
	if len(f) > 8 || len(s) > 200 {
		return errors.New("too many start options")
	}
	return nil
}

// startable leaves out programs that only run other things: started alone they'd do nothing useful.
func startable(path string) bool {
	low := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	name := low[strings.LastIndex(low, "/")+1:]
	base := strings.TrimSuffix(name, ".exe")
	if base == name || strings.Contains(low, ":/windows/") {
		return false
	}
	for _, r := range []string{"node", "python", "java", "ruby", "php", "dotnet", "deno", "bun", "powershell", "pwsh", "cmd", "com.docker", "docker", "wsl", "ssh", "commandcenter"} {
		if strings.HasPrefix(base, r) {
			return false
		}
	}
	return true
}

func (a *App) learnApp(page string) {
	path := listeningApp(localPort(page))
	if path == "" || !startable(path) {
		return
	}
	if self, err := os.Executable(); err == nil && strings.EqualFold(self, path) {
		return
	}
	if a.config().Apps[page] == path {
		return
	}
	a.changeConfig(func(c *Config) error {
		apps := map[string]string{page: path}
		for _, g := range c.Games { // forget pages that are gone
			if p, ok := c.Apps[g.URL]; ok && g.URL != page {
				apps[g.URL] = p
			}
		}
		c.Apps = apps
		return nil
	})
}

func (a *App) startApp(name string) error {
	cfg := a.config()
	for _, g := range cfg.Games {
		if g.Name != name {
			continue
		}
		path := cfg.Apps[g.URL]
		if path == "" || localPort(g.URL) == 0 {
			return fmt.Errorf("start the %s app yourself this once, so it can be remembered", name)
		}
		if !a.starting.TryLock() {
			return errors.New("still starting")
		}
		defer a.starting.Unlock()
		client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		up := func() bool { return probe(client, Service{g.Name, g.URL}).Up }
		if up() {
			return nil
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("the %s app has moved. Start it yourself this once", name)
		}
		if err := launch(path, strings.Fields(g.Options)); err != nil {
			return fmt.Errorf("Windows couldn't start the %s app: %w", name, err)
		}
		for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(700 * time.Millisecond) {
			if up() {
				a.mu.Lock()
				for i := range a.state.Games {
					if a.state.Games[i].URL == g.URL {
						a.state.Games[i].Ready = true
					}
				}
				a.mu.Unlock()
				return nil
			}
		}
		return fmt.Errorf("the %s app was started but its page isn't answering yet", name)
	}
	return errors.New("no game with that name")
}
