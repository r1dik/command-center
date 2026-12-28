package main

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// The window belongs to Edge, so by itself the taskbar treats it as Edge's. These settings on the
// window give it a name of its own, and make a pinned icon open Command Center.

const appID = "CommandCenter.Dashboard"

var (
	pTaskMemFree     = combase.NewProc("CoTaskMemFree")
	pWindowStore     = shell32.NewProc("SHGetPropertyStoreForWindow")
	iidPropertyStore = guid{0x886d8eeb, 0x8cf2, 0x4446, [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}
	appSettings      = guid{0x9f4c2855, 0x9f79, 0x4b39, [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}}
)

type propKey struct {
	set guid
	id  uint32
}

type propText struct {
	kind uint16
	_    [6]byte
	text *uint16
	_    uintptr
}

const (
	relaunchCommand = 2
	relaunchIcon    = 3
	relaunchName    = 4
	windowAppID     = 5
)

func windowStore(h uintptr) *com {
	var s *com
	if r, _, _ := pWindowStore.Call(h, uintptr(unsafe.Pointer(&iidPropertyStore)), uintptr(unsafe.Pointer(&s))); int32(r) < 0 {
		return nil
	}
	return s
}

func windowSetting(s *com, id uint32) string {
	k, v := propKey{appSettings, id}, propText{}
	if s.call(5, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v))) != nil || v.kind != 31 || v.text == nil {
		return ""
	}
	defer pTaskMemFree.Call(uintptr(unsafe.Pointer(v.text)))
	return syscall.UTF16ToString(unsafe.Slice(v.text, textLength(v.text)))
}

func textLength(p *uint16) (n int) {
	for n < 1000 && *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) != 0 {
		n++
	}
	return n
}

func nameWindow(h uintptr) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pRoInit.Call(1)
	s := windowStore(h)
	if s == nil {
		return
	}
	defer s.release()
	command := `"` + self + `"`
	if windowSetting(s, windowAppID) == appID && windowSetting(s, relaunchCommand) == command {
		return
	}
	for _, p := range []struct {
		id   uint32
		text string
	}{{relaunchCommand, command}, {relaunchName, windowTitle}, {relaunchIcon, self + ",0"}, {windowAppID, appID}} { // the name comes last, by Windows' rules
		t, err := syscall.UTF16PtrFromString(p.text)
		if err != nil {
			return
		}
		k, v := propKey{appSettings, p.id}, propText{kind: 31, text: t}
		s.call(6, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v)))
		runtime.KeepAlive(t)
	}
	s.call(7)
}
