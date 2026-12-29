package main

import (
	"slices"
	"syscall"
	"unsafe"
)

var (
	pGetStyle  = user32.NewProc("GetWindowLongPtrW")
	pIsZoomed  = user32.NewProc("IsZoomed")
	pMonitorOf = user32.NewProc("MonitorFromWindow")
	pDwmGet    = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
)

// fullWindows lists the programs with a window that fills a whole screen, wherever it is in the
// stack. It asks Windows about its windows, never the programs.
var fullWindows = func() (out []uint32) {
	enumLock.Lock()
	openWins = nil
	pEnumWindows.Call(openWinCB, 0)
	wins := openWins
	enumLock.Unlock()
	for _, h := range wins {
		var pid uint32
		if pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid))); pid != 0 && !slices.Contains(out, pid) && fillsScreen(h) {
			out = append(out, pid)
		}
	}
	return out
}

func fillsScreen(h uintptr) bool {
	const (
		style, extended           = ^uintptr(15), ^uintptr(19) // -16 and -20
		caption                   = 0xc00000
		toolWindow, seeThrough    = 0x80, 0x20 // small helpers, and overlays that clicks go through
		neverInFront              = 0x8000000
		cloaked, nearest, notOpen = 14, 2, 0
	)
	if v, _, _ := pIsIconic.Call(h); v != notOpen {
		return false
	}
	var r rect
	info := struct {
		size          uint32
		monitor, work rect
		flags         uint32
	}{size: 40}
	m, _, _ := pMonitorOf.Call(h, nearest)
	if ok, _, _ := pWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return false
	}
	if ok, _, _ := pMonitorInfo.Call(m, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return false
	}
	if s := info.monitor; r.L > s.L+1 || r.T > s.T+1 || r.R < s.R-1 || r.B < s.B-1 {
		return false
	}
	st, _, _ := pGetStyle.Call(h, style)
	if z, _, _ := pIsZoomed.Call(h); z != 0 && st&caption == caption { // an ordinary window, maximized
		return false
	}
	if x, _, _ := pGetStyle.Call(h, extended); x&(toolWindow|seeThrough|neverInFront) != 0 {
		return false
	}
	var hidden uint32
	pDwmGet.Call(h, cloaked, uintptr(unsafe.Pointer(&hidden)), 4)
	return hidden == 0
}
