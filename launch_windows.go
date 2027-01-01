package main

import (
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var pTCPTable = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// listeningApp finds the program that answers on one of this PC's ports.
func listeningApp(port int) string {
	for _, pid := range listeners(port) {
		if p := programPath(pid); p != "" {
			return p
		}
	}
	return ""
}

func listeners(port int) (out []uint32) {
	if port == 0 {
		return nil
	}
	for _, t := range []struct{ family, row, port, pid int }{{2, 24, 8, 20}, {23, 56, 20, 52}} { // IPv4, IPv6
		size := uint32(64 << 10)
		var b []byte
		for range 4 {
			b = make([]byte, size)
			if r, _, _ := pTCPTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(t.family), 3, 0); r == 0 {
				break
			} else if r != 122 { // anything but "needs more room"
				size = 0
				break
			}
			b = nil
		}
		if size == 0 || len(b) < 4 {
			continue
		}
		for i := range int(binary.LittleEndian.Uint32(b)) {
			row := 4 + i*t.row
			if row+t.row > len(b) {
				break
			}
			if int(binary.BigEndian.Uint16(b[row+t.port:])) == port {
				out = append(out, binary.LittleEndian.Uint32(b[row+t.pid:]))
			}
		}
	}
	return out
}

func programPath(pid uint32) string {
	h, err := syscall.OpenProcess(0x1000, false, pid) // may ask for its name, nothing more
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	var buf [1024]uint16
	n := uint32(len(buf))
	if r, _, _ := pImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// launch starts a program on its own: normal priority, its own console, and it stays open when
// Command Center closes.
func launch(path string, options []string) error {
	c := exec.Command(path, options...)
	c.Dir = filepath.Dir(path)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x10 | 0x20, NoInheritHandles: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// openPage opens a web address in the default browser.
func openPage(u string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pRoInit.Call(0)
	if r, _, err := pShellExecute.Call(0, wideText("open"), wideText(u), 0, 0, 1); r <= 32 {
		return fmt.Errorf("Windows couldn't open your browser: %w", err)
	}
	return nil
}
