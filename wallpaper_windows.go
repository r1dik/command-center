package main

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	pImageName       = kernel32.NewProc("QueryFullProcessImageNameW")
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

// runningFrom returns the folder a program was started from. Only used for Wallpaper Engine.
func runningFrom(names ...string) string {
	for pid, exe := range processMap() {
		for _, n := range names {
			if !strings.EqualFold(exe, n) {
				continue
			}
			h, err := syscall.OpenProcess(0x1000, false, pid) // may ask for its name, nothing more
			if err != nil {
				continue
			}
			var buf [1024]uint16
			size := uint32(len(buf))
			ok, _, _ := pImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
			syscall.CloseHandle(h)
			if ok != 0 {
				return filepath.Dir(syscall.UTF16ToString(buf[:]))
			}
		}
	}
	return ""
}

var libraryPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

// wallpaperEngineConfig finds Wallpaper Engine's settings file, or says where it looked.
func wallpaperEngineConfig() (string, []string) {
	if enginePath != "" {
		if _, err := os.Stat(enginePath); err == nil {
			return enginePath, nil
		}
		enginePath = ""
	}
	var dirs []string
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if d := runningFrom("wallpaper64.exe", "wallpaper32.exe"); d != "" {
		add(d)
		add(filepath.Dir(d)) // some of its programs live in a bin folder
	}
	if p := registryText(`Software\WallpaperEngine`, "installPath"); p != "" {
		add(p)
		add(filepath.Dir(p))
	}
	const tail = `steamapps\common\wallpaper_engine`
	if p := registryText(`Software\Valve\Steam`, "SteamPath"); p != "" {
		steam := filepath.FromSlash(p)
		add(filepath.Join(steam, tail))
		b, _ := os.ReadFile(filepath.Join(steam, `steamapps\libraryfolders.vdf`))
		for _, m := range libraryPath.FindAllSubmatch(b, 32) {
			add(filepath.Join(strings.ReplaceAll(string(m[1]), `\\`, `\`), tail))
		}
	}
	add(filepath.Join(os.Getenv("ProgramFiles(x86)"), "Steam", tail))
	for _, d := range dirs {
		f := filepath.Join(d, "config.json")
		if _, err := os.Stat(f); err == nil {
			enginePath = f
			return f, nil
		}
	}
	return "", dirs
}

func dashboardMonitor() (rect, bool) {
	pDpiContext.Call(^uintptr(3))
	foundRects = nil
	pEnumMonitors.Call(0, 0, monitorCB, 0)
	return pickMonitor(foundRects)
}

func thisScreen() screen {
	r, ok := dashboardMonitor()
	if !ok {
		return screen{index: -1}
	}
	return screen{names: displayNames(r), index: slices.Index(foundRects, r), left: int(r.L), top: int(r.T)}
}

// displayNames lists Windows' names for a screen.
func displayNames(r rect) []string {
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
	wallOthers []rect
	wallCB     = syscall.NewCallback(func(h, _ uintptr) uintptr {
		var pid uint32
		pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
		if n := strings.ToLower(wallNames[pid]); n != "wallpaper64.exe" && n != "wallpaper32.exe" {
			return 1
		}
		var r rect
		if ok, _, _ := pWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 || r != wallTarget {
			if len(wallOthers) < 8 {
				wallOthers = append(wallOthers, r)
			}
			return 1
		}
		wallFound = h
		return 0
	})
)

// photographWallpaper asks Windows to draw the wallpaper window on the dashboard's screen into
// a picture, even though the dashboard covers it. Without one, it says why.
func photographWallpaper() (*image.RGBA, string) {
	target, ok := dashboardMonitor()
	if !ok {
		return nil, "no ultrawide screen found"
	}
	wallTarget, wallNames, wallFound, wallOthers = target, processMap(), 0, nil
	for _, class := range []string{"Progman", "WorkerW"} {
		c, _ := syscall.UTF16PtrFromString(class)
		for h, _, _ := pFindWindowEx.Call(0, 0, uintptr(unsafe.Pointer(c)), 0); h != 0 && wallFound == 0; h, _, _ = pFindWindowEx.Call(0, h, uintptr(unsafe.Pointer(c)), 0) {
			pEnumChildren.Call(h, wallCB, 0)
		}
	}
	if wallFound == 0 {
		return nil, fmt.Sprintf("no wallpaper window covers %v; others: %v", target, wallOthers)
	}
	h, out := wallFound, make(chan *image.RGBA, 1)
	go func() { out <- photograph(h, int(target.R-target.L), int(target.B-target.T)) }()
	select {
	case img := <-out:
		if img == nil {
			return nil, "Windows wouldn't draw the wallpaper"
		}
		return img, "taken"
	case <-time.After(5 * time.Second): // leave it be
		return nil, "the wallpaper didn't respond"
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
