package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestStandInGame isn't a test: TestBound runs this program again under another name to have
// something that works like a game.
func TestStandInGame(t *testing.T) {
	how := os.Getenv("STAND_IN_GAME")
	if how == "" {
		t.Skip("only for TestBound")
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
		}
	}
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
		if b.By != by || b.Thread < low || b.Thread > high || b.Game != "Stand-in" {
			t.Errorf("%s: wrong, want %s with a thread at %v to %v", what, by, low, high)
		}
	}

	stop := play("nonstop")
	expect("one thread nonstop, card at 60", "cpu", 85, 100)
	begin := time.Now()
	for range 20 {
		s.programs(target{exes: []string{"standingame.exe"}, listed: true}.is)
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
	if g, ok := foreground(); ok && g.pid == 0 {
		t.Error("a window without a program")
	}
}
