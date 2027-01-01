package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// TestStandInGame isn't a test: TestBound runs this program again under another name to have
// something that works like a game.
func TestStandInGame(t *testing.T) {
	how := os.Getenv("STAND_IN_GAME")
	if how == "" {
		t.Skip("only for TestBound")
	}
	if at := os.Getenv("STAND_IN_WINDOW"); at != "" {
		go standInWindow(at)
	}
	spin := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); {
		}
	}
	runtime.LockOSThread()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); {
		switch how {
		case "nonstop":
			spin(16 * time.Millisecond)
		case "capped": // 6 of every 16 ms, like a frame cap with time to spare
			next := time.Now().Add(16 * time.Millisecond)
			spin(6 * time.Millisecond)
			time.Sleep(time.Until(next))
		case "idle":
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// standInWindow opens a window that fills the main screen the way a game's does, or a small one in front.
func standInWindow(kind string) {
	runtime.LockOSThread()
	metric := user32.NewProc("GetSystemMetrics")
	w, _, _ := metric.Call(0)
	h, _, _ := metric.Call(1)
	style, x := uintptr(0x90000000), uintptr(0) // no border
	if kind == "small" {
		style, x, w, h = 0x10cf0000, 60, 500, 300
	}
	if kind == "maximized" {
		style, x, w, h = 0x11cf0000, 60, 500, 300
	}
	class, _ := syscall.UTF16PtrFromString("Static")
	win, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(class)), style, x, x, w, h, 0, 0, 0, 0)
	if kind == "minimized" {
		pShowWindow.Call(win, 6)
	}
	pForeground.Call(win)
	var msg [64]byte
	for { // a window has to answer Windows now and then
		for {
			if r, _, _ := user32.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 1); r == 0 {
				break
			}
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg[0])))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestBoundSecondScreen plays a game that isn't in Settings and then uses another program, as with
// a chat on a second screen.
func TestBoundSecondScreen(t *testing.T) {
	was := fullscreenApp
	defer func() { fullscreenApp = was }()
	d := t.TempDir()
	begin := func(name, how, window string) *exec.Cmd {
		exe := filepath.Join(d, name)
		if !isFile(exe) {
			b, _ := os.ReadFile(os.Args[0])
			os.WriteFile(exe, b, 0o700)
		}
		c := exec.Command(exe, "-test.run=^TestStandInGame$")
		c.Env = append(os.Environ(), "STAND_IN_GAME="+how, "STAND_IN_WINDOW="+window)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		time.Sleep(700 * time.Millisecond)
		return c
	}
	a, _ := testApp(t)
	a.demo = false
	sees := func(what string, want *exec.Cmd) {
		t.Helper()
		front, _ := foreground()
		began := time.Now()
		g, ok := a.unlistedGame(listRunning())
		t.Logf("%s: %+v %v, in front %d, full %v, Windows says %v, took %v", what, g, ok, front.pid, fullWindows(), was(), time.Since(began))
		if want == nil && ok || want != nil && (!ok || g.pid != uint32(want.Process.Pid)) {
			t.Errorf("%s: wrong", what)
		}
		time.Sleep(2100 * time.Millisecond) // it looks again after two seconds
	}
	fullscreenApp = func() bool { return true } // the test machine may see that differently
	begin("Notes.exe", "idle", "maximized")
	sees("an ordinary window, maximized", nil)
	begin("SnippingTool.exe", "nonstop", "full")
	sees("a screen tool", nil)
	begin("Stream Player.exe", "nonstop", "full")
	sees("a media app", nil)
	if a.isGaming("auto") || !a.isBusy("auto") {
		t.Error("a media app slows the dashboard down")
	}
	film := begin("Film.exe", "idle", "full")
	if !a.isGaming("auto") {
		t.Error("an unknown program that fills a screen should count as a game")
	}
	sees("a film", film)
	game := begin("RacingGame.exe", "nonstop", "full")
	sees("a game next to it", game)
	chat := begin("Chatty.exe", "idle", "small")
	if f, _ := foreground(); f.pid != uint32(chat.Process.Pid) {
		t.Log("the chat didn't get to the front here", f.pid)
	}
	sees("the chat in front", game)
	begin("Busy.exe", "nonstop", "small")
	sees("a busy program in front", game)
	game.Process.Kill()
	game.Wait()
	sees("the game closed", film)
}

// TestBound reads real threads of a real program, with a stand-in for the graphics card's library.
func TestBound(t *testing.T) {
	gcc, err := exec.LookPath("gcc")
	if err != nil {
		t.Skip("needs gcc for the stand-in library")
	}
	d := filepath.Join(os.TempDir(), "cc-bound") // not t.TempDir: a loaded library can't be deleted
	os.MkdirAll(d, 0o700)
	dll := filepath.Join(d, "nvml.dll")
	if out, err := exec.Command(gcc, "-shared", "-o", dll, filepath.Join("testdata", "nvml.c")).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	was := nvmlPath
	nvmlPath = dll
	defer func() { nvmlPath = was }()
	set := func(k, v string) { t.Setenv(k, v) }
	set("FAKE_CLOCK", "2700")
	set("FAKE_LATEST", "1") // the latest reading is off on purpose: the readings kept in between count
	set("FAKE_LOAD", "60")
	s := newSource()
	if s.gpu == nil || s.gpu.name != "Stand-in card" {
		t.Fatal("the stand-in library didn't load")
	}

	exe := filepath.Join(t.TempDir(), "StandInGame.exe")
	in, _ := os.Open(os.Args[0])
	out, _ := os.Create(exe)
	io.Copy(out, in)
	in.Close()
	out.Close()
	a, _ := testApp(t)
	a.cfg.Games = []Game{{Name: "Stand-in", Exes: []string{"standingame.exe"}}}
	a.state.Games = []GameState{{Name: "Stand-in"}}

	read := func() *Bound {
		m := map[string]float64{}
		s.read(m)
		return s.bound(a, m)
	}
	if b := read(); b != nil || s.list != nil {
		t.Error("looked while nothing runs", b)
	}
	play := func(how string) func() {
		c := exec.Command(exe, "-test.run=^TestStandInGame$")
		c.Env = append(os.Environ(), "STAND_IN_GAME="+how)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		a.state.Games[0].Running = true
		return func() { c.Process.Kill(); c.Wait() }
	}
	game := "Stand-in"
	expect := func(what, by string, low, high float64) {
		t.Helper()
		var b *Bound
		for range 3 {
			time.Sleep(time.Second)
			b = read()
		}
		if b == nil {
			t.Errorf("%s: nothing", what)
			return
		}
		t.Logf("%s: %+v", what, *b)
		if b.By != by || b.Thread < low || b.Thread > high || b.Game != game {
			t.Errorf("%s: wrong, want %s with a thread at %v to %v", what, by, low, high)
		}
	}

	stop := play("nonstop")
	expect("one thread nonstop, card at 60", "cpu", 85, 100)
	begin := time.Now()
	for range 20 {
		list, _ := systemList(s.list)
		parsePrograms(list, addressOf(list), target{exes: []string{"standingame.exe"}, listed: true}.is)
	}
	t.Logf("one look at the running programs takes %v, in %d KB", time.Since(begin)/20, len(s.list)>>10)
	set("FAKE_LOAD", "98")
	expect("card at 98", "gpu", 85, 100)
	stop()

	set("FAKE_LOAD", "60")
	stop = play("capped")
	expect("frame cap", "none", 20, 70)
	set("FAKE_LOAD", "97")
	set("FAKE_CLOCK", "900")
	expect("frame cap, card slowed down", "none", 20, 70)
	set("FAKE_LOAD", "3")
	set("FAKE_CLOCK", "2700")
	expect("loading", "idle", 20, 70)
	set("FAKE_NO_SAMPLES", "1")
	set("FAKE_LATEST", "96")
	expect("a driver that keeps no readings", "gpu", 20, 70)
	stop()
	a.state.Games[0].Running = false
	if b := read(); b != nil || s.list != nil {
		t.Error("still there after the game closed", b)
	}

	// The same without a line in Settings, and with another program in front.
	was2 := fullscreenApp
	defer func() { fullscreenApp = was2 }()
	fullscreenApp = func() bool { return true }
	a.cfg.Games, a.state.Games = nil, []GameState{{}}
	set("FAKE_NO_SAMPLES", "0")
	set("FAKE_LOAD", "60")
	set("STAND_IN_WINDOW", "full")
	stop = play("nonstop")
	a.state.Games = nil
	chat := exec.Command(exe, "-test.run=^TestStandInGame$")
	chat.Env = append(os.Environ(), "STAND_IN_GAME=idle", "STAND_IN_WINDOW=small")
	if err := chat.Start(); err != nil {
		t.Fatal(err)
	}
	game = "StandInGame"
	expect("not in Settings, another window in front", "cpu", 85, 100)
	if f, _ := foreground(); f.pid != uint32(chat.Process.Pid) {
		t.Log("the other window didn't get to the front here")
	}
	stop()
	chat.Process.Kill()
	chat.Wait()
	if g, ok := foreground(); ok && g.pid == 0 {
		t.Error("a window without a program")
	}
}
