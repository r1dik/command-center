package main

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	gdi32            = syscall.NewLazyDLL("gdi32.dll")
	advapi32         = syscall.NewLazyDLL("advapi32.dll")
	pRegGetValue     = advapi32.NewProc("RegGetValueW")
	pMonitorInfo     = user32.NewProc("GetMonitorInfoW")
	pDisplayDevices  = user32.NewProc("EnumDisplayDevicesW")
	pFindWindowEx    = user32.NewProc("FindWindowExW")
	pEnumChildren    = user32.NewProc("EnumChildWindows")
	pWindowProcess   = user32.NewProc("GetWindowThreadProcessId")
	pWindowRect      = user32.NewProc("GetWindowRect")
	pPrintWindow     = user32.NewProc("PrintWindow")
	pCreateDC        = gdi32.NewProc("CreateCompatibleDC")
	pDeleteDC        = gdi32.NewProc("DeleteDC")
	pCreateDIB       = gdi32.NewProc("CreateDIBSection")
	pSelectObject    = gdi32.NewProc("SelectObject")
	pDeleteObject    = gdi32.NewProc("DeleteObject")
	pMonitorFromRect = user32.NewProc("MonitorFromRect")
)

func registryText(key, name string) string {
	k, _ := syscall.UTF16PtrFromString(key)
	n, _ := syscall.UTF16PtrFromString(name)
	var buf [1024]uint16
	size := uint32(len(buf) * 2)
	if r, _, _ := pRegGetValue.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(n)), 2, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

var enginePath string

// wallpaperEngineConfig finds Wallpaper Engine's settings file, or returns "".
func wallpaperEngineConfig() string {
	if enginePath != "" {
		return enginePath
	}
	var dirs []string
	if p := registryText(`Software\WallpaperEngine`, "installPath"); p != "" {
		dirs = append(dirs, p, filepath.Dir(p))
	}
	const tail = `steamapps\common\wallpaper_engine`
	if p := registryText(`Software\Valve\Steam`, "SteamPath"); p != "" {
		dirs = append(dirs, filepath.Join(filepath.FromSlash(p), tail))
	}
	mask, _, _ := pLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		d := string(rune('A'+i)) + `:\`
		if p, _ := syscall.UTF16PtrFromString(d); mask&(1<<i) != 0 {
			if t, _, _ := pDriveType.Call(uintptr(unsafe.Pointer(p))); t == 3 {
				for _, lib := range []string{`Program Files (x86)\Steam`, "SteamLibrary", "Steam", `Games\SteamLibrary`, `Games\Steam`} {
					dirs = append(dirs, d+filepath.Join(lib, tail))
				}
			}
		}
	}
	for _, d := range dirs {
		f := filepath.Join(d, "config.json")
		if _, err := os.Stat(f); err == nil && strings.EqualFold(filepath.Base(d), "wallpaper_engine") {
			enginePath = f
			return f
		}
	}
	return ""
}

func dashboardMonitor() (rect, bool) {
	pDpiContext.Call(^uintptr(3))
	foundRects = nil
	pEnumMonitors.Call(0, 0, monitorCB, 0)
	return pickMonitor(foundRects)
}

// displayNames lists what the dashboard's screen may be called in Wallpaper Engine's settings.
func displayNames() []string {
	r, ok := dashboardMonitor()
	if !ok {
		return nil
	}
	h, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), 2)
	var info struct {
		size          uint32
		monitor, work rect
		flags         uint32
		device        [32]uint16
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := pMonitorInfo.Call(h, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return nil
	}
	var dev struct {
		size       uint32
		name       [32]uint16
		text       [128]uint16
		flags      uint32
		id, regkey [128]uint16
	}
	dev.size = uint32(unsafe.Sizeof(dev))
	var out []string
	if ok, _, _ := pDisplayDevices.Call(uintptr(unsafe.Pointer(&info.device[0])), 0, uintptr(unsafe.Pointer(&dev)), 1); ok != 0 {
		out = append(out, syscall.UTF16ToString(dev.id[:]))
	}
	return append(out, syscall.UTF16ToString(info.device[:]))
}

var (
	wallTarget rect
	wallNames  map[uint32]string
	wallFound  uintptr
	wallCB     = syscall.NewCallback(func(h, _ uintptr) uintptr {
		var pid uint32
		pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
		if n := strings.ToLower(wallNames[pid]); n != "wallpaper64.exe" && n != "wallpaper32.exe" {
			return 1
		}
		var r rect
		if ok, _, _ := pWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 || r != wallTarget {
			return 1
		}
		wallFound = h
		return 0
	})
)

// photographWallpaper asks Windows to draw the wallpaper window on the dashboard's screen into
// a picture, even though the dashboard covers it. It returns nil if that isn't possible.
func photographWallpaper() *image.RGBA {
	target, ok := dashboardMonitor()
	if !ok {
		return nil
	}
	wallTarget, wallNames, wallFound = target, processMap(), 0
	for _, class := range []string{"Progman", "WorkerW"} {
		c, _ := syscall.UTF16PtrFromString(class)
		for h, _, _ := pFindWindowEx.Call(0, 0, uintptr(unsafe.Pointer(c)), 0); h != 0 && wallFound == 0; h, _, _ = pFindWindowEx.Call(0, h, uintptr(unsafe.Pointer(c)), 0) {
			pEnumChildren.Call(h, wallCB, 0)
		}
	}
	if wallFound == 0 {
		return nil
	}
	h, out := wallFound, make(chan *image.RGBA, 1)
	go func() { out <- photograph(h, int(target.R-target.L), int(target.B-target.T)) }()
	select {
	case img := <-out:
		return img
	case <-time.After(5 * time.Second): // it isn't responding; leave it be
		return nil
	}
}

func photograph(window uintptr, w, h int) *image.RGBA {
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil
	}
	dc, _, _ := pCreateDC.Call(0)
	if dc == 0 {
		return nil
	}
	defer pDeleteDC.Call(dc)
	head := struct {
		size         uint32
		w, h         int32
		planes, bits uint16
		compression  uint32
		rest         [5]uint32
		colors       uint32
	}{size: 40, w: int32(w), h: int32(-h), planes: 1, bits: 32}
	var bits *byte
	bmp, _, _ := pCreateDIB.Call(dc, uintptr(unsafe.Pointer(&head)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil
	}
	defer pDeleteObject.Call(bmp)
	old, _, _ := pSelectObject.Call(dc, bmp)
	defer pSelectObject.Call(dc, old)
	if ok, _, _ := pPrintWindow.Call(window, dc, 3); ok == 0 { // its contents, including what the graphics card drew
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	src := unsafe.Slice(bits, w*h*4)
	for i := 0; i < len(src); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = src[i+2], src[i+1], src[i], 255
	}
	return img
}
