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
	version     = "0.6.1"
	windowTitle = "Command Center"
)

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	} else if strings.Contains(strings.ToLower(filepath.Base(os.Args[0])), "helper") {
		mode = "helper"
	}
	var err error
	switch mode {
	case "version":
		fmt.Println(version)
	case "mcp":
		err = runBridge(os.Stdin, os.Stdout)
	case "helper":
		if err = runAgent(); err != nil {
			fmt.Println("The helper stopped:", err)
			time.Sleep(20 * time.Second) // long enough to read before the window closes
		}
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
			return openWindow(login, soft)
		}
		return fmt.Errorf("Port %d is taken by another program. Change \"port\" in %s and open Command Center again.", port, configPath())
	}
	beQuiet(cfg.OffVCache)
	app := newApp(cfg, mode == "demo")
	srv := &http.Server{Handler: app.handler(port), ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	go app.run()
	winErr := make(chan error, 1)
	window := mode == "" || mode == "updated"
	if mode != "demo" {
		go app.updateLoop()
		go mediaLoop(app)
		go mixerLoop(app)
		go app.upNextLoop()
		go app.wallpaperLoop()
	}
	if window {
		start := time.Now()
		go func() { winErr <- openWindow(login, soft) }()
		select {
		case err := <-winErr:
			if err != nil && time.Since(start) < 5*time.Second {
				return err
			}
			if time.Since(start) < 5*time.Second {
				<-app.quit // an older window took over; stay until Quit is pressed
			}
			app.stop()
			window = false
		case <-app.quit:
		}
	}
	<-app.quit
	time.Sleep(150 * time.Millisecond)
	if window {
		closeWindow()
		select {
		case <-winErr:
		case <-time.After(6 * time.Second):
		}
	}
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
