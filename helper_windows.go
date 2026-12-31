package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// ---- Starting by itself ----

const (
	helperTask  = "Command Center server helper"
	helperValue = "CommandCenterHelper" // under runKey, only where Task Scheduler refuses
)

func bootTime() time.Time {
	ms, _, _ := kernel32.NewProc("GetTickCount64").Call()
	return time.Now().Add(-time.Duration(ms) * time.Millisecond)
}

// startedAtSignIn tells a shortcut in the Startup folder from one the user opened just now.
// Windows gives a program the path of the shortcut it was opened with as its title.
func startedAtSignIn() bool {
	var si syscall.StartupInfo
	syscall.GetStartupInfo(&si)
	from, _ := os.Executable()
	if si.Flags&0x800 != 0 && si.Title != nil {
		from = syscall.UTF16ToString(unsafe.Slice(si.Title, textLength(si.Title)))
	}
	return strings.HasSuffix(strings.ToLower(filepath.Dir(from)), `\start menu\programs\startup`)
}

func schtasks(args ...string) (string, error) {
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe"), args...)
	hideWindow(c)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		if s := strings.TrimSpace(errb.String()); s != "" {
			err = errors.New(s)
		}
		return "", err
	}
	return out.String(), nil
}

func escaped(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// helperTaskXML starts the helper when this user signs in and once a minute if it isn't running, in
// the user's own session and without administrator rights.
//
// The mark says which program the task starts. Reading the path back wouldn't do: schtasks prints
// letters outside Windows' old character set as question marks.
func helperTaskXML(exe, sid string) string {
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
<RegistrationInfo><Description>Keeps the Command Center server helper running. Open ServerHelper.exe to stop or remove it. [` + taskMark(exe) + `]</Description></RegistrationInfo>
<Triggers>
<LogonTrigger><Enabled>true</Enabled><UserId>` + sid + `</UserId></LogonTrigger>
<TimeTrigger><Repetition><Interval>PT1M</Interval><StopAtDurationEnd>false</StopAtDurationEnd></Repetition><StartBoundary>2026-01-01T00:00:00</StartBoundary><Enabled>true</Enabled></TimeTrigger>
</Triggers>
<Principals><Principal id="Author"><UserId>` + sid + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
<Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>true</StartWhenAvailable><AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>false</Hidden><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><Priority>5</Priority></Settings>
<Actions Context="Author"><Exec><Command>` + escaped(`"`+exe+`"`) + `</Command><Arguments>helper-run</Arguments><WorkingDirectory>` + escaped(filepath.Dir(exe)) + `</WorkingDirectory></Exec></Actions>
</Task>`
}

func taskMark(exe string) string {
	sum := sha256.Sum256([]byte("1 " + strings.ToLower(exe))) // count up when the task itself changes
	return hex.EncodeToString(sum[:8])
}

func taskStarts(exe string) bool {
	s, err := schtasks("/query", "/tn", helperTask, "/xml")
	return err == nil && strings.Contains(s, taskMark(exe)) && !strings.Contains(s, "<Enabled>false</Enabled>")
}

func keepHelper(exe string) error {
	if taskStarts(exe) {
		return nil
	}
	err := func() error {
		u, err := user.Current()
		if err != nil {
			return err
		}
		f, err := os.CreateTemp("", "helper-task-*.xml")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		b := []byte{0xff, 0xfe}
		for _, c := range utf16.Encode([]rune(helperTaskXML(exe, u.Uid))) {
			b = append(b, byte(c), byte(c>>8))
		}
		_, err = f.Write(b)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		_, err = schtasks("/create", "/tn", helperTask, "/xml", f.Name(), "/f")
		return err
	}()
	if err == nil {
		reg("delete", runKey, "/v", helperValue, "/f")
		return nil
	}
	if e := reg("add", runKey, "/v", helperValue, "/t", "REG_SZ", "/d", `"`+exe+`" helper-run`, "/f"); e != nil {
		return errors.Join(err, e)
	}
	return nil
}

func helperKept(exe string) string {
	if taskStarts(exe) {
		return "task"
	}
	if reg("query", runKey, "/v", helperValue) == nil {
		return "signin"
	}
	return "no"
}

func forgetHelper() error {
	reg("delete", runKey, "/v", helperValue, "/f")
	if _, err := schtasks("/query", "/tn", helperTask); err != nil {
		return nil
	}
	_, err := schtasks("/delete", "/tn", helperTask, "/f")
	return err
}

func startHelper(exe string) {
	if taskStarts(exe) {
		if _, err := schtasks("/run", "/tn", helperTask); err == nil {
			return
		}
	}
	launch(exe, []string{"helper-run"})
}

// endHelper ends the copy that holds the helper's port, after askHelper made sure it's ours.
func endHelper(port int) error {
	for _, pid := range listeners(port) {
		p := programPath(pid)
		if int(pid) == os.Getpid() || !strings.Contains(strings.ToLower(filepath.Base(p)), "helper") {
			continue
		}
		h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE|syscall.SYNCHRONIZE, false, pid)
		if err == nil {
			err = syscall.TerminateProcess(h, 0)
			syscall.WaitForSingleObject(h, 5000)
			syscall.CloseHandle(h)
		}
		if err != nil {
			return errors.New("An older server helper is still open and Windows didn't let me close it. Close its window, then open ServerHelper.exe again.")
		}
		note("Stopped, to make way for version %s", version)
	}
	return nil
}

// restartHelper hands over to the updated program and ends this one.
func restartHelper() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	hideTray()
	if launch(exe, []string{"helper"}) == nil {
		os.Exit(0)
	}
}

// ---- Its page ----

// The titles helper.js gives the page: at work, and once its helper has gone.
const (
	helperTitle  = "Server helper"
	helperClosed = "Server helper, closed"
)

func helperPage(title string) uintptr {
	h, _, _ := user32.NewProc("FindWindowW").Call(wideText("Chrome_WidgetWin_1"), wideText(title))
	return h
}

func showHelperPage(u string) error {
	if h := helperPage(helperTitle); h != 0 {
		if v, _, _ := pIsIconic.Call(h); v != 0 {
			pShowWindow.Call(h, 9)
		}
		pForeground.Call(h)
		return nil
	}
	edge := findEdge()
	if edge == "" {
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
	args := []string{"--app=" + u, "--user-data-dir=" + helperWindowDir(), "--window-size=620,860", "--no-first-run",
		"--no-default-browser-check", "--disable-extensions", "--disable-sync", "--disable-background-networking", "--disable-background-mode", "--disable-features=msEdgeStartupBoost"}
	for range 2 { // a copy of Edge that was just closing can swallow the first try
		if err := exec.Command(edge, args...).Start(); err != nil {
			return err
		}
		for range 32 {
			time.Sleep(250 * time.Millisecond)
			if helperPage(helperTitle) != 0 {
				if h := helperPage(helperClosed); h != 0 { // left over from a copy that has ended
					pPostMessage.Call(h, 0x10, 0, 0)
				}
				return nil
			}
		}
	}
	return nil
}

// closeHelperPage closes the page and the copy of Edge that has nothing else to show.
func closeHelperPage() {
	for _, title := range []string{helperTitle, helperClosed} {
		h := helperPage(title)
		if h == 0 {
			continue
		}
		var pid uint32
		pWindowProcess.Call(h, uintptr(unsafe.Pointer(&pid)))
		p, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE|syscall.SYNCHRONIZE, false, pid)
		pPostMessage.Call(h, 0x10, 0, 0)
		if err != nil {
			continue
		}
		if r, _ := syscall.WaitForSingleObject(p, 3000); r != 0 && strings.EqualFold(filepath.Base(programPath(pid)), "msedge.exe") {
			syscall.TerminateProcess(p, 0)
		}
		syscall.CloseHandle(p)
	}
}

// ---- The icon by the clock ----

type notifyIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	item                guid
	balloonIcon         uintptr
}

type windowClass struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
	iconSm                             uintptr
}

type winMsg struct {
	window  uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	_       uint32
}

const (
	trayMessage = 0x8001
	menuOpen    = 1
	menuStop    = 2
)

var (
	pNotifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	pExtractIcon   = shell32.NewProc("ExtractIconExW")
	pDefWindowProc = user32.NewProc("DefWindowProcW")

	trayLock sync.Mutex
	tray     *notifyIcon
)

// hideTray takes the icon away, so none is left behind by a copy that has ended.
func hideTray() {
	trayLock.Lock()
	defer trayLock.Unlock()
	if tray != nil {
		pNotifyIcon.Call(2, uintptr(unsafe.Pointer(tray)))
		tray = nil
	}
}

func showTray(h *helper) {
	runtime.LockOSThread()
	// Explorer says so when its taskbar starts, which can be after the helper has, or starts again.
	created, _, _ := user32.NewProc("RegisterWindowMessageW").Call(wideText("TaskbarCreated"))
	var icon notifyIcon
	add := func(hello bool) {
		trayLock.Lock()
		defer trayLock.Unlock()
		n := icon
		pNotifyIcon.Call(0, uintptr(unsafe.Pointer(&n)))
		tray = &n
		if hello {
			b := n
			b.flags = 0x10 // a message
			copy(b.infoTitle[:], utf16.Encode([]rune("The server helper runs by itself now")))
			copy(b.info[:], utf16.Encode([]rune("It has no window to keep open, and it starts when you sign in. Press its icon here for the address, the key and the AMP login.")))
			b.infoFlags = 1
			if r, _, _ := pNotifyIcon.Call(1, uintptr(unsafe.Pointer(&b))); r != 0 {
				go h.change(func(c *agentConfig) { c.Told = true })
			}
		}
	}
	open := func() {
		if u, err := h.openPage(); err == nil {
			showHelperPage(u)
		}
	}
	stop := func() {
		t, m := wideText("Server helper"), wideText("Stop the server helper?\n\nCommand Center can't see this server until you open ServerHelper.exe again.")
		if r, _, _ := pMessageBox.Call(0, m, t, 0x4|0x20|0x10000|0x40000); r == 6 {
			if err := h.stopForNow(); err != nil {
				alert(err.Error())
			}
		}
	}
	proc := syscall.NewCallback(func(w uintptr, msg uint32, wp, lp uintptr) uintptr {
		switch {
		case msg == trayMessage:
			switch uint32(lp) {
			case 0x202, 0x405: // the icon or its message pressed
				go open()
			case 0x205:
				switch trayMenu(w) {
				case menuOpen:
					go open()
				case menuStop:
					go stop()
				}
			}
			return 0
		case uintptr(msg) == created:
			add(false)
			return 0
		case msg == 0x16 && wp != 0: // signing out, or Windows is shutting down
			note("Stopped with Windows, or because you signed out")
			return 0
		}
		r, _, _ := pDefWindowProc.Call(w, uintptr(msg), wp, lp)
		return r
	})
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	name, _ := syscall.UTF16PtrFromString("CommandCenterHelper")
	class := windowClass{proc: proc, instance: instance, name: name}
	class.size = uint32(unsafe.Sizeof(class))
	user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	w, _, err := user32.NewProc("CreateWindowExW").Call(0, wideText("CommandCenterHelper"), wideText("Command Center helper"), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if w == 0 {
		note("No icon by the clock: %v", err)
		return
	}
	icon = notifyIcon{window: w, id: 1, flags: 1 | 2 | 4, callback: trayMessage}
	icon.size = uint32(unsafe.Sizeof(icon))
	pExtractIcon.Call(wideText(h.exe), 0, 0, uintptr(unsafe.Pointer(&icon.icon)), 1)
	copy(icon.tip[:], utf16.Encode([]rune("Command Center server helper")))
	add(!h.config().Told)
	var m winMsg
	for {
		r, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
}

func trayMenu(w uintptr) int {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	defer user32.NewProc("DestroyMenu").Call(menu)
	item := user32.NewProc("AppendMenuW")
	item.Call(menu, 0, menuOpen, wideText("Address, key and AMP login"))
	item.Call(menu, 0, menuStop, wideText("Stop"))
	user32.NewProc("SetMenuDefaultItem").Call(menu, menuOpen, 0)
	var p struct{ x, y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	pForeground.Call(w) // or the menu stays when the user presses elsewhere
	r, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100|0x80|0x20, uintptr(p.x), uintptr(p.y), 0, w, 0)
	return int(r)
}
