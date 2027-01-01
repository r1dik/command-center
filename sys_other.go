//go:build !windows

package main

import (
	"errors"
	"fmt"
	"image"
	"net/netip"
	"os/exec"
	"regexp"
	"time"
)

// Only used for development and tests off Windows.
type source struct{}

func newSource() *source                              { return &source{} }
func (*source) read(m map[string]float64) string      { m["cpu.usage"], m["ram.pct"] = 10, 40; return "" }
func (*source) bound(*App, map[string]float64) *Bound { return nil }

var fullWindows = func() []uint32 { return nil }

var fullscreenApp = func() bool { return false }

func beQuiet(bool)                   {}
func openWindow(string, bool) error  { return errors.New("windows only") }
func alert(msg string)               { fmt.Println(msg) }
func hideWindow(*exec.Cmd)           {}
func startsWithWindows() bool        { return false }
func setStartWithWindows(bool) error { return errors.New("windows only") }

func processNames() []string        { return nil }
func processMap() map[uint32]string { return nil }

func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }

func closeWindows() bool { return true }
func showWindow() bool   { return false }
func mediaLoop(*App)     {}

func mixerLoop(*App) {}

func wallpaperEngineConfig() (string, []string)  { return "", nil }
func thisScreen() screen                         { return screen{} }
func photographWallpaper() (*image.RGBA, string) { return nil, "windows only" }

func listeningApp(int) string                    { return "" }
func launch(path string, options []string) error { return exec.Command(path, options...).Start() }

func openPage(string) error            { return errors.New("windows only") }
func findSniffer() string              { return "" }
func openSniffer(string, string) error { return errors.New("windows only") }

func colorProfiles() []colorProfile            { return nil }
func colorScreens() []colorScreen              { return nil }
func currentProfile(string) string             { return "" }
func applyProfile(_, _ string) (string, error) { return "", errors.New("windows only") }

func fastCores() uint64                   { return 0 }
func readCores() coreList                 { return coreList{} }
func changeCores(map[string]uint32) error { return errors.New("windows only") }
func gameLists() ([]installed, []string)  { return nil, nil }
func windowPrograms() []string            { return nil }
func runCores(string) error               { return errors.New("windows only") }

func readSetup() setupFacts        { return setupFacts{gameMode: true} }
func openWindowsPage(string) error { return errors.New("windows only") }

func listRunning() []running                { return nil }
func foreground() (target, bool)            { return target{}, false }
func readSets(uint64) ([]uint32, asleep)    { return nil, asleep{} }
func preferCores(movedItem, []uint32) error { return errors.New("windows only") }
func forgetCores(movedItem, []uint32)       {}
func startWatch() *exec.Cmd                 { return nil }
func runWatch(string) error                 { return errors.New("windows only") }
func dashboardPrograms() []uint32           { return nil }

func bootTime() time.Time           { return time.Time{} }
func startedAtSignIn() bool         { return false }
func keepHelper(string) error       { return errors.New("windows only") }
func forgetHelper() error           { return nil }
func helperKept(string) string      { return "task" }
func startHelper(exe string)        { exec.Command(exe, "helper-run").Start() }
func endHelper(int) error           { return errors.New("windows only") }
func restartHelper()                {}
func showTray(*helper)              {}
func hideTray()                     {}
func closeHelperPage()              {}
func showHelperPage(u string) error { fmt.Println(u); return nil }

func ownPID() uint32                    { return 0 }
func askToClose([]running) (int, error) { return 0, errors.New("windows only") }
func endPrograms([]running) error       { return errors.New("windows only") }

func programPath(uint32) string                       { return "" }
func playerAtSignIn() string                          { return "" }
func bringForward(*regexp.Regexp, time.Duration) bool { return false }

func pingOnce(netip.Addr, int, time.Duration) echo { return echo{} }
func defaultRoute() (netip.Addr, bool)             { return netip.Addr{}, false }
