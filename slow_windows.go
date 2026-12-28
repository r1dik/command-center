package main

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	pGetWindow = user32.NewProc("GetWindow")
	openWins   []uintptr // enumLock guards it
	openWinCB  = syscall.NewCallback(func(h, _ uintptr) uintptr {
		if v, _, _ := pIsVisible.Call(h); v != 0 {
			if owner, _, _ := pGetWindow.Call(h, 4); owner == 0 {
				openWins = append(openWins, h)
			}
		}
		return 1
	})
)

func ownPID() uint32 { return uint32(os.Getpid()) }

// askToClose does what the X on each of their windows does.
func askToClose(ps []running) (asked int, err error) {
	want := map[uint32]bool{}
	for _, p := range ps {
		want[p.pid] = true
	}
	enumLock.Lock()
	openWins = nil
	pEnumWindows.Call(openWinCB, 0)
	wins := openWins
	enumLock.Unlock()
	refused := false
	for _, h := range wins {
		var pid uint32
		if pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid))); want[pid] {
			if r, _, _ := pPostMessage.Call(h, 0x10, 0, 0); r != 0 {
				asked++
			} else {
				refused = true
			}
		}
	}
	if asked == 0 && refused {
		return 0, asAdministrator
	}
	return asked, nil
}

var asAdministrator = errors.New("It runs as administrator, so you have to close it yourself")

func endPrograms(ps []running) error {
	ended, last := 0, error(nil)
	for _, p := range ps {
		h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE|0x1000, false, p.pid)
		if errors.Is(err, syscall.Errno(87)) { // it has closed meanwhile
			ended++
			continue
		} else if err != nil {
			last = err
			continue
		}
		var made, x, y, z syscall.Filetime
		if syscall.GetProcessTimes(h, &made, &x, &y, &z) == nil && uint64(made.HighDateTime)<<32|uint64(made.LowDateTime) == p.created {
			if err := syscall.TerminateProcess(h, 1); err != nil {
				last = err
			} else {
				ended++
			}
		}
		syscall.CloseHandle(h)
	}
	if ended == 0 && errors.Is(last, syscall.ERROR_ACCESS_DENIED) {
		return asAdministrator
	}
	return nil
}
