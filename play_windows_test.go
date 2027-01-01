package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestOpenPlayer opens a stand-in for the media app, remembers where it is, and brings it forward.
func TestOpenPlayer(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "Stream Player.exe")
	b, _ := os.ReadFile(os.Args[0])
	os.WriteFile(exe, b, 0o700)
	begin := func(path, window string) {
		c := exec.Command(path, "-test.run=^TestStandInGame$")
		c.Env = append(os.Environ(), "STAND_IN_GAME=idle", "STAND_IN_WINDOW="+window)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		time.Sleep(700 * time.Millisecond)
	}
	a, _ := testApp(t)
	if runningPlayer() != "" {
		t.Skip("one is open here")
	}
	a.rememberPlayer(processNames())
	if a.cfg.Player != "" {
		t.Error("remembered one that isn't open", a.cfg.Player)
	}
	begin(exe, "small")
	a.rememberPlayer(processNames())
	if got, _ := filepath.EvalSymlinks(a.cfg.Player); !isFile(a.cfg.Player) || baseName(got) != "Stream Player.exe" {
		t.Error("not remembered:", a.cfg.Player)
	}
	front, _ := foreground()
	t.Log("in front:", front)
	if ok := bringForward(playerName, 3*time.Second); !ok {
		t.Log("didn't get to the front here")
	}
}
