package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	pSystemInfo       = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQuerySystemInformation")
	pForegroundWindow = user32.NewProc("GetForegroundWindow")
)

// systemList asks Windows for its list of running programs. b is reused, and returned larger if it
// had to grow.
func systemList(b []byte) (list, kept []byte) {
	if b == nil {
		b = make([]byte, 1<<20)
	}
	for range 4 {
		var need uint32
		r, _, _ := pSystemInfo.Call(5, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&need)))
		if uint32(r) == 0 {
			return b[:min(int(need), len(b))], b
		}
		if uint32(r) != 0xc0000004 || need > 64<<20 { // anything other than "too small"
			return nil, b
		}
		b = make([]byte, int(need)+256<<10)
	}
	return nil, b
}

func addressOf(b []byte) uint64 {
	if len(b) == 0 {
		return 0
	}
	return uint64(uintptr(unsafe.Pointer(&b[0])))
}

// programs lists running programs with the time each of their threads has used. It opens none of them.
func (s *source) programs(want func(uint32, string) bool) []program {
	var list []byte
	list, s.list = systemList(s.list)
	return parsePrograms(list, addressOf(list), want)
}

// listRunning lists every running program, without opening any.
func listRunning() []running {
	list, _ := systemList(nil)
	return parseRunning(list, addressOf(list))
}

// foreground is the program whose window is in front, unless it's this app or the desktop.
func foreground() (target, bool) {
	h, _, _ := pForegroundWindow.Call()
	var pid uint32
	if h == 0 {
		return target{}, false
	}
	pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
	var c [128]uint16
	pGetClassName.Call(h, uintptr(unsafe.Pointer(&c[0])), 128)
	switch syscall.UTF16ToString(c[:]) {
	case "Progman", "WorkerW", "Shell_TrayWnd":
		return target{}, false
	}
	for _, own := range dashboardWindows() {
		if own == h {
			return target{}, false
		}
	}
	return target{pid: pid}, pid != 0
}

// bound looks only while a game runs or something fills the screen, so it costs nothing otherwise.
func (s *source) bound(a *App, m map[string]float64) *Bound {
	t, ok := a.runningGame()
	if !ok && s.gpu != nil && fullscreenApp() {
		if t, ok = foreground(); !ok && s.watch.pid != 0 { // the dashboard was clicked: the game is still there
			t, ok = target{name: s.watch.name, pid: s.watch.pid}, true
		}
	}
	if !ok || s.gpu == nil {
		s.watch, s.list = boundWatch{}, nil
		return nil
	}
	ps, at := s.programs(t.is), time.Now()
	if !t.listed && len(ps) == 1 {
		t.name, _ = programName(ps[0].name, nil)
	}
	gpu, clock := s.gpu.busy(m)
	l := load{gpu: gpu, clock: clock, cpu: m["cpu.usage"]}
	b := s.watch.next(t, ps, at, l)
	if b != nil {
		m["game.thread"] = b.Thread
	}
	return b
}

type nvmlSample struct {
	at    uint64
	value uint32 // the start of an 8-byte field
	_     uint32
}

// busy is the graphics card's load since the last call, from the readings its driver keeps, or
// the latest one if there are none. It's -1 when unknown. The second number is the clock, as a
// part of the card's top clock.
func (n *nvml) busy(m map[string]float64) (float64, float64) {
	usage, ok := m["gpu.usage"]
	if !ok {
		return -1, 1
	}
	clock := 1.0
	var top uint32
	if n.call("nvmlDeviceGetMaxClockInfo", n.dev, 0, uintptr(unsafe.Pointer(&top))) && top > 0 && m["gpu.clock"] > 0 {
		clock = min(1, m["gpu.clock"]/float64(top))
	}
	first := n.seen == 0
	var kind, count uint32
	pk, pc := uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&count))
	if !n.call("nvmlDeviceGetSamples", n.dev, 1, uintptr(n.seen), pk, pc, 0) || count == 0 || count > 10000 {
		return usage, clock
	}
	list := make([]nvmlSample, count)
	if !n.call("nvmlDeviceGetSamples", n.dev, 1, uintptr(n.seen), pk, pc, uintptr(unsafe.Pointer(&list[0]))) || kind != 1 {
		return usage, clock
	}
	sum, used := 0.0, 0
	for _, v := range list[:min(int(count), len(list))] {
		if v.at > n.seen && v.value <= 100 {
			sum += float64(v.value)
			used++
		}
	}
	for _, v := range list[:min(int(count), len(list))] {
		n.seen = max(n.seen, v.at)
	}
	if first || used == 0 { // the first list goes back to before the game
		return usage, clock
	}
	return sum / float64(used), clock
}
