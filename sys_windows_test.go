package main

import (
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func cache(level byte, size uint32, mask uint64) []byte {
	b := make([]byte, 56)
	binary.LittleEndian.PutUint32(b, 2)
	binary.LittleEndian.PutUint32(b[4:], 56)
	b[8] = level
	binary.LittleEndian.PutUint32(b[12:], size)
	binary.LittleEndian.PutUint64(b[40:], mask)
	return b
}

func TestMask(t *testing.T) {
	x3d := append(append(cache(3, 96<<20, 0xffff), cache(2, 1<<20, 3)...), cache(3, 32<<20, 0xffff0000)...)
	if m := offVCacheMask(x3d); m != 0xffff0000 {
		t.Errorf("7950X3D: %x", m)
	}
	if m := offVCacheMask(append(cache(3, 32<<20, 0xff), cache(3, 32<<20, 0xff00)...)); m != 0 {
		t.Errorf("same caches: %x", m)
	}
	if m, ok := pickMonitor([]rect{{0, 0, 2560, 1440}, {2560, 0, 6400, 2160}, {-3440, 0, 0, 1440}}); !ok || m.L != -3440 {
		t.Error(m, ok)
	}
	if _, ok := pickMonitor([]rect{{0, 0, 2560, 1440}}); ok {
		t.Error("picked a normal screen")
	}
}

func TestRead(t *testing.T) {
	s := newSource()
	m := map[string]float64{}
	s.read(m)
	t.Log(m, fullscreenApp())
	if m["ram.pct"] <= 0 || m["ram.pct"] > 100 || m["ram.total_gb"] < 1 {
		t.Error("memory", m)
	}
	if len(m) < 4 {
		t.Error("no drives", m)
	}
	beQuiet(true)
}

func TestProtect(t *testing.T) {
	a, err := protect([]byte("hunter2"))
	if err != nil || string(a) == "hunter2" {
		t.Fatal(a, err)
	}
	if b, err := unprotect(a); err != nil || string(b) != "hunter2" {
		t.Error(b, err)
	}
	found := false
	for _, n := range processNames() {
		found = found || strings.EqualFold(n, filepath.Base(os.Args[0]))
	}
	if !found {
		t.Error("can't see running programs", processNames())
	}
}

func TestMedia(t *testing.T) {
	m, err := openMedia()
	if err != nil {
		t.Skip("no media service here:", err)
	}
	defer m.release()
	list, err := m.object(7)
	if err != nil {
		t.Fatal(err)
	}
	defer list.release()
	t.Log("players:", list.number(7))
}

// TestNowPlaying needs testdata/player.ps1 running; the release build starts it.
func TestNowPlaying(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("MEDIA_TEST isn't set")
	}
	a := newApp(defaultConfig(), false)
	go mediaLoop(a)
	defer a.stop()
	for range 60 {
		time.Sleep(500 * time.Millisecond)
		a.mu.Lock()
		n, art := a.state.Media, a.art
		a.mu.Unlock()
		if n != nil && art.typ != "" {
			t.Logf("%+v, cover %s, %d bytes", *n, art.typ, len(art.data))
			if n.Title != "Test song" || n.Artist != "Test artist" || !n.Playing || !n.Next || n.Prev || art.typ != "image/png" ||
				n.Album != "Test album" || n.Length != 200 || n.Position != 50 || !n.Shuffle || n.Repeat != 2 || len(n.Players) != 1 {
				t.Error("wrong details")
			}
			for _, o := range []mediaOrder{{Do: "toggle"}, {Do: "seek", Seconds: 90}, {Do: "shuffle"}, {Do: "repeat"}, {Do: "use", Player: "x"}} {
				if err := a.mediaDo(o); err != nil {
					t.Error(o, err)
				}
			}
			time.Sleep(2 * time.Second)
			return
		}
	}
	t.Errorf("nothing found: %+v, cover: %v", a.state.Media, a.artProblem.Load())
}

// TestMediaCommands sends the commands the stand-in player doesn't offer, to prove the calls themselves are sound.
func TestMediaCommands(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("MEDIA_TEST isn't set")
	}
	m, err := openMedia()
	if err != nil {
		t.Fatal(err)
	}
	defer m.release()
	s, err := m.object(6)
	if err != nil {
		t.Fatal(err)
	}
	defer s.release()
	for name, c := range map[string][2]uintptr{"seek": {24, 90 * 1e7}, "shuffle": {23, 0}, "repeat": {21, 1}} {
		op, err := s.object(int(c[0]), c[1])
		if err != nil {
			t.Error(name, err)
			continue
		}
		var done byte
		t.Log(name, op.wait(unsafe.Pointer(&done)), done)
	}
	n := NowPlaying{}
	details(s, &n, nil)
	if n.Length != 200 {
		t.Errorf("player unreadable afterwards: %+v", n)
	}
}

// TestMixer sets and mutes the overall volume and its own, then, where Windows lists programs'
// sounds (Wine doesn't), checks that its own slider appears.
func TestMixer(t *testing.T) {
	d := openSound()
	if d == nil {
		t.Skip("no sound service here")
	}
	if len(readMixer(d, nil, nil, true)) == 0 {
		t.Skip("no sound output here")
	}
	wav := filepath.Join(os.TempDir(), "hum.wav")
	n := uint32(48000 * 2 * 4)
	h := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\xbb\x00\x00\x00\x77\x01\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
	binary.LittleEndian.PutUint32(h[4:], n+36)
	binary.LittleEndian.PutUint32(h[40:], n)
	os.WriteFile(wav, append(h, make([]byte, n)...), 0o600)
	name, _ := syscall.UTF16PtrFromString(wav)
	play := syscall.NewLazyDLL("winmm.dll").NewProc("PlaySoundW")
	play.Call(uintptr(unsafe.Pointer(name)), 0, 0x20009) // in the background, on repeat
	defer play.Call(0, 0, 0)
	time.Sleep(1500 * time.Millisecond)

	if v := overall(d); v.call(7, uintptr(math.Float32bits(0.5)), 0) != nil || v.float(9) != 0.5 {
		if syscall.NewLazyDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil {
			t.Log("Wine can't change the overall volume")
		} else {
			t.Error("can't change the overall volume")
		}
	} else {
		testOverall(t, d)
	}

	dev, err := d.object(4, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := dev.activate(&iidSessionManager2)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := mgr.object(4, 0, 0) // this program's own volume
	if err != nil {
		t.Fatal(err)
	}
	mine.call(3, uintptr(math.Float32bits(0.25)), 0)
	mine.call(5, 1, 0)
	if v, m := mine.float(4), mine.yes(6); v != 0.25 || !m {
		t.Errorf("own volume: %v, muted %v", v, m)
	}
	mine.call(5, 0, 0)

	if _, err := mgr.object(5); err != nil {
		t.Skip("this Windows can't list programs' sounds:", err)
	}
	me := strings.ToLower(filepath.Base(os.Args[0]))
	v := 60
	setSound(d, mixerOrder{ID: me, Volume: &v})
	for _, c := range readMixer(d, nil, nil, true) {
		if c.ID == me && c.Volume == v {
			return
		}
	}
	t.Errorf("no slider for this program: %+v", readMixer(d, nil, nil, true))
}

func testOverall(t *testing.T, d *com) {
	for _, v := range []int{35, 80} {
		setSound(d, mixerOrder{Volume: &v})
		if c := readMixer(d, nil, nil, true)[0]; c.Volume != v {
			t.Errorf("overall: set %d, got %+v", v, c)
		}
	}
	for _, m := range []bool{true, false} {
		setSound(d, mixerOrder{Muted: &m})
		if c := readMixer(d, nil, nil, true)[0]; c.Muted != m {
			t.Errorf("overall: mute %v, got %+v", m, c)
		}
	}
}

func TestPhotograph(t *testing.T) {
	runtime.LockOSThread() // a window only answers on the thread that made it
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("EDIT")
	words, _ := syscall.UTF16PtrFromString(strings.Repeat("Hello there. ", 200))
	h, _, _ := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(words)), 0x90000004, 0, 0, 640, 300, 0, 0, 0, 0)
	if h == 0 {
		t.Skip("no windows here")
	}
	defer user32.NewProc("DestroyWindow").Call(h)
	img := photograph(h, 640, 300)
	if img == nil || img.Bounds().Dx() != 640 {
		t.Fatal("no picture")
	}
	_, blank := look(img)
	conf, looked := wallpaperEngineConfig()
	_, why := photographWallpaper()
	t.Logf("blank %v, screen %+v, engine %q in %v, photo: %s", blank, thisScreen(), conf, looked, why)
	if d := runningFrom(filepath.Base(os.Args[0])); !strings.EqualFold(d, filepath.Dir(os.Args[0])) {
		t.Errorf("started from %q, not %q", d, os.Args[0])
	}
	if n := displayNames(rect{0, 0, 100, 100}); len(n) == 0 {
		t.Error("no name for the main screen")
	} else {
		t.Log("main screen:", n)
	}
}

// Two windows are opened the way an update can leave them, then both have to go.
func TestWindowsClose(t *testing.T) {
	if findEdge() == "" {
		t.Skip("no Edge")
	}
	if !ownTitle(windowTitle) || ownTitle(windowTitle+" - Work - Microsoft\u200b Edge") {
		t.Error("titles")
	}
	t.Setenv("COMMAND_CENTER_DIR", t.TempDir())
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/icon.png" {
			b, _ := webFS.ReadFile("web/icon.png")
			w.Header().Set("Content-Type", "image/png")
			w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<title>" + windowTitle + `</title><link rel="icon" type="image/png" href="/icon.png">hello`))
	}))
	defer s.Close()
	ends := make(chan error, 2)
	for n := 1; n <= 2; n++ {
		go func() { ends <- openWindow(s.URL, true) }()
		for i := 0; len(dashboardWindows()) < n; i++ {
			if i > 120 {
				t.Fatalf("window %d didn't open", n)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	time.Sleep(12 * time.Second) // long enough for Edge to have written its own settings
	self, _ := os.Executable()
	runtime.LockOSThread()
	pRoInit.Call(1)
	for _, h := range dashboardWindows() {
		s := windowStore(h)
		if s == nil {
			t.Fatal("no settings on the window")
		}
		got := []string{windowSetting(s, windowAppID), windowSetting(s, relaunchCommand), windowSetting(s, relaunchName), windowSetting(s, relaunchIcon)}
		s.release()
		t.Log(got)
		if got[0] != appID || got[1] != `"`+self+`"` || got[2] != windowTitle || got[3] != self+",0" {
			t.Error("the window isn't named")
		}
		for kind := range uintptr(2) { // small and large, as the taskbar asks for them
			i, _, _ := user32.NewProc("SendMessageW").Call(h, 0x7f, kind, 0)
			blue, orange, green := iconColors(i)
			t.Log("icon", kind, i != 0, blue, orange, green)
			if blue == 0 || orange == 0 || green == 0 {
				t.Error("the window has another icon")
			}
		}
	}
	runtime.UnlockOSThread()
	select {
	case err := <-ends:
		t.Fatal("gave up on an open window: ", err)
	default:
	}
	if !closeWindows() {
		t.Fatal("still open: ", len(dashboardWindows()))
	}
	for range 2 {
		select {
		case err := <-ends:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("didn't notice the window closing")
		}
	}
}

func TestListeningApp(t *testing.T) {
	self, _ := os.Executable()
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Log(err)
			continue
		}
		if p := listeningApp(l.Addr().(*net.TCPAddr).Port); !strings.EqualFold(filepath.Base(p), filepath.Base(self)) {
			t.Errorf("%s: %q", addr, p)
		}
		l.Close()
	}
	if p := listeningApp(1); p != "" {
		t.Error(p)
	}
}

// The test program starts a copy of itself, which leaves a note saying where it was started.
func TestLaunch(t *testing.T) {
	note := os.Getenv("LAUNCH_NOTE")
	if note != "" {
		dir, _ := os.Getwd()
		os.WriteFile(note, []byte(dir), 0o600)
		return
	}
	note = filepath.Join(t.TempDir(), "note")
	t.Setenv("LAUNCH_NOTE", note)
	self, _ := os.Executable()
	if err := launch(self, []string{"-test.run=TestLaunch"}); err != nil {
		t.Fatal(err)
	}
	for range 60 {
		if b, _ := os.ReadFile(note); len(b) > 0 {
			if !strings.EqualFold(string(b), filepath.Dir(self)) {
				t.Errorf("started in %s", b)
			}
			time.Sleep(time.Second)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("it didn't start")
}

// A stand-in SpaceSniffer notes what it was asked and whether it's running as administrator.
func TestOpenSniffer(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("would ask for permission")
	}
	d := filepath.Join(t.TempDir(), "My Tools")
	os.MkdirAll(d, 0o700)
	src := filepath.Join(d, "main.go")
	os.WriteFile(src, []byte(`package main
import ("os";"strings";"path/filepath")
func main() { e, _ := os.Executable(); _, err := os.Open("\\\\.\\PHYSICALDRIVE0"); a := "no"; if err == nil { a = "admin" }
os.WriteFile(filepath.Join(filepath.Dir(e), "note"), []byte(strings.Join(os.Args[1:], "|")+" "+a), 0600) }`), 0o600)
	exe := filepath.Join(d, "SpaceSniffer.exe")
	if b, err := exec.Command("go", "build", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	if p := searchSniffer([]string{filepath.Dir(d)}, 3, time.Now().Add(time.Minute)); p != exe {
		t.Error("not found: ", p)
	}
	if err := openSniffer(exe, `C:\`); err != nil {
		t.Fatal(err)
	}
	for range 60 {
		time.Sleep(250 * time.Millisecond)
		if b, _ := os.ReadFile(filepath.Join(d, "note")); len(b) > 0 {
			if string(b) != `scan|C:\ admin` {
				t.Errorf("%s", b)
			}
			time.Sleep(500 * time.Millisecond)
			return
		}
	}
	t.Fatal("it didn't open")
}

func TestColorProfile(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("changes the screen's color profile")
	}
	ps, ss := colorProfiles(), colorScreens()
	t.Logf("%+v", ps)
	t.Logf("%+v", ss)
	if len(ps) == 0 {
		t.Fatal("no profiles")
	}
	table := []byte("vcgt\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x03\x00\x01\x00\x90\xff")
	base, err := os.ReadFile(filepath.Join(profileDir(), ps[0].File))
	if err != nil {
		t.Fatal(err)
	}
	// A real profile with brightness curves added to it
	be := binary.BigEndian
	n := int(be.Uint32(base[128:]))
	made := append([]byte{}, base[:132]...)
	be.PutUint32(made[128:], uint32(n+1))
	for i := range n {
		e := append([]byte{}, base[132+i*12:144+i*12]...)
		be.PutUint32(e[4:], be.Uint32(e[4:])+12)
		made = append(made, e...)
	}
	for (len(base)+12)%4 != 0 {
		base = append(base, 0)
	}
	made = append(made, "vcgt"...)
	made = be.AppendUint32(be.AppendUint32(made, uint32(len(base)+12)), uint32(len(table)))
	made = append(append(made, base[132+n*12:]...), table...)
	for len(made)%4 != 0 {
		made = append(made, 0)
	}
	be.PutUint32(made, uint32(len(made)))
	if err := os.WriteFile(filepath.Join(profileDir(), "cctest.icc"), made, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(profileDir(), "cctest.icc"))
	for _, f := range []string{ps[0].File, "cctest.icc", ps[len(ps)-1].File, ps[0].File} {
		note, err := applyProfile("", f)
		t.Log(f, "|", note, "|", err)
		if len(ss) > 0 && err != nil {
			t.Error(err)
		}
		if strings.Contains(note, "refused") {
			t.Error("curves")
		}
	}
}

// iconColors draws an icon and counts the pixels in each of its three colors.
func iconColors(icon uintptr) (blue, orange, green int) {
	const n = 32
	dc, _, _ := pCreateDC.Call(0)
	defer pDeleteDC.Call(dc)
	head := struct {
		size         uint32
		w, h         int32
		planes, bits uint16
		rest         [7]uint32
	}{size: 40, w: n, h: -n, planes: 1, bits: 32}
	var bits *byte
	bmp, _, _ := pCreateDIB.Call(dc, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	defer pDeleteObject.Call(bmp)
	old, _, _ := pSelectObject.Call(dc, bmp)
	defer pSelectObject.Call(dc, old)
	user32.NewProc("DrawIconEx").Call(dc, 0, 0, icon, n, n, 0, 0, 3)
	src := unsafe.Slice(bits, n*n*4)
	near := func(i int, r, g, b int) bool {
		d := func(x byte, y int) int { return max(int(x)-y, y-int(x)) }
		return d(src[i+2], r)+d(src[i+1], g)+d(src[i], b) < 40
	}
	for i := 0; i < len(src); i += 4 {
		if near(i, 0x33, 0x8c, 0xed) {
			blue++
		} else if near(i, 0xe7, 0x66, 0x24) {
			orange++
		} else if near(i, 0, 0xa8, 0x88) {
			green++
		}
	}
	return
}

func TestCoreLoad(t *testing.T) {
	was, now := make([]coreTimes, 32), make([]coreTimes, 32)
	for i := range now { // 100 of time passes on each; the kernel's share includes idling
		now[i] = coreTimes{idle: 95, kernel: 97, user: 3}
		if i < 16 {
			now[i] = coreTimes{idle: 40, kernel: 60, user: 40}
		}
	}
	if c, f, ok := coreLoad(was, now, 0xffff0000); !ok || c != 60 || f != 5 {
		t.Error(c, f, ok)
	}
	if _, _, ok := coreLoad(nil, now, 0xffff0000); ok {
		t.Error("nothing to compare with yet")
	}
	// The real thing, pretending half of this PC's cores are the faster ones
	a := readCoreTimes()
	if len(a) != runtime.NumCPU() {
		t.Fatal(len(a), "cores, not", runtime.NumCPU())
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
	}
	c, f, ok := coreLoad(a, readCoreTimes(), 1<<(len(a)/2)-1)
	t.Log(c, f, ok)
	if !ok || c+f < 10 || c > 100 || f > 100 {
		t.Error("one core was busy the whole time")
	}
}

func deleteTree(root syscall.Handle, path string) {
	p, _ := syscall.UTF16PtrFromString(path)
	advapi32.NewProc("RegDeleteTreeW").Call(uintptr(root), uintptr(unsafe.Pointer(p)))
}

func addKey(t *testing.T, path string) {
	t.Helper()
	if b, err := exec.Command("reg", "add", path, "/f").CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
}

func TestCoreList(t *testing.T) {
	root, path := syscall.Handle(syscall.HKEY_CURRENT_USER), `Software\CommandCenterTest`
	defer deleteTree(root, path)
	want := map[string]uint32{"Some Game.exe": halfFast, "Other.exe": halfCache}
	if l := readCoresAt(root, path); l.Driver || writeCoresAt(root, path, want) == nil {
		t.Fatal("no driver, so nothing to change")
	}
	addKey(t, `HKCU\`+path)
	other := `HKCU\` + path + `\Preferences\App\From AMD`
	addKey(t, other)
	exec.Command("reg", "add", other, "/v", "EndsWith", "/d", "Game.exe", "/f").Run()
	exec.Command("reg", "add", other, "/v", "Type", "/t", "REG_DWORD", "/d", "1", "/f").Run()
	check := func(want map[string]uint32) {
		t.Helper()
		if err := writeCoresAt(root, path, want); err != nil {
			t.Fatal(err)
		}
		l := readCoresAt(root, path)
		if !maps.Equal(l.Ours, want) || len(l.Others) != 1 || l.Others["From AMD"] != (coreLine{"Game.exe", halfCache}) {
			t.Errorf("%+v", l)
		}
		b, _ := exec.Command("reg", "query", `HKCU\`+path, "/s").Output()
		t.Log(string(b))
	}
	check(want)
	if n := coreNote(Game{Name: "G", Exes: []string{"Some Game.exe"}}, "fast", readCoresAt(root, path), nil, false); !strings.Contains(n, "says the opposite") || strings.Contains(n, "yet") {
		t.Error(n)
	}
	check(map[string]uint32{"some game.exe": halfCache}) // other capitals, other half, one gone
	check(map[string]uint32{})
}

// The whole way: the app asks Windows for an administrator copy of itself, which changes the
// driver's list. Only on GitHub's machine, which has no such driver, so the test makes its key.
func TestChangeCores(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("changes settings for the whole PC")
	}
	if readCores().Driver {
		t.Skip("a real driver is here")
	}
	exe := filepath.Join(t.TempDir(), "Command Center.exe")
	if b, err := exec.Command("go", "build", "-ldflags", "-H=windowsgui", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	want := map[string]uint32{"Some Game.exe": halfFast, "Other.exe": halfCache}
	if err := changeCoresWith(exe, want); err == nil || readCores().Driver {
		t.Error("made a list with no driver to read it: ", err)
	}
	defer deleteTree(coreDriverRoot, coreDriver)
	addKey(t, `HKLM\`+coreDriver)
	for _, w := range []map[string]uint32{want, {"Other.exe": halfFast}, {}} {
		if err := changeCoresWith(exe, w); err != nil {
			t.Fatal(err)
		}
		if l := readCores(); !maps.Equal(l.Ours, w) {
			t.Errorf("%+v", l)
		}
	}
	many := map[string]uint32{}
	for i := range 100 {
		many[fmt.Sprintf("A game with a long name %d-Win64-Shipping.exe", i)] = uint32(i % 2)
	}
	for _, w := range []map[string]uint32{many, {}} {
		if err := changeCoresWith(exe, w); err != nil || !maps.Equal(readCores().Ours, w) {
			t.Error(len(w), len(readCores().Ours), err)
		}
	}
	if exec.Command(exe, "cores", "nonsense").Run() == nil {
		t.Error("took nonsense")
	}
}

// What Windows itself keeps, on GitHub's machine only, because it adds things to those lists.
func TestGameLists(t *testing.T) {
	shops, played := gameLists()
	t.Log(len(shops), len(played), "running:", len(windowPrograms()))
	if os.Getenv("GITHUB_ACTIONS") == "" {
		return
	}
	d := t.TempDir()
	exe := filepath.Join(d, "Cave Game", "CaveGame.exe")
	os.MkdirAll(filepath.Dir(exe), 0o700)
	os.WriteFile(exe, []byte("MZ"), 0o600)
	add := func(key string, vals ...string) {
		for i := 0; i < len(vals); i += 2 {
			if b, err := exec.Command("reg", "add", key, "/v", vals[i], "/d", vals[i+1], "/f").CombinedOutput(); err != nil {
				t.Fatal(string(b))
			}
		}
		t.Cleanup(func() { exec.Command("reg", "delete", key, "/f").Run() })
	}
	add(`HKCU\System\GameConfigStore\Children\cc-test`, "MatchedExeFullPath", exe)
	add(`HKCU\System\GameConfigStore\Children\cc-test-gone`, "MatchedExeFullPath", exe+"x.exe")
	add(`HKLM\SOFTWARE\WOW6432Node\GOG.com\Games\1`, "gameName", "Old Quest", "path", `C:\GOG\Old Quest`, "exe", `C:\GOG\Old Quest\quest.exe`)
	add(`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\cc-test`, "DisplayName", "Demons IV", "Publisher", "Blizzard Entertainment", "InstallLocation", `C:\Demons IV`)
	shops, played = gameLists()
	t.Log(shops, played)
	if !slices.Contains(played, exe) || slices.Contains(played, exe+"x.exe") || !slices.Contains(shops, installed{"Old Quest", `C:\GOG\Old Quest`, `C:\GOG\Old Quest\quest.exe`}) || !slices.Contains(shops, installed{Name: "Demons IV", Dir: `C:\Demons IV`}) {
		t.Error("missing")
	}
}

// TestSetup reads this PC's own settings.
func TestSetup(t *testing.T) {
	start := time.Now()
	f := readSetup()
	t.Logf("%+v, in %v", f, time.Since(start))
	if f.plan.kind == "" || f.plan.name == "" {
		t.Error("no power plan")
	}
	if len(firmwareTable()) == 0 {
		t.Error("no table from the BIOS")
	}
	for _, s := range f.screens {
		if s.w == 0 || s.best < s.now {
			t.Error("screen", s)
		}
	}
	if f.gameBar == "" || hasPackage("Nobody.Makes.This_8wekyb3d8bbwe") != "no" {
		t.Error("can't tell whether Game Bar is there")
	}
	for _, x := range checkSetup(f) {
		t.Logf("%+v", x)
	}
	path := `Software\Microsoft\GameBar`
	was := []byte(nil)
	if h, err := openKey(syscall.Handle(syscall.HKEY_CURRENT_USER), path); err == nil {
		_, was = keyValue(h, "AutoGameModeEnabled")
		syscall.RegCloseKey(h)
	}
	if was != nil || os.Getenv("GITHUB_ACTIONS") == "" { // only on a machine nobody uses
		return
	}
	for _, on := range []string{"0", "1"} {
		if err := reg("add", `HKCU\`+path, "/v", "AutoGameModeEnabled", "/t", "REG_DWORD", "/d", on, "/f"); err != nil {
			t.Fatal(err)
		}
		if readSetup().gameMode != (on == "1") {
			t.Error("Game Mode", on)
		}
	}
	reg("delete", `HKCU\`+path, "/v", "AutoGameModeEnabled", "/f")
}
