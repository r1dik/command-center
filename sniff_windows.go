package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var pShellExecute = shell32.NewProc("ShellExecuteW")

// findSniffer looks at a copy that's open, then the programs Windows remembers running, then the usual folders.
func findSniffer() string {
	for pid, exe := range processMap() {
		if sniffName.MatchString(exe) {
			if p := programPath(pid); p != "" {
				return p
			}
		}
	}
	for _, key := range []string{
		`HKCU\Software\Classes\Local Settings\Software\Microsoft\Windows\Shell\MuiCache`,
		`HKCU\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Compatibility Assistant\Store`,
		`HKCU\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers`,
	} {
		c := exec.Command("reg", "query", key)
		hideWindow(c)
		b, _ := c.Output()
		for _, p := range sniffPath.FindAllString(string(b), 50) {
			if isFile(p) {
				return p
			}
		}
	}
	home := os.Getenv("USERPROFILE")
	near := []string{}
	for _, h := range []string{home, os.Getenv("OneDrive")} {
		if h != "" {
			near = append(near, filepath.Join(h, "Desktop"), filepath.Join(h, "Downloads"), filepath.Join(h, "Documents"))
		}
	}
	local := os.Getenv("LocalAppData")
	near = append(near, filepath.Join(local, "Programs"), filepath.Join(local, `Microsoft\WinGet\Packages`), filepath.Join(home, "scoop", "apps"),
		os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), filepath.Join(os.Getenv("ProgramData"), `chocolatey\lib`))
	if p := searchSniffer(near, 3, time.Now().Add(8*time.Second)); p != "" {
		return p
	}
	drives := []string{}
	for l := 'A'; l <= 'Z'; l++ {
		root := string(l) + `:\`
		p, _ := syscall.UTF16PtrFromString(root)
		if t, _, _ := pDriveType.Call(uintptr(unsafe.Pointer(p))); t == 3 { // built in
			drives = append(drives, root)
		}
	}
	return searchSniffer(drives, 3, time.Now().Add(12*time.Second))
}

func openSniffer(path, drive string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pRoInit.Call(0)
	var owner uintptr // with the dashboard as owner, Windows' question comes to the front
	if w := dashboardWindows(); len(w) > 0 {
		owner = w[0]
	}
	text := func(s string) uintptr { p, _ := syscall.UTF16PtrFromString(s); return uintptr(unsafe.Pointer(p)) }
	// No quotes around the drive: a backslash before a quote would swallow it.
	r, _, err := pShellExecute.Call(owner, text("runas"), text(path), text("scan "+drive), text(filepath.Dir(path)), 1)
	if r > 32 {
		return nil
	}
	if errors.Is(err, syscall.Errno(1223)) || r == 5 {
		return errors.New("SpaceSniffer wasn't opened, because Windows didn't get a yes")
	}
	return fmt.Errorf("Windows couldn't open SpaceSniffer: %s", strings.TrimSpace(err.Error()))
}
