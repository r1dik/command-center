package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

// TestStandInWindow isn't a test: TestCloseProgram runs this program again under other names.
func TestStandInWindow(t *testing.T) {
	how := os.Getenv("STAND_IN_WINDOW")
	if how == "" {
		t.Skip("only for TestCloseProgram")
	}
	runtime.LockOSThread()
	var h uintptr
	if how != "tray" {
		h, _, _ = user32.NewProc("CreateWindowExW").Call(0, wideText("STATIC"), wideText("Stand-in"), 0x10cf0000, 50, 50, 300, 200, 0, 0, 0, 0)
		if h == 0 {
			t.Fatal("no window")
		}
	}
	busy := make([]byte, 200<<20)
	for i := range busy {
		busy[i] = byte(i)
	}
	var m [48]byte
	msg := uintptr(unsafe.Pointer(&m[0]))
	for end := time.Now().Add(50 * time.Second); time.Now().Before(end); {
		for r := uintptr(1); r != 0; {
			if r, _, _ = user32.NewProc("PeekMessageW").Call(msg, 0, 0, 0, 1); r != 0 {
				user32.NewProc("DispatchMessageW").Call(msg)
			}
		}
		if v, _, _ := user32.NewProc("IsWindow").Call(h); how == "polite" && v == 0 {
			return
		}
		for next := time.Now().Add(20 * time.Millisecond); time.Now().Before(next); { // keeps one core busy
		}
	}
	runtime.KeepAlive(busy)
}

func TestCloseProgram(t *testing.T) {
	roots := ownRoots
	ownRoots = func() []uint32 { return nil }
	defer func() { ownRoots = roots }()
	a, _ := testApp(t)
	a.demo = false
	a.cfg.Games = []Game{{Name: "Stand-in game", Exes: []string{"standingame.exe"}}, {Name: "Another", Exes: []string{"anothergame.exe"}}}
	a.state.Games = []GameState{{Name: "Stand-in game", Running: true}, {Name: "Another"}}
	d := t.TempDir()
	ended := map[string]chan struct{}{}
	start := func(name, how string) {
		exe := filepath.Join(d, name+".exe")
		in, _ := os.Open(os.Args[0])
		out, _ := os.Create(exe)
		io.Copy(out, in)
		in.Close()
		out.Close()
		c := exec.Command(exe, "-test.run=^TestStandInWindow$")
		c.Env = append(os.Environ(), "STAND_IN_WINDOW="+how)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		ch := make(chan struct{})
		ended[name] = ch
		go func() { c.Wait(); close(ch) }()
		t.Cleanup(func() { c.Process.Kill(); <-ch })
	}
	open := func(name string) bool {
		select {
		case <-ended[name]:
			return false
		default:
			return true
		}
	}
	start("StandInGame", "polite")
	start("AnotherGame", "polite")
	start("EasyAntiCheat", "polite")
	start("Polite", "polite")
	start("Stubborn", "stays")
	start("Hidden", "tray")
	time.Sleep(2 * time.Second)

	began := time.Now()
	l := a.slowPrograms()
	t.Log("the first look takes", time.Since(began))
	began = time.Now()
	l = a.slowPrograms()
	t.Log("the next one", time.Since(began), "after the last")
	t.Log(l.Says)
	seen := map[string]SlowProgram{}
	for _, x := range l.Programs {
		t.Logf("%+v", x)
		seen[x.ID] = x
	}
	if g := seen[gameID]; l.Programs[0].ID != gameID || g.Kind != "game" || g.Name != "Stand-in game" || g.CPU < 3 || g.Memory < .1 || g.Memory > 1 {
		t.Errorf("the game: %+v", g)
	}
	if x, ok := seen["easyanticheat.exe"]; ok && x.Kind != "guard" {
		t.Errorf("%+v", x)
	}
	for _, id := range []string{gameID, "anothergame.exe", "easyanticheat.exe", selfID, "explorer.exe", "svchost.exe"} {
		for _, force := range []bool{false, true} {
			if r, err := a.closeProgram(id, force); err == nil && id != selfID && id != "explorer.exe" {
				t.Error(id, "can be closed", r)
			}
		}
	}
	if r, err := a.closeProgram("standingame.exe", true); err != nil || r.Left != 0 || !open("StandInGame") {
		t.Error("the game by its program's name", r, err)
	}
	time.Sleep(500 * time.Millisecond)
	for _, n := range []string{"StandInGame", "AnotherGame", "EasyAntiCheat", "Polite"} {
		if !open(n) {
			t.Fatal(n, "was closed")
		}
	}

	if r, err := a.closeProgram("polite.exe", false); err != nil || r.Left != 0 {
		t.Error("polite", r, err)
	}
	time.Sleep(200 * time.Millisecond)
	if open("Polite") {
		t.Error("it's still there")
	}
	if r, err := a.closeProgram("stubborn.exe", false); err != nil || r.Left != 1 || r.Says != stillOpen || !open("Stubborn") {
		t.Error("stubborn", r, err)
	}
	if r, err := a.closeProgram("hidden.exe", false); err != nil || r.Left != 1 || !open("Hidden") {
		t.Error("without a window", r, err)
	}
	for _, id := range []string{"stubborn.exe", "hidden.exe"} {
		if r, err := a.closeProgram(id, true); err != nil || r.Left != 0 {
			t.Error("by force", id, r, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if open("Stubborn") || open("Hidden") || !open("StandInGame") {
		t.Error("the wrong ones ended")
	}
	if r, err := a.closeProgram("nobody.exe", true); err != nil || r.Left != 0 {
		t.Error("one that has closed", r, err)
	}
}
