package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestParseSets(t *testing.T) {
	var b []byte
	for i := range 16 {
		e := make([]byte, 32)
		binary.LittleEndian.PutUint32(e, 32)
		binary.LittleEndian.PutUint32(e[8:], uint32(256+i))
		e[14] = byte(i)
		if i >= 8 && i < 14 {
			e[19] = 1
		}
		b = append(b, e...)
	}
	sets, s := parseSets(b, 0xff00)
	if len(sets) != 8 || sets[0] != 264 || s.cache != 0 || s.fast != .75 {
		t.Error(sets, s)
	}
	if sets, _ := parseSets(b[:8*32], 0xff00); sets != nil {
		t.Error("one half only", sets)
	}
	parseSets(b[:40], 1)
}

// TestStandInProgram isn't a test: TestClearTheWay runs this program again under other names.
func TestStandInProgram(t *testing.T) {
	out := os.Getenv("STAND_IN_PROGRAM")
	if out == "" {
		t.Skip("only for TestClearTheWay")
	}
	where := kernel32.NewProc("GetCurrentProcessorNumber")
	for n := range 400 { // writes down which cores it ran on in the last tenth of a second
		var seen uint64
		for end := time.Now().Add(100 * time.Millisecond); time.Now().Before(end); {
			for next := time.Now().Add(3 * time.Millisecond); time.Now().Before(next); {
			}
			runtime.LockOSThread()
			r, _, _ := where.Call()
			runtime.UnlockOSThread()
			seen |= 1 << r
		}
		os.WriteFile(out, []byte(strconv.FormatUint(seen, 16)), 0o600)
		if _, err := os.Stat(out + ".spawn"); err == nil && n > 0 {
			os.Remove(out + ".spawn")
			c := exec.Command(os.Args[0], "-test.run=^TestStandInProgram$")
			c.Env = append(os.Environ(), "STAND_IN_PROGRAM="+out+".child")
			c.Start()
			os.WriteFile(out+".pid", []byte(strconv.Itoa(c.Process.Pid)), 0o600)
		}
	}
}

// TestStandInDashboard isn't a test either: it moves a program and is then killed.
func TestStandInDashboard(t *testing.T) {
	if pid := os.Getenv("STAND_IN_WATCH"); pid != "" {
		os.Unsetenv("STAND_IN_WATCH")
		if err := runWatch(pid); err != nil {
			t.Fatal(err)
		}
		return
	}
	text := os.Getenv("STAND_IN_DASHBOARD")
	if text == "" {
		t.Skip("only for TestClearTheWay")
	}
	var in struct {
		PID  uint32
		Sets []uint32
	}
	json.Unmarshal([]byte(text), &in)
	os.Unsetenv("STAND_IN_DASHBOARD")
	os.Setenv("STAND_IN_WATCH", strconv.Itoa(os.Getpid()))
	watchArguments = func(string) []string { return []string{"-test.run=^TestStandInDashboard$"} }
	for _, p := range listRunning() {
		if p.pid == in.PID {
			var m mover
			m.move([]running{p}, in.Sets, map[uint32]uint64{p.pid: p.created})
		}
	}
	time.Sleep(time.Minute)
}

func TestClearTheWay(t *testing.T) {
	cpus := runtime.NumCPU()
	if cpus < 4 || cpus > 64 {
		t.Skip("needs 4 processors")
	}
	fast := uint64(1)<<cpus - uint64(1)<<(cpus/2) // the upper half plays the cores without the extra cache
	was, args, roots := fastCores, watchArguments, ownRoots
	ownRoots = func() []uint32 { return nil } // the stand-ins are started by this test, and would count as its own
	fastCores = func() uint64 { return fast }
	watchArguments = func(string) []string { return []string{"-test.run=^TestStandInDashboard$"} }
	defer func() { fastCores, watchArguments, ownRoots = was, args, roots }()
	sets, s := readSets(fast)
	t.Log("cores", cpus, "sets", sets, "asleep", s)
	if len(sets) != cpus-cpus/2 {
		t.Fatal("not the sets of the upper half")
	}

	a, _ := testApp(t)
	a.demo = false
	a.cfg.Games = []Game{{Name: "Stand-in", Exes: []string{"standingame.exe"}}}
	a.state.Games = []GameState{{Name: "Stand-in", Running: true}}
	d := t.TempDir()
	pids := map[string]uint32{}
	start := func(name string) {
		exe := filepath.Join(d, name+".exe")
		in, _ := os.Open(os.Args[0])
		out, _ := os.Create(exe)
		io.Copy(out, in)
		in.Close()
		out.Close()
		c := exec.Command(exe, "-test.run=^TestStandInProgram$")
		c.Env = append(os.Environ(), "STAND_IN_PROGRAM="+filepath.Join(d, name))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		pids[name] = uint32(c.Process.Pid)
	}
	start("StandInGame")
	start("Discord")
	start("BEService")
	start("Unknown")
	time.Sleep(700 * time.Millisecond)
	sees := func(pid uint32) []uint32 {
		h, err := syscall.OpenProcess(0x1000, false, pid)
		if err != nil {
			t.Fatal(err)
		}
		defer syscall.CloseHandle(h)
		return preferred(h)
	}
	ranOn := func(name string) (all uint64) {
		for range 10 {
			b, _ := os.ReadFile(filepath.Join(d, name))
			n, _ := strconv.ParseUint(string(b), 16, 64)
			all |= n
			time.Sleep(110 * time.Millisecond)
		}
		return all
	}

	var c clearing
	var g target
	a.clearStep(&c, &g)
	if st := a.state.Cleared; st == nil || st.Note != noteWait || !st.Now || len(sees(pids["Discord"])) != 0 {
		t.Fatalf("it should wait first: %+v", st)
	}
	c.on, c.note = true, "" // as after four good readings
	began := time.Now()
	a.clearStep(&c, &g)
	t.Log("one step takes", time.Since(began))
	began = time.Now()
	a.clearStep(&c, &g)
	t.Log("and the next one", time.Since(began))
	if !sameSets(sees(pids["Discord"]), sets) {
		t.Error("Discord wasn't moved", sees(pids["Discord"]))
	}
	for _, n := range []string{"StandInGame", "BEService", "Unknown"} {
		if len(sees(pids[n])) != 0 {
			t.Error(n, "was touched")
		}
	}
	if st := a.state.Cleared; !slices.Equal(st.Programs, []string{"Discord"}) {
		t.Errorf("%+v", st)
	}
	time.Sleep(300 * time.Millisecond)
	if on := ranOn("Discord"); on&^fast != 0 || on == 0 {
		t.Errorf("Discord ran on %b", on)
	} else {
		t.Logf("Discord ran on %0*b, the game on %0*b", cpus, on, cpus, ranOn("StandInGame"))
	}
	if !isFile(movedPath()) || a.mover.watch == nil {
		t.Error("nothing is ready for a crash")
	}

	// A program it starts doesn't inherit the preference, so a game started from one keeps its cores.
	os.WriteFile(filepath.Join(d, "Discord.spawn"), nil, 0o600)
	time.Sleep(1200 * time.Millisecond)
	b, _ := os.ReadFile(filepath.Join(d, "Discord.pid"))
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if child == 0 || len(sees(uint32(child))) != 0 {
		t.Error("the child", child, "has a preference")
	}
	a.clearStep(&c, &g)
	if !sameSets(sees(uint32(child)), sets) {
		t.Error("the child of a listed program is moved at the next look")
	}
	if p, err := os.FindProcess(child); err == nil {
		defer p.Kill()
	}

	a.cfg.MoveApps = map[string]bool{"discord.exe": false, "unknown.exe": true}
	a.clearStep(&c, &g)
	if len(sees(pids["Discord"])) != 0 || !sameSets(sees(pids["Unknown"]), sets) {
		t.Error("a new choice counts at once")
	}
	a.state.Games[0].Running = false
	a.clearStep(&c, &g)
	if len(sees(pids["Unknown"])) != 0 || isFile(movedPath()) || a.mover.watch != nil || a.state.Cleared.Now {
		t.Error("not put back after the game", a.state.Cleared)
	}
	time.Sleep(200 * time.Millisecond)
	if on := ranOn("Unknown"); bits.OnesCount64(on&^fast) == 0 {
		t.Logf("after that Unknown ran on %b", on) // up to Windows
	}

	// Something that already has a preference is left alone.
	var item movedItem
	for _, p := range listRunning() {
		if p.pid == pids["Unknown"] {
			item = movedItem{p.pid, p.created, p.name}
		}
	}
	if preferCores(item, sets[:1]) != nil || preferCores(item, sets) == nil {
		t.Error("replaced somebody else's choice")
	}
	forgetCores(item, sets)
	if len(sees(item.PID)) != 1 {
		t.Error("took somebody else's choice away")
	}
	forgetCores(item, sets[:1])
	wrong := item
	wrong.Created++
	if preferCores(wrong, sets) == nil {
		t.Error("another program with the same id")
	}

	// The dashboard gets killed.
	in, _ := json.Marshal(map[string]any{"PID": item.PID, "Sets": sets})
	dash := exec.Command(os.Args[0], "-test.run=^TestStandInDashboard$")
	dash.Env = append(os.Environ(), "STAND_IN_DASHBOARD="+string(in))
	if err := dash.Start(); err != nil {
		t.Fatal(err)
	}
	wait := func(want int) bool {
		for range 50 {
			if len(sees(item.PID)) == want {
				return true
			}
			time.Sleep(100 * time.Millisecond)
		}
		return false
	}
	if !wait(len(sets)) {
		t.Error("the stand-in dashboard moved nothing")
	}
	time.Sleep(500 * time.Millisecond) // the watcher is on its way
	dash.Process.Kill()
	dash.Wait()
	if !wait(0) {
		t.Error("not put back after a crash")
	}
	time.Sleep(200 * time.Millisecond)
	if isFile(movedPath()) {
		t.Error("the list is still there")
	}
}

// TestList compares the list with what Windows says about this program.
func TestList(t *testing.T) {
	keep := make([]byte, 64<<20)
	for i := range keep {
		keep[i] = byte(i)
	}
	var made, x, y, z syscall.Filetime
	syscall.GetProcessTimes(syscall.Handle(self), &made, &x, &y, &z)
	began := time.Now()
	ps := listRunning()
	t.Log(len(ps), "programs in", time.Since(began))
	found := false
	for _, p := range ps {
		if p.pid == uint32(os.Getpid()) {
			found = true
			if p.created != uint64(made.HighDateTime)<<32|uint64(made.LowDateTime) || p.parent != uint32(os.Getppid()) || p.memory < 64<<20 || p.memory > 1<<30 || !strings.EqualFold(p.name, filepath.Base(os.Args[0])) {
				t.Errorf("%+v", p)
			}
			var session uint32
			kernel32.NewProc("ProcessIdToSessionId").Call(uintptr(p.pid), uintptr(unsafe.Pointer(&session)))
			if p.session != session {
				t.Error("session", p.session, session)
			}
		}
	}
	if !found {
		t.Error("this program isn't in the list")
	}
	runtime.KeepAlive(keep)
}
