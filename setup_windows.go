package main

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

var (
	powrprof         = syscall.NewLazyDLL("powrprof.dll")
	pActivePlan      = powrprof.NewProc("PowerGetActiveScheme")
	pPlanValue       = powrprof.NewProc("PowerReadACValueIndex")
	pPlanName        = powrprof.NewProc("PowerReadFriendlyName")
	pFirmwareTable   = kernel32.NewProc("GetSystemFirmwareTable")
	pPackages        = kernel32.NewProc("GetPackagesByPackageFamily")
	pDisplaySettings = user32.NewProc("EnumDisplaySettingsExW")
)

var (
	planBase        = guid{0xfea3413e, 0x7e05, 0x4911, [8]byte{0x9a, 0x71, 0x70, 0x03, 0x31, 0xf1, 0xc2, 0x94}}
	planPersonality = guid{0x245d8541, 0x3943, 0x4422, [8]byte{0xb0, 0x25, 0x13, 0xa7, 0x84, 0xf6, 0x79, 0xb7}}
	amdChipset      = regexp.MustCompile(`(?i)^AMD[ _]Chipset[ _](Software|Drivers?)$`)
)

func readSetup() setupFacts {
	f := setupFacts{memory: parseMemory(firmwareTable()), screens: screenRates(), plan: activePlan(), halves: fastCores() != 0, gameMode: true, gameBar: hasPackage("Microsoft.XboxGamingOverlay_8wekyb3d8bbwe")}
	if h, err := openKey(syscall.Handle(syscall.HKEY_CURRENT_USER), `Software\Microsoft\GameBar`); err == nil {
		if kind, b := keyValue(h, "AutoGameModeEnabled"); kind == syscall.REG_DWORD && len(b) == 4 { // without it, it's on
			f.gameMode = binary.LittleEndian.Uint32(b) != 0
		}
		syscall.RegCloseKey(h)
	}
	if f.halves {
		f.cacheDriver = readCores().Driver
		f.chipset = chipsetVersion()
	}
	return f
}

func chipsetVersion() (best string) {
	for _, p := range []string{`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`} {
		eachKey(syscall.Handle(syscall.HKEY_LOCAL_MACHINE), p, func(_ string, h syscall.Handle) {
			if v := keyText(h, "DisplayVersion"); amdChipset.MatchString(keyText(h, "DisplayName")) && v != "" && (best == "" || olderVersion(best, v)) {
				best = v
			}
		})
	}
	return best
}

// ---- memory, from the table the BIOS fills in ----

func firmwareTable() []byte {
	const rsmb = 0x52534d42
	n, _, _ := pFirmwareTable.Call(rsmb, 0, 0, 0)
	if n < 8 || n > 16<<20 {
		return nil
	}
	b := make([]byte, n)
	got, _, _ := pFirmwareTable.Call(rsmb, 0, uintptr(unsafe.Pointer(&b[0])), n)
	if got < 8 || got > n {
		return nil
	}
	return b[8:got] // after Windows' own header
}

// ---- screens ----

func screenRates() []screenRate {
	out := []screenRate{}
	for _, s := range colorScreens() {
		if s.device == "" {
			continue
		}
		read := func(i uint32) (w, h, hz int, ok bool) {
			var m [220]byte
			binary.LittleEndian.PutUint16(m[68:], uint16(len(m)))
			r, _, _ := pDisplaySettings.Call(wideText(s.device), uintptr(i), uintptr(unsafe.Pointer(&m[0])), 0)
			le := binary.LittleEndian
			return int(le.Uint32(m[172:])), int(le.Uint32(m[176:])), int(le.Uint32(m[184:])), r != 0
		}
		w, h, now, ok := read(^uint32(0)) // what it uses now
		if !ok {
			continue
		}
		best := now
		for i := uint32(0); i < 5000; i++ {
			mw, mh, hz, ok := read(i)
			if !ok {
				break
			}
			if mw == w && mh == h || mw == h && mh == w { // turned on its side
				best = max(best, hz)
			}
		}
		out = append(out, screenRate{s.ID, s.Name, w, h, now, best})
	}
	return out
}

// ---- power plan ----

func activePlan() (p powerPlan) {
	var id *guid
	if r, _, _ := pActivePlan.Call(0, uintptr(unsafe.Pointer(&id))); r != 0 || id == nil {
		return p
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(id)))
	var kind uint32 // every plan says what sort it is, also ones that were copied or renamed
	if r, _, _ := pPlanValue.Call(0, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&planBase)), uintptr(unsafe.Pointer(&planPersonality)), uintptr(unsafe.Pointer(&kind))); r == 0 && kind < 3 {
		p.kind = []string{"saver", "high", "balanced"}[kind]
	}
	var name [256]uint16
	n := uint32(unsafe.Sizeof(name))
	if r, _, _ := pPlanName.Call(0, uintptr(unsafe.Pointer(id)), 0, 0, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		p.name = strings.TrimSpace(syscall.UTF16ToString(name[:]))
	}
	return p
}

func hasPackage(family string) string {
	if pPackages.Find() != nil {
		return ""
	}
	var count, size uint32
	r, _, _ := pPackages.Call(wideText(family), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&size)), 0)
	switch {
	case count > 0:
		return "yes"
	case uint32(r) == 0:
		return "no"
	}
	return ""
}

// openWindowsPage goes through Windows' own shell, so nothing it opens takes over this app's cores
// or its low priority.
func openWindowsPage(page string) error {
	dir := os.Getenv("SystemRoot")
	c := exec.Command(filepath.Join(dir, "explorer.exe"), page)
	if page == "power" {
		c = exec.Command(filepath.Join(dir, "System32", "control.exe"), "/name", "Microsoft.PowerOptions")
	}
	if c.Start() != nil {
		return errors.New("Windows couldn't open that page")
	}
	go c.Wait()
	return nil
}
