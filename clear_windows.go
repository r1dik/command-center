package main

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"syscall"
	"unsafe"
)

var (
	pCPUSets       = kernel32.NewProc("GetSystemCpuSetInformation")
	pGetPreferred  = kernel32.NewProc("GetProcessDefaultCpuSets")
	pSetPreferred  = kernel32.NewProc("SetProcessDefaultCpuSets")
	watchArguments = func(pid string) []string { return []string{"watch", pid} }
)

// parseSets reads GetSystemCpuSetInformation's list: the names of the fast cores, and how much of
// each half is asleep.
func parseSets(b []byte, fast uint64) (sets []uint32, s asleep) {
	var all, down [2]float64
	le := binary.LittleEndian
	for len(b) >= 32 {
		size := int(le.Uint32(b))
		if size < 32 || size > len(b) {
			break
		}
		if core := b[14]; le.Uint32(b[4:]) == 0 && le.Uint16(b[12:]) == 0 && core < 64 {
			h := fast >> core & 1
			if all[h]++; b[19]&1 != 0 {
				down[h]++
			}
			if h == 1 {
				sets = append(sets, le.Uint32(b[8:]))
			}
		}
		b = b[size:]
	}
	if all[0] == 0 || all[1] == 0 {
		return nil, asleep{}
	}
	return sets, asleep{down[0] / all[0], down[1] / all[1]}
}

func readSets(fast uint64) ([]uint32, asleep) {
	b := make([]byte, 64*32+1024)
	var n uint32
	if r, _, _ := pCPUSets.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)), self, 0); r == 0 || int(n) > len(b) {
		return nil, asleep{}
	}
	return parseSets(b[:n], fast)
}

// openMoved opens a program with only the right to say which cores it prefers, and only if it's
// still the same one.
func openMoved(p movedItem) (syscall.Handle, error) {
	h, err := syscall.OpenProcess(0x1000|0x2000, false, p.PID)
	if err != nil {
		return 0, err
	}
	var made, x, y, z syscall.Filetime
	if syscall.GetProcessTimes(h, &made, &x, &y, &z) != nil || uint64(made.HighDateTime)<<32|uint64(made.LowDateTime) != p.Created {
		syscall.CloseHandle(h)
		return 0, errors.New("it has closed")
	}
	return h, nil
}

func preferred(h syscall.Handle) []uint32 {
	var ids [256]uint32
	var n uint32
	if r, _, _ := pGetPreferred.Call(uintptr(h), uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)), uintptr(unsafe.Pointer(&n))); r == 0 || n > uint32(len(ids)) {
		return nil
	}
	return slices.Clone(ids[:n])
}

func preferCores(p movedItem, sets []uint32) error {
	h, err := openMoved(p)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	if len(preferred(h)) > 0 {
		return errors.New("something else chose its cores")
	}
	if r, _, err := pSetPreferred.Call(uintptr(h), uintptr(unsafe.Pointer(&sets[0])), uintptr(len(sets))); r == 0 {
		return err
	}
	return nil
}

func sameSets(a, b []uint32) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// forgetCores takes the preference back, unless something else has changed it since.
func forgetCores(p movedItem, sets []uint32) {
	h, err := openMoved(p)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	if sameSets(preferred(h), sets) {
		pSetPreferred.Call(uintptr(h), 0, 0)
	}
}

// ---- in case of a crash ----

func startWatch() *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	c := exec.Command(exe, watchArguments(strconv.Itoa(os.Getpid()))...)
	hideWindow(c)
	if c.Start() != nil {
		return nil
	}
	return c
}

// runWatch waits for the dashboard to end, and puts things back if it couldn't do that itself.
func runWatch(pid string) error {
	n, err := strconv.ParseUint(pid, 10, 32)
	if err != nil {
		return err
	}
	if h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(n)); err == nil {
		syscall.WaitForSingleObject(h, syscall.INFINITE)
		syscall.CloseHandle(h)
	}
	putBackLeftover()
	return nil
}

// dashboardPrograms are the Edge programs that show this app's window.
func dashboardPrograms() (out []uint32) {
	for _, w := range dashboardWindows() {
		var pid uint32
		if pWindowProcess.Call(w, uintptr(unsafe.Pointer(&pid))); pid != 0 {
			out = append(out, pid)
		}
	}
	return out
}
