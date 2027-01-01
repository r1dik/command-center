package main

import (
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	pThreadOf     = user32.NewProc("GetWindowThreadProcessId")
	pInFront      = user32.NewProc("GetForegroundWindow")
	pShareInput   = user32.NewProc("AttachThreadInput")
	pBringToTop   = user32.NewProc("BringWindowToTop")
	pThisThread   = syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentThreadId")
	quotedProgram = regexp.MustCompile(`^"([^"]+\.exe)"|^(.+?\.exe)(\s|$)`)
)

// playerAtSignIn finds the media app if it starts with Windows.
func playerAtSignIn() string {
	h, err := openKey(syscall.HKEY_CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`)
	if err != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)
	m := quotedProgram.FindStringSubmatch(keyText(h, "Stream Player"))
	if m == nil {
		return ""
	}
	p := m[1] + m[2]
	if !playerName.MatchString(baseName(p)) {
		return ""
	}
	return p
}

// bringForward puts a program's window in front once it's there. Windows only lets the program in
// front do that, and right after a press in the dashboard that's the dashboard.
func bringForward(name *regexp.Regexp, wait time.Duration) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(400 * time.Millisecond) {
		front, _, _ := pInFront.Call()
		names := processMap()
		if name.MatchString(programOf(front, names)) {
			return true
		}
		ours := false
		for _, w := range dashboardWindows() {
			ours = ours || w == front
		}
		if !ours { // something else was clicked meanwhile; leave it
			if front != 0 && !strings.EqualFold(programOf(front, names), "explorer.exe") {
				return false
			}
		}
		enumLock.Lock()
		openWins = nil
		pEnumWindows.Call(openWinCB, 0)
		wins := openWins
		enumLock.Unlock()
		for _, w := range wins {
			if !name.MatchString(programOf(w, names)) {
				continue
			}
			if v, _, _ := pIsIconic.Call(w); v != 0 {
				pShowWindow.Call(w, 9)
			}
			me, _, _ := pThisThread.Call()
			other, _, _ := pThreadOf.Call(front, 0)
			shared := uintptr(0)
			if front != 0 && other != me {
				shared, _, _ = pShareInput.Call(me, other, 1)
			}
			pBringToTop.Call(w)
			pForeground.Call(w)
			if shared != 0 {
				pShareInput.Call(me, other, 0)
			}
			break
		}
	}
	return false
}

func programOf(h uintptr, names map[uint32]string) string {
	var pid uint32
	pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
	return names[pid]
}
