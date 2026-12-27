package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	mscms           = syscall.NewLazyDLL("mscms.dll")
	pAddProfile     = mscms.NewProc("ColorProfileAddDisplayAssociation")
	pDefaultProfile = mscms.NewProc("ColorProfileSetDisplayDefaultAssociation")
	pReadProfile    = mscms.NewProc("ColorProfileGetDisplayDefault")
	pProfileScope   = mscms.NewProc("ColorProfileGetDisplayUserScope")
	pOwnProfiles    = mscms.NewProc("WcsSetUsePerUserProfiles")
	pOldAddProfile  = mscms.NewProc("WcsAssociateColorProfileWithDevice")
	pOldSetProfile  = mscms.NewProc("WcsSetDefaultColorProfile")
	pOldReadProfile = mscms.NewProc("WcsGetDefaultColorProfile")
	pDisplaySizes   = user32.NewProc("GetDisplayConfigBufferSizes")
	pDisplayPaths   = user32.NewProc("QueryDisplayConfig")
	pDisplayInfo    = user32.NewProc("DisplayConfigGetDeviceInfo")
	pMonitorAt      = user32.NewProc("MonitorFromPoint")
	pCreateScreenDC = gdi32.NewProc("CreateDCW")
	pSetRamp        = gdi32.NewProc("SetDeviceGammaRamp")
	pGetRamp        = gdi32.NewProc("GetDeviceGammaRamp")
)

const (
	forUser      = 1
	classMonitor = 0x6d6e7472
	normalColor  = 7 // the profile for a screen's ordinary mode, and 8 for HDR
)

func profileDir() string {
	return filepath.Join(os.Getenv("SystemRoot"), `System32\spool\drivers\color`)
}

// colorProfiles lists everything installed that isn't clearly for a printer or scanner. Some
// profiles aren't marked as a screen's, or have no name inside, and Windows takes them anyway.
func colorProfiles() []colorProfile {
	out := []colorProfile{}
	es, _ := os.ReadDir(profileDir())
	for _, e := range es {
		if e.IsDir() || !profileName.MatchString(e.Name()) {
			continue
		}
		p := colorProfile{File: e.Name()}
		if st, err := os.Stat(filepath.Join(profileDir(), e.Name())); err == nil && st.Size() < 20<<20 {
			b, _ := os.ReadFile(filepath.Join(profileDir(), e.Name()))
			if len(b) >= 132 {
				if kind := string(b[12:16]); kind == "prtr" || kind == "scnr" {
					continue
				}
				p.Name = iccName(b)
			}
		}
		out = append(out, p)
	}
	return sortProfiles(out)
}

func mainDevice() string {
	h, _, _ := pMonitorAt.Call(0, 1)
	var info struct {
		size          uint32
		monitor, work rect
		flags         uint32
		device        [32]uint16
	}
	info.size = uint32(unsafe.Sizeof(info))
	pMonitorInfo.Call(h, uintptr(unsafe.Pointer(&info)))
	return syscall.UTF16ToString(info.device[:])
}

func colorScreens() []colorScreen {
	out := []colorScreen{}
	var np, nm uint32
	if r, _, _ := pDisplaySizes.Call(2, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&nm))); r != 0 || np == 0 {
		return out
	}
	paths, modes := make([]byte, np*72), make([]byte, max(nm, 1)*64)
	if r, _, _ := pDisplayPaths.Call(2, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&paths[0])), uintptr(unsafe.Pointer(&nm)), uintptr(unsafe.Pointer(&modes[0])), 0); r != 0 {
		return out
	}
	le := binary.LittleEndian
	ask := func(kind uint32, size int, adapter []byte, id uint32) []byte {
		b := make([]byte, size)
		le.PutUint32(b, kind)
		le.PutUint32(b[4:], uint32(size))
		copy(b[8:16], adapter)
		le.PutUint32(b[16:], id)
		if r, _, _ := pDisplayInfo.Call(uintptr(unsafe.Pointer(&b[0]))); r != 0 {
			return nil
		}
		return b
	}
	wide := func(b []byte) string {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = le.Uint16(b[i*2:])
		}
		return syscall.UTF16ToString(u)
	}
	first := mainDevice()
	for i := range int(np) {
		p := paths[i*72:]
		s := colorScreen{adapter: le.Uint64(p), source: le.Uint32(p[8:])}
		if b := ask(1, 84, p[:8], s.source); b != nil {
			s.device = wide(b[20:84])
		}
		target := le.Uint32(p[28:])
		if b := ask(2, 420, p[20:28], target); b != nil {
			s.Name, s.ID = wide(b[36:164]), wide(b[164:420])
		}
		if b := ask(9, 32, p[20:28], target); b != nil {
			s.hdr = le.Uint32(b[20:])&2 != 0
		}
		if s.ID == "" {
			s.ID = s.device
		}
		if s.Name == "" {
			s.Name = strings.TrimPrefix(s.device, `\\.\`)
		}
		s.Main = s.device == first
		out = append(out, s)
	}
	return out
}

func findScreen(id string) (colorScreen, error) {
	for _, s := range colorScreens() {
		if s.ID == id || id == "" && s.Main {
			return s, nil
		}
	}
	return colorScreen{}, errors.New("that screen isn't connected")
}

// deviceKey is what the older calls know a screen by.
func deviceKey(device string) string {
	var dev struct {
		size       uint32
		name       [32]uint16
		text       [128]uint16
		flags      uint32
		id, regkey [128]uint16
	}
	dev.size = uint32(unsafe.Sizeof(dev))
	pDisplayDevices.Call(wideText(device), 0, uintptr(unsafe.Pointer(&dev)), 0)
	return syscall.UTF16ToString(dev.regkey[:])
}

// wideText keeps each text it hands to Windows, so it can't be cleaned up during the call. Only a
// few different ones are ever used.
var wideTexts sync.Map

func wideText(s string) uintptr {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p = new(uint16)
	}
	kept, _ := wideTexts.LoadOrStore(s, p)
	return uintptr(unsafe.Pointer(kept.(*uint16)))
}

func readProfile(s colorScreen) string {
	kind := uintptr(normalColor)
	if s.hdr {
		kind++
	}
	if pReadProfile.Find() == nil {
		scope := uint32(forUser)
		if pProfileScope.Find() == nil {
			pProfileScope.Call(uintptr(s.adapter), uintptr(s.source), uintptr(unsafe.Pointer(&scope)))
		}
		var p *[260]uint16
		if r, _, _ := pReadProfile.Call(uintptr(scope), uintptr(s.adapter), uintptr(s.source), 0, kind, uintptr(unsafe.Pointer(&p))); r == 0 && p != nil {
			defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(p)))
			var out []uint16
			for i := 0; i < 260 && p[i] != 0; i++ {
				out = append(out, p[i])
			}
			return syscall.UTF16ToString(out)
		}
	}
	var buf [260]uint16
	pOldReadProfile.Call(forUser, wideText(deviceKey(s.device)), 0, 0, 1, unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&buf[0])))
	return syscall.UTF16ToString(buf[:])
}

func currentProfile(screen string) string {
	s, err := findScreen(screen)
	if err != nil {
		return ""
	}
	return readProfile(s)
}

// applyProfile makes an installed profile the screen's default, then sees to it that the
// profile's brightness curves are loaded. note tells how it went.
func applyProfile(screen, file string) (note string, err error) {
	s, err := findScreen(screen)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(profileDir(), file))
	if err != nil {
		return "", errors.New("it isn't installed")
	}
	before := readProfile(s)
	key := deviceKey(s.device)
	pOwnProfiles.Call(wideText(key), classMonitor, 1)
	did := []string{}
	if pAddProfile.Find() == nil {
		hdr, kind := uintptr(0), uintptr(normalColor)
		if s.hdr {
			hdr, kind = 1, kind+1
		}
		r, _, _ := pAddProfile.Call(forUser, wideText(file), uintptr(s.adapter), uintptr(s.source), 1, hdr)
		r2, _, _ := pDefaultProfile.Call(forUser, wideText(file), 0, kind, uintptr(s.adapter), uintptr(s.source))
		did = append(did, fmt.Sprintf("new way %x %x", uint32(r), uint32(r2)))
	}
	if !strings.EqualFold(readProfile(s), file) && !s.hdr {
		r, _, e := pOldAddProfile.Call(forUser, wideText(file), wideText(key))
		r2, _, e2 := pOldSetProfile.Call(forUser, wideText(key), 0, 0, 1, wideText(file))
		did = append(did, fmt.Sprintf("old way %d %v, %d %v", r, e, r2, e2))
	}
	now := readProfile(s)
	did = append(did, "profile was "+before+", now "+now)
	if s.hdr {
		did = append(did, "HDR is on")
	}
	if strings.EqualFold(now, file) {
		did = append(did, loadRamp(s, b, before))
	}
	note = s.Name + ": " + strings.Join(did, "; ")
	if !strings.EqualFold(now, file) {
		return note, errors.New("Windows kept the old profile")
	}
	return note, nil
}

func loadRamp(s colorScreen, b []byte, before string) string {
	time.Sleep(1200 * time.Millisecond) // Windows may do it by itself
	dc, _, _ := pCreateScreenDC.Call(wideText(s.device), wideText(s.device), 0, 0)
	if dc == 0 {
		return "curves: no access to the screen"
	}
	defer pDeleteDC.Call(dc)
	want, has := iccRamp(b)
	var now gammaRamp
	if r, _, _ := pGetRamp.Call(dc, uintptr(unsafe.Pointer(&now))); r == 0 {
		return "curves: the screen has none"
	}
	if !has {
		old, err := os.ReadFile(filepath.Join(profileDir(), filepath.Base(before)))
		was, had := iccRamp(old)
		if err != nil || !had || !sameRamp(now, was) {
			return "curves: none in this profile"
		}
		want = plainRamp()
	}
	if sameRamp(now, want) {
		return "curves: loaded by Windows"
	}
	pSetRamp.Call(dc, uintptr(unsafe.Pointer(&want)))
	pGetRamp.Call(dc, uintptr(unsafe.Pointer(&now)))
	if sameRamp(now, want) {
		return "curves: loaded"
	}
	return "curves: Windows refused them"
}
