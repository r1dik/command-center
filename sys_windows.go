package main

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	pGetSystemTimes = kernel32.NewProc("GetSystemTimes")
	pMemStatus      = kernel32.NewProc("GlobalMemoryStatusEx")
	pDiskFree       = kernel32.NewProc("GetDiskFreeSpaceExW")
	pDriveType      = kernel32.NewProc("GetDriveTypeW")
	pLogicalDrives  = kernel32.NewProc("GetLogicalDrives")
	pProcInfoEx     = kernel32.NewProc("GetLogicalProcessorInformationEx")
	pSetAffinity    = kernel32.NewProc("SetProcessAffinityMask")
	pSetPriority    = kernel32.NewProc("SetPriorityClass")
	pNotifState     = shell32.NewProc("SHQueryUserNotificationState")
	pMessageBox     = user32.NewProc("MessageBoxW")
	pDpiContext     = user32.NewProc("SetProcessDpiAwarenessContext")
	pEnumMonitors   = user32.NewProc("EnumDisplayMonitors")
	pEnumWindows    = user32.NewProc("EnumWindows")
	pGetWindowText  = user32.NewProc("GetWindowTextW")
	pGetClassName   = user32.NewProc("GetClassNameW")
	pIsVisible      = user32.NewProc("IsWindowVisible")
	pSetWindowPos   = user32.NewProc("SetWindowPos")
	pShowWindow     = user32.NewProc("ShowWindow")
	pPostMessage    = user32.NewProc("PostMessageW")
)

const self = ^uintptr(0) // GetCurrentProcess()

type source struct {
	idle, kernel, user uint64
	primed             bool
	gpu                *nvml
	watch              boundWatch
	list               []byte // Windows' list of programs, kept while a game runs
}

func newSource() *source {
	s := &source{gpu: openNVML()}
	s.cpu()
	return s
}

func (s *source) cpu() (float64, bool) {
	var i, k, u uint64
	r, _, _ := pGetSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	if r == 0 {
		return 0, false
	}
	di, total := i-s.idle, (k-s.kernel)+(u-s.user)
	ok := s.primed && total > 0 && di <= total
	s.idle, s.kernel, s.user, s.primed = i, k, u, true
	if !ok {
		return 0, false
	}
	return 100 * float64(total-di) / float64(total), true
}

func (s *source) read(m map[string]float64) string {
	if v, ok := s.cpu(); ok {
		m["cpu.usage"] = v
	}
	var ms struct {
		length, load                                             uint32
		total, avail, totalPage, availPage, totalV, availV, extV uint64
	}
	ms.length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := pMemStatus.Call(uintptr(unsafe.Pointer(&ms))); r != 0 && ms.total > 0 {
		m["ram.pct"] = 100 * float64(ms.total-ms.avail) / float64(ms.total)
		m["ram.used_gb"] = float64(ms.total-ms.avail) / (1 << 30)
		m["ram.total_gb"] = float64(ms.total) / (1 << 30)
	}
	mask, _, _ := pLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		p, _ := syscall.UTF16PtrFromString(string(rune('A'+i)) + `:\`)
		if t, _, _ := pDriveType.Call(uintptr(unsafe.Pointer(p))); t != 3 { // fixed drives only
			continue
		}
		var avail, total, free uint64
		if r, _, _ := pDiskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free))); r != 0 && total > 0 {
			m["disk."+string(rune('a'+i))] = 100 * float64(total-free) / float64(total)
			m["free."+string(rune('a'+i))] = float64(free) / (1 << 30)
		}
	}
	if s.gpu != nil {
		return s.gpu.read(m)
	}
	return ""
}

// ---- NVIDIA: nvml.dll ships with the graphics driver ----

type nvml struct {
	dll  *syscall.LazyDLL
	dev  uintptr
	name string
	seen uint64 // when the last load reading that was used is from
}

func (n *nvml) call(f string, args ...uintptr) bool {
	p := n.dll.NewProc(f)
	if p.Find() != nil {
		return false
	}
	r, _, _ := p.Call(args...)
	return uint32(r) == 0
}

var nvmlPath = filepath.Join(os.Getenv("SystemRoot"), "System32", "nvml.dll")

func openNVML() *nvml {
	n := &nvml{dll: syscall.NewLazyDLL(nvmlPath)}
	if n.dll.Load() != nil || !n.call("nvmlInit_v2") || !n.call("nvmlDeviceGetHandleByIndex_v2", 0, uintptr(unsafe.Pointer(&n.dev))) {
		return nil
	}
	b := make([]byte, 96)
	if n.call("nvmlDeviceGetName", n.dev, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b))) {
		n.name = strings.TrimRight(string(b), "\x00")
	}
	return n
}

func (n *nvml) read(m map[string]float64) string {
	var u32 uint32
	out := uintptr(unsafe.Pointer(&u32))
	if n.call("nvmlDeviceGetTemperature", n.dev, 0, out) {
		m["gpu.temp"] = float64(u32)
	}
	if n.call("nvmlDeviceGetFanSpeed", n.dev, out) {
		m["gpu.fan"] = float64(u32)
	}
	if n.call("nvmlDeviceGetPowerUsage", n.dev, out) {
		m["gpu.power"] = float64(u32) / 1000
	}
	if n.call("nvmlDeviceGetClockInfo", n.dev, 0, out) {
		m["gpu.clock"] = float64(u32)
	}
	var util struct{ gpu, mem uint32 }
	if n.call("nvmlDeviceGetUtilizationRates", n.dev, uintptr(unsafe.Pointer(&util))) {
		m["gpu.usage"] = float64(util.gpu)
	}
	var mem struct{ total, free, used uint64 }
	if n.call("nvmlDeviceGetMemoryInfo", n.dev, uintptr(unsafe.Pointer(&mem))) && mem.total > 0 {
		m["gpu.vram_pct"] = 100 * float64(mem.used) / float64(mem.total)
		m["gpu.vram_used_gb"] = float64(mem.used) / (1 << 30)
	}
	return n.name
}

// ---- Staying out of the way of games ----

func fullscreenApp() bool {
	var st int32
	r, _, _ := pNotifState.Call(uintptr(unsafe.Pointer(&st)))
	return r == 0 && (st == 2 || st == 3) // busy (borderless full screen) or exclusive full screen
}

// processNames lists running programs by name, the way Task Manager does.
func processNames() []string {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(h)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []string
	for err = syscall.Process32First(h, &e); err == nil; err = syscall.Process32Next(h, &e) {
		out = append(out, syscall.UTF16ToString(e.ExeFile[:]))
	}
	return out
}

// offVCacheMask returns the cores that don't share the biggest L3 cache, or 0
// when every core has the same cache. b is GetLogicalProcessorInformationEx output.
func offVCacheMask(b []byte) uint64 {
	type l3 struct {
		size uint32
		mask uint64
	}
	var caches []l3
	var all uint64
	var biggest uint32
	for len(b) >= 8 {
		size := binary.LittleEndian.Uint32(b[4:])
		if size < 8 || int(size) > len(b) {
			return 0
		}
		if binary.LittleEndian.Uint32(b) == 2 && size >= 52 && b[8] == 3 {
			if binary.LittleEndian.Uint16(b[48:]) != 0 { // more than one processor group: leave it alone
				return 0
			}
			c := l3{binary.LittleEndian.Uint32(b[12:]), binary.LittleEndian.Uint64(b[40:])}
			caches = append(caches, c)
			all |= c.mask
			biggest = max(biggest, c.size)
		}
		b = b[size:]
	}
	for _, c := range caches {
		if c.size == biggest {
			all &^= c.mask
		}
	}
	return all
}

func beQuiet(offVCache bool) {
	pSetPriority.Call(self, 0x4000) // below normal; Edge inherits it
	if !offVCache {
		return
	}
	var n uint32
	pProcInfoEx.Call(2, 0, uintptr(unsafe.Pointer(&n)))
	if n == 0 {
		return
	}
	b := make([]byte, n)
	if r, _, _ := pProcInfoEx.Call(2, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return
	}
	if mask := offVCacheMask(b[:n]); bits.OnesCount64(mask) >= 4 {
		pSetAffinity.Call(self, uintptr(mask))
	}
}

// ---- Window ----

type rect struct{ L, T, R, B int32 }

func pickMonitor(ms []rect) (rect, bool) {
	var best rect
	ratio := 0.0
	for _, r := range ms {
		if h := r.B - r.T; h > 0 {
			if v := float64(r.R-r.L) / float64(h); v > ratio {
				best, ratio = r, v
			}
		}
	}
	return best, ratio >= 2.1
}

var (
	enumLock   sync.Mutex // the callbacks below share these
	foundRects []rect
	foundWins  []uintptr
	monitorCB  = syscall.NewCallback(func(_, _ uintptr, r *rect, _ uintptr) uintptr {
		foundRects = append(foundRects, *r)
		return 1
	})
	windowCB = syscall.NewCallback(func(h, _ uintptr) uintptr {
		if v, _, _ := pIsVisible.Call(h); v == 0 {
			return 1
		}
		var t, c [128]uint16
		pGetWindowText.Call(h, uintptr(unsafe.Pointer(&t[0])), 128)
		pGetClassName.Call(h, uintptr(unsafe.Pointer(&c[0])), 128)
		if ownTitle(syscall.UTF16ToString(t[:])) && strings.HasPrefix(syscall.UTF16ToString(c[:]), "Chrome_WidgetWin") {
			foundWins = append(foundWins, h)
		}
		return 1
	})
	pForeground = user32.NewProc("SetForegroundWindow")
	pIsIconic   = user32.NewProc("IsIconic")
)

// ownTitle leaves out an ordinary browser window that happens to show a page of the same name.
func ownTitle(s string) bool {
	return strings.HasPrefix(s, windowTitle) && !strings.HasSuffix(s, "Edge")
}

// dashboardWindows finds every open window of this app, also ones an earlier copy left behind.
func dashboardWindows() []uintptr {
	enumLock.Lock()
	defer enumLock.Unlock()
	foundWins = nil
	pEnumWindows.Call(windowCB, 0)
	if len(foundWins) == 0 {
		return nil
	}
	names, own := processMap(), []uintptr{}
	for _, h := range foundWins {
		var pid uint32
		pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
		if strings.EqualFold(names[pid], "msedge.exe") {
			own = append(own, h)
		}
	}
	return own
}

func monitors() []rect {
	enumLock.Lock()
	defer enumLock.Unlock()
	foundRects = nil
	pEnumMonitors.Call(0, 0, monitorCB, 0)
	return foundRects
}

func moveToUltrawide() {
	pDpiContext.Call(^uintptr(3)) // per-monitor v2, so sizes are real pixels
	r, ok := pickMonitor(monitors())
	for i := 0; ok && i < 60; i++ {
		time.Sleep(250 * time.Millisecond)
		if w := dashboardWindows(); len(w) > 0 {
			nameWindow(w[0])
			pShowWindow.Call(w[0], 9) // restore
			pSetWindowPos.Call(w[0], 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x14)
			pShowWindow.Call(w[0], 3) // maximize on that screen
			return
		}
	}
}

// showWindow brings the open dashboard to the front, if there is one.
func showWindow() bool {
	w := dashboardWindows()
	if len(w) == 0 {
		return false
	}
	if v, _, _ := pIsIconic.Call(w[0]); v != 0 {
		pShowWindow.Call(w[0], 9)
	}
	pForeground.Call(w[0])
	return true
}

// closeWindows closes every window of this app and reports whether they're all gone.
func closeWindows() bool {
	for i := range 40 {
		w := dashboardWindows()
		if len(w) == 0 {
			return true
		}
		if i%10 == 0 {
			for _, h := range w {
				pPostMessage.Call(h, 0x10, 0, 0)
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return false
}

// restartHelper opens the updated helper in a console window of its own and ends this one.
func restartHelper() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(exe, "helper")
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x10, NoInheritHandles: true}
	if c.Start() == nil {
		os.Exit(0)
	}
}

func findEdge() string {
	for _, v := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		p := filepath.Join(os.Getenv(v), "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// openWindow shows the dashboard and returns once its window has been closed.
func openWindow(url string, soft bool) error {
	edge := findEdge()
	if edge == "" {
		return fmt.Errorf("Microsoft Edge wasn't found, and the dashboard window needs it")
	}
	args := []string{"--app=" + url, "--user-data-dir=" + filepath.Join(dataDir(), "window"), "--no-first-run",
		"--no-default-browser-check", "--disable-extensions", "--disable-sync", "--disable-background-networking", "--disable-background-mode", "--disable-features=msEdgeStartupBoost"}
	if soft {
		args = append(args, "--disable-gpu")
	}
	cmd := exec.Command(edge, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go moveToUltrawide()
	return waitForWindow(cmd)
}

// waitForWindow returns once the dashboard's window is gone. Edge can hand a new window to a copy
// of itself that's already running and end at once, or keep running with no window left, so the
// window itself is what counts.
func waitForWindow(cmd *exec.Cmd) error {
	start, ended := time.Now(), make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	seen, missing := false, 0
	for {
		select {
		case err := <-ended:
			if time.Since(start) > 5*time.Second && len(dashboardWindows()) == 0 {
				return nil
			}
			if err != nil && !seen {
				return err
			}
			ended = nil // handed over
		case <-time.After(2 * time.Second):
			if w := dashboardWindows(); len(w) > 0 {
				if time.Since(start) < time.Minute { // Edge writes its own over it while the page loads
					for _, h := range w {
						nameWindow(h)
					}
				}
				seen, missing = true, 0
			} else if missing++; seen && missing >= 5 {
				return nil
			}
		}
	}
}

func alert(msg string) {
	t, _ := syscall.UTF16PtrFromString(windowTitle)
	m, err := syscall.UTF16PtrFromString(msg)
	if err == nil {
		pMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x40)
	}
}

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// ---- Saved passwords: encrypted by Windows, readable only by this user account ----

var (
	crypt32         = syscall.NewLazyDLL("crypt32.dll")
	pProtect        = crypt32.NewProc("CryptProtectData")
	pUnprotect      = crypt32.NewProc("CryptUnprotectData")
	pSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

type blob struct {
	n uint32
	p *byte
}

func dpapi(p *syscall.LazyProc, in []byte) ([]byte, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("nothing to protect")
	}
	src := blob{uint32(len(in)), &in[0]}
	var out blob
	r, _, err := p.Call(uintptr(unsafe.Pointer(&src)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(out.p)))
	return append([]byte(nil), unsafe.Slice(out.p, out.n)...), nil
}

func protect(b []byte) ([]byte, error)   { return dpapi(pProtect, b) }
func unprotect(b []byte) ([]byte, error) { return dpapi(pUnprotect, b) }

func hideTyping() func() {
	h := syscall.Handle(os.Stdin.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) != nil {
		return func() {}
	}
	pSetConsoleMode.Call(uintptr(h), uintptr(mode&^4))
	return func() { pSetConsoleMode.Call(uintptr(h), uintptr(mode)) }
}

// ---- Start with Windows ----

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func reg(args ...string) error {
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "reg.exe"), args...)
	hideWindow(c)
	return c.Run()
}

func startsWithWindows() bool { return reg("query", runKey, "/v", "CommandCenter") == nil }

func setStartWithWindows(on bool) error {
	if on == startsWithWindows() {
		return nil
	}
	if !on {
		return reg("delete", runKey, "/v", "CommandCenter", "/f")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return reg("add", runKey, "/v", "CommandCenter", "/t", "REG_SZ", "/d", `"`+exe+`"`, "/f")
}
