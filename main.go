package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	version     = "0.12.1"
	windowTitle = "Command Center"
)

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	} else if strings.Contains(strings.ToLower(filepath.Base(os.Args[0])), "helper") {
		mode = "helper-open"
	}
	var err error
	switch mode {
	case "version":
		fmt.Println(version)
	case "cores": // as administrator, see cores.go
		if len(os.Args) != 3 {
			os.Exit(1)
		}
		err = runCores(os.Args[2])
	case "watch": // see clear.go
		if len(os.Args) != 3 {
			os.Exit(1)
		}
		err = runWatch(os.Args[2])
	case "mcp":
		err = runBridge(os.Stdin, os.Stdout)
	case "helper": // what every version starts after an update
		if err = openHelper(true, false); err != nil {
			note("%v", err)
		}
	case "helper-open":
		atSignIn := startedAtSignIn()
		if err = openHelper(atSignIn, atSignIn); err != nil && !atSignIn {
			alert(err.Error())
		} else if err != nil {
			note("%v", err)
		}
	case "helper-run":
		err = runHelper()
	case "", "serve", "demo", "updated":
		if err = runDashboard(mode); err != nil {
			alert(err.Error())
		}
	default:
		err = fmt.Errorf("unknown mode %q", mode)
	}
	if err != nil {
		os.Exit(1)
	}
}

func alreadyRunning(port int) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		return false
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 64))
	return string(b) == "command-center"
}

func runDashboard(mode string) error {
	cleanOld()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	soft, port := cfg.SoftRender, cfg.Port
	login := fmt.Sprintf("http://127.0.0.1:%d/login?k=%s", port, cfg.UIToken)
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	for i := 0; err != nil && mode == "updated" && i < 40; i++ { // the old version is still closing
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	}
	if err != nil {
		if alreadyRunning(port) {
			if showWindow() {
				return nil
			}
			return openWindow(login, soft)
		}
		return fmt.Errorf("Port %d is taken by another program. Change \"port\" in %s and open Command Center again.", port, configPath())
	}
	beQuiet(cfg.OffVCache)
	app := newApp(cfg, mode == "demo")
	if err := app.bringNew(); err != nil {
		return err
	}
	srv := &http.Server{Handler: app.handler(port), ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	go app.run()
	winErr := make(chan error, 1)
	window := mode == "" || mode == "updated"
	go app.setupLoop()
	if mode != "demo" {
		go app.updateLoop()
		go mediaLoop(app)
		go mixerLoop(app)
		go app.upNextLoop()
		go app.osrsLoop()
		go app.internetLoop()
		go app.mealsLoop()
		go app.wallpaperLoop()
		go colorLoop(app)
		go app.clearLoop()
		go app.remoteLoop()
		defer app.mover.putBack(true)
	}
	if window {
		closeWindows() // left behind by a copy that has ended
		go func() { winErr <- openWindow(login, soft) }()
		select {
		case err := <-winErr:
			if err != nil {
				return err
			}
			app.stop()
		case <-app.quit:
		}
	}
	<-app.quit
	time.Sleep(150 * time.Millisecond)
	if window {
		closeWindows()
	}
	app.mover.putBack(true)
	app.remoteQuit(app.respawn.Load())
	if app.respawn.Load() {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		srv.Close()
		return exec.Command(exe, "updated").Start()
	}
	return nil
}
