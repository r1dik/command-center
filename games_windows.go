package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

// Shops without a list of their own put their games among Windows' installed programs.
var gameMakers = regexp.MustCompile(`(?i)blizzard|battlestate|riot games|ubisoft|electronic arts|^ea |rockstar|bethesda|jagex|runelite|grinding gear|square enix|bandai|capcom|sega|cd projekt|mojang|hoyoverse|cognosphere|kuro|nexon|ncsoft|wargaming|gaijin|cloud imperium|embark|bungie|activision|2k|warner bros|paradox|larian`)

func eachKey(root syscall.Handle, path string, fn func(name string, h syscall.Handle)) {
	h, err := openKey(root, path)
	if err != nil {
		return
	}
	defer syscall.RegCloseKey(h)
	for _, n := range keyNames(h) {
		if k, err := openKey(h, n); err == nil {
			fn(n, k)
			syscall.RegCloseKey(k)
		}
	}
}

func keyText(h syscall.Handle, name string) string {
	kind, b := keyValue(h, name)
	if kind != syscall.REG_SZ || len(b) < 2 {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), len(b)/2)))
}

// gameLists reads what the shops have installed, and the programs Windows remembers as games.
func gameLists() (shops []installed, played []string) {
	cu, lm := syscall.Handle(syscall.HKEY_CURRENT_USER), syscall.Handle(syscall.HKEY_LOCAL_MACHINE)
	if h, err := openKey(cu, `Software\Valve\Steam`); err == nil {
		if p := keyText(h, "SteamPath"); p != "" {
			shops = append(shops, steamGames(filepath.FromSlash(p))...)
		}
		syscall.RegCloseKey(h)
	}
	shops = append(shops, epicGames(filepath.Join(os.Getenv("ProgramData"), `Epic\EpicGamesLauncher\Data\Manifests`))...)
	eachKey(lm, `SOFTWARE\WOW6432Node\GOG.com\Games`, func(_ string, h syscall.Handle) {
		if n, d := keyText(h, "gameName"), keyText(h, "path"); n != "" && d != "" {
			shops = append(shops, installed{n, d, strings.Trim(keyText(h, "exe"), `"`)})
		}
	})
	for l := 'A'; l <= 'Z'; l++ {
		root := string(l) + `:\`
		p, _ := syscall.UTF16PtrFromString(root)
		if t, _, _ := pDriveType.Call(uintptr(unsafe.Pointer(p))); t == 3 {
			shops = append(shops, xboxGames(root+"XboxGames")...)
		}
	}
	for _, at := range []struct {
		root syscall.Handle
		path string
	}{{lm, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`}, {lm, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`}, {cu, `Software\Microsoft\Windows\CurrentVersion\Uninstall`}} {
		eachKey(at.root, at.path, func(id string, h syscall.Handle) {
			n, d := keyText(h, "DisplayName"), strings.Trim(keyText(h, "InstallLocation"), `"`)
			if len(d) > 3 && n != "" && gameMakers.MatchString(keyText(h, "Publisher")) && !strings.HasPrefix(id, "Steam App") && !regexp.MustCompile(`(?i)launcher|battle\.net|connect|ea app|social club|riot client`).MatchString(n) {
				shops = append(shops, installed{Name: n, Dir: d})
			}
		})
	}
	eachKey(cu, `System\GameConfigStore\Children`, func(_ string, h syscall.Handle) {
		if p := keyText(h, "MatchedExeFullPath"); strings.HasSuffix(strings.ToLower(p), ".exe") && isFile(p) {
			played = append(played, p)
		}
	})
	return shops, played
}

var (
	windowPids []uint32
	pidCB      = syscall.NewCallback(func(h, _ uintptr) uintptr {
		if v, _, _ := pIsVisible.Call(h); v != 0 {
			var t [4]uint16
			if n, _, _ := pGetWindowText.Call(h, uintptr(unsafe.Pointer(&t[0])), 4); n > 0 {
				var pid uint32
				pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
				windowPids = append(windowPids, pid)
			}
		}
		return 1
	})
)

// windowPrograms names the programs that have a window open, from Windows' own lists.
func windowPrograms() (out []string) {
	enumLock.Lock()
	windowPids = nil
	pEnumWindows.Call(pidCB, 0)
	pids := windowPids
	enumLock.Unlock()
	names := processMap()
	for _, p := range pids {
		if n := names[p]; n != "" {
			out = append(out, n)
		}
	}
	return out
}
