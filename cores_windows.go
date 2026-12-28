package main

import (
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	pRegCreate     = advapi32.NewProc("RegCreateKeyExW")
	pRegSet        = advapi32.NewProc("RegSetValueExW")
	pRegDelete     = advapi32.NewProc("RegDeleteKeyW")
	pShellExecEx   = shell32.NewProc("ShellExecuteExW")
	coreDriverRoot = syscall.Handle(syscall.HKEY_LOCAL_MACHINE)
)

const coreDriver = `SYSTEM\CurrentControlSet\Services\amd3dvcache`

// fastCores are the cores without the extra cache, or 0 when all have the same.
var fastCores = sync.OnceValue(func() uint64 {
	var n uint32
	pProcInfoEx.Call(2, 0, uintptr(unsafe.Pointer(&n)))
	if n == 0 {
		return 0
	}
	b := make([]byte, n)
	if r, _, _ := pProcInfoEx.Call(2, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return 0
	}
	if mask := offVCacheMask(b[:n]); bits.OnesCount64(mask) >= 4 {
		return mask
	}
	return 0
})

type coreTimes struct {
	idle, kernel, user, dpc, interrupt int64 // kernel includes idle
	count                              uint32
}

func readCoreTimes() []coreTimes {
	var b [64]coreTimes
	var n uint32
	if r, _, _ := pSystemInfo.Call(8, uintptr(unsafe.Pointer(&b[0])), unsafe.Sizeof(b), uintptr(unsafe.Pointer(&n))); r != 0 {
		return nil
	}
	return b[:int(n)/int(unsafe.Sizeof(b[0]))]
}

// coreLoad says how busy the extra cache cores and the faster ones were between two readings.
func coreLoad(was, now []coreTimes, fast uint64) (cachePct, fastPct float64, ok bool) {
	if len(was) != len(now) || len(now) == 0 {
		return 0, 0, false
	}
	var busy, total [2]int64
	for i := range now {
		h := fast >> i & 1
		t := now[i].kernel - was[i].kernel + now[i].user - was[i].user
		total[h] += t
		busy[h] += t - (now[i].idle - was[i].idle)
	}
	if total[0] <= 0 || total[1] <= 0 {
		return 0, 0, false
	}
	pct := func(h int) float64 { return min(100, max(0, 100*float64(busy[h])/float64(total[h]))) }
	return pct(0), pct(1), true
}

// ---- the driver's list ----

func openKey(root syscall.Handle, path string) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	return h, syscall.RegOpenKeyEx(root, p, 0, syscall.KEY_READ, &h)
}

func keyNames(h syscall.Handle) (out []string) {
	for i := uint32(0); i < 1000; i++ {
		var b [256]uint16
		n := uint32(len(b))
		if syscall.RegEnumKeyEx(h, i, &b[0], &n, nil, nil, nil, nil) != nil {
			break
		}
		out = append(out, syscall.UTF16ToString(b[:n]))
	}
	return out
}

func keyValue(h syscall.Handle, name string) (kind uint32, b []byte) {
	p, _ := syscall.UTF16PtrFromString(name)
	b = make([]byte, 1024)
	n := uint32(len(b))
	if syscall.RegQueryValueEx(h, p, nil, &kind, &b[0], &n) != nil {
		return 0, nil
	}
	return kind, b[:n]
}

func readCores() coreList { return readCoresAt(coreDriverRoot, coreDriver) }

func readCoresAt(root syscall.Handle, driver string) coreList {
	out := coreList{Ours: map[string]uint32{}, Others: map[string]coreLine{}}
	h, err := openKey(root, driver)
	if err != nil {
		return out
	}
	syscall.RegCloseKey(h)
	out.Driver = true
	if h, err = openKey(root, driver+`\Preferences\App`); err != nil {
		return out
	}
	defer syscall.RegCloseKey(h)
	for _, name := range keyNames(h) {
		k, err := openKey(h, name)
		if err != nil {
			continue
		}
		l := coreLine{Half: ^uint32(0)}
		if kind, b := keyValue(k, "EndsWith"); kind == syscall.REG_SZ && len(b) >= 2 {
			l.Program = syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), len(b)/2))
		}
		if kind, b := keyValue(k, "Type"); kind == syscall.REG_DWORD && len(b) == 4 {
			l.Half = *(*uint32)(unsafe.Pointer(&b[0]))
		}
		syscall.RegCloseKey(k)
		if e, ours := strings.CutPrefix(name, coreMark); ours && l.Program == e {
			out.Ours[e] = l.Half
		} else if ours {
			out.Ours[e] = ^uint32(0) // damaged: never what we want, so it's written again or removed
		} else if l.Half <= halfCache {
			out.Others[name] = l
		}
	}
	return out
}

// writeCoresAt makes our lines match want and leaves every other line alone.
func writeCoresAt(root syscall.Handle, driver string, want map[string]uint32) error {
	list := readCoresAt(root, driver)
	if !list.Driver {
		return errors.New("AMD's 3D V-Cache driver isn't installed")
	}
	for e := range list.Ours {
		if _, keep := want[e]; !keep {
			p, _ := syscall.UTF16PtrFromString(driver + `\Preferences\App\` + coreMark + e)
			if r, _, _ := pRegDelete.Call(uintptr(root), uintptr(unsafe.Pointer(p))); r != 0 {
				return syscall.Errno(r)
			}
		}
	}
	for e, half := range want {
		if got, ok := list.Ours[e]; ok && got == half {
			continue
		}
		p, err := syscall.UTF16PtrFromString(driver + `\Preferences\App\` + coreMark + e)
		if err != nil {
			return err
		}
		var h syscall.Handle
		if r, _, _ := pRegCreate.Call(uintptr(root), uintptr(unsafe.Pointer(p)), 0, 0, 0, syscall.KEY_WRITE, 0, uintptr(unsafe.Pointer(&h)), 0); r != 0 {
			return syscall.Errno(r)
		}
		name, _ := syscall.UTF16FromString(e)
		ends, _ := syscall.UTF16PtrFromString("EndsWith")
		kind, _ := syscall.UTF16PtrFromString("Type")
		r1, _, _ := pRegSet.Call(uintptr(h), uintptr(unsafe.Pointer(kind)), 0, syscall.REG_DWORD, uintptr(unsafe.Pointer(&half)), 4)
		r2, _, _ := pRegSet.Call(uintptr(h), uintptr(unsafe.Pointer(ends)), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&name[0])), uintptr(2*len(name)))
		syscall.RegCloseKey(h)
		if r := max(r1, r2); r != 0 {
			return syscall.Errno(r)
		}
	}
	return nil
}

// runCores is the copy that Windows starts as administrator. It changes the list and ends.
func runCores(packed string) error {
	want, err := unpackCores(packed)
	if err != nil {
		return err
	}
	return writeCoresAt(coreDriverRoot, coreDriver, want)
}

func changeCores(want map[string]uint32) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return changeCoresWith(exe, want)
}

func changeCoresWith(exe string, want map[string]uint32) error {
	args := "cores " + packCores(want)
	if len(args) > 12000 {
		return errors.New("that's too many programs to choose cores for")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pRoInit.Call(0)
	var x struct {
		size, mask                     uint32
		owner, verb, file, params, dir uintptr
		show                           int32
		app, ids, class, classKey      uintptr
		hotkey                         uint32
		icon                           uintptr
		process                        syscall.Handle
	}
	x.size, x.mask = uint32(unsafe.Sizeof(x)), 0x40|0x100 // keep the process, and don't return early
	x.verb, x.file, x.params, x.dir = wideText("runas"), wideText(exe), wideText(args), wideText(filepath.Dir(exe))
	if w := dashboardWindows(); len(w) > 0 {
		x.owner = w[0]
	}
	if r, _, err := pShellExecEx.Call(uintptr(unsafe.Pointer(&x))); r == 0 {
		if errors.Is(err, syscall.Errno(1223)) {
			return errors.New("Windows didn't get a yes")
		}
		return fmt.Errorf("Windows couldn't ask for permission: %s", strings.TrimSpace(err.Error()))
	}
	if x.process == 0 {
		return errors.New("Windows didn't say whether it worked")
	}
	defer syscall.CloseHandle(x.process)
	if s, _ := syscall.WaitForSingleObject(x.process, 30000); s != syscall.WAIT_OBJECT_0 {
		return errors.New("it's taking too long")
	}
	var code uint32
	if syscall.GetExitCodeProcess(x.process, &code); code != 0 {
		return errors.New("AMD's driver settings couldn't be changed")
	}
	return nil
}
