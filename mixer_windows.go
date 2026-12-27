package main

import (
	"math"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// The mixer uses the same Windows calls as the built-in volume mixer. It asks the Windows
// sound service, never the programs themselves.

var (
	clsidDevices       = guid{0xbcde0395, 0xe52f, 0x467c, [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	iidDevices         = guid{0xa95664d2, 0x9614, 0x4f35, [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	iidSessionManager2 = guid{0x77aa99a0, 0x1bd6, 0x484f, [8]byte{0x8b, 0xc7, 0x2c, 0x65, 0x4c, 0x9a, 0x9b, 0x6f}}
	iidSessionControl2 = guid{0xbfb7ff88, 0x7239, 0x4fc9, [8]byte{0x8f, 0xa2, 0x07, 0xc9, 0x50, 0xbe, 0x9c, 0x6d}}
	iidSimpleVolume    = guid{0x87ce5498, 0x68d6, 0x44e5, [8]byte{0x92, 0x15, 0x6d, 0xa4, 0x7e, 0xf8, 0x83, 0xd8}}
	iidEndpointVolume  = guid{0x5cdf2c82, 0x841e, 0x4546, [8]byte{0x97, 0x22, 0x0c, 0xf7, 0x40, 0x78, 0x22, 0x9a}}

	pCoCreate = syscall.NewLazyDLL("ole32.dll").NewProc("CoCreateInstance")
)

const inProcess = 1 | 2 | 4 | 16 // any kind of server Windows picks

func openSound() *com {
	pRoInit.Call(1)
	var d *com
	r, _, _ := pCoCreate.Call(uintptr(unsafe.Pointer(&clsidDevices)), 0, inProcess, uintptr(unsafe.Pointer(&iidDevices)), uintptr(unsafe.Pointer(&d)))
	if int32(r) < 0 {
		return nil
	}
	return d
}

func (o *com) as(iid *guid) (*com, error) { return o.object(0, uintptr(unsafe.Pointer(iid))) }

func (o *com) activate(iid *guid) (*com, error) {
	return o.object(3, uintptr(unsafe.Pointer(iid)), inProcess, 0)
}

func (o *com) float(method int) float32 {
	var v float32
	o.call(method, uintptr(unsafe.Pointer(&v)))
	return v
}

func (o *com) yes(method int) bool { return o.number(method) != 0 }

func b2u(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func processMap() map[uint32]string {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(h)
	var e syscall.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	out := map[uint32]string{}
	for err = syscall.Process32First(h, &e); err == nil; err = syscall.Process32Next(h, &e) {
		out[e.ProcessID] = syscall.UTF16ToString(e.ExeFile[:])
	}
	return out
}

// eachStream calls fn for every program's sound stream on every connected output.
func eachStream(devices *com, fn func(exe string, active bool, vol *com)) {
	list, err := devices.object(3, 0, 1) // outputs that are plugged in and on
	if err != nil {
		return
	}
	defer list.release()
	names := processMap()
	for d := int32(0); d < min(list.number(3), 16); d++ {
		func() {
			dev, err := list.object(4, uintptr(d))
			if err != nil {
				return
			}
			defer dev.release()
			mgr, err := dev.activate(&iidSessionManager2)
			if err != nil {
				return
			}
			defer mgr.release()
			all, err := mgr.object(5)
			if err != nil {
				return
			}
			defer all.release()
			for i := int32(0); i < min(all.number(3), 100); i++ {
				func() {
					base, err := all.object(4, uintptr(i))
					if err != nil {
						return
					}
					defer base.release()
					state := base.number(3)
					if state == 2 { // its program has gone
						return
					}
					c, err := base.as(&iidSessionControl2)
					if err != nil {
						return
					}
					defer c.release()
					v, err := base.as(&iidSimpleVolume)
					if err != nil {
						return
					}
					defer v.release()
					exe := ""
					if r, _, _ := syscall.SyscallN(c.methods[15], uintptr(unsafe.Pointer(c))); r != 0 { // not the system sounds
						if exe = names[uint32(c.number(14))]; exe == "" {
							return
						}
					}
					fn(exe, state == 1, v)
				}()
			}
		}()
	}
}

func overall(devices *com) *com {
	dev, err := devices.object(4, 0, 1)
	if err != nil {
		return nil
	}
	defer dev.release()
	v, err := dev.activate(&iidEndpointVolume)
	if err != nil {
		return nil
	}
	return v
}

func readMixer(devices *com, games []Game, muted []string, programs bool) []Channel {
	v := overall(devices)
	if v == nil {
		return []Channel{}
	}
	out := []Channel{{Name: "Overall", Volume: percent(v.float(9)), Muted: v.yes(15), Active: true}}
	v.release()
	if !programs {
		return out
	}
	var seen []soundSeen
	eachStream(devices, func(exe string, active bool, vol *com) {
		seen = append(seen, soundSeen{exe, vol.float(4), vol.yes(6), active})
	})
	seen, mute := keepMuted(seen, muted)
	yes := true
	for _, id := range mute {
		setSound(devices, mixerOrder{ID: id, Muted: &yes})
	}
	return append(out, channels(seen, games)...)
}

func setSound(devices *com, o mixerOrder) {
	level := uintptr(0)
	if o.Volume != nil {
		level = uintptr(math.Float32bits(float32(*o.Volume) / 100))
	}
	if o.ID == "" {
		if v := overall(devices); v != nil {
			if o.Volume != nil {
				v.call(7, level, 0)
			} else {
				v.call(14, b2u(*o.Muted), 0)
			}
			v.release()
		}
		return
	}
	eachStream(devices, func(exe string, _ bool, vol *com) {
		if soundID(exe) != o.ID {
			return
		}
		if o.Volume != nil {
			vol.call(3, level, 0)
		} else {
			vol.call(5, b2u(*o.Muted), 0)
		}
	})
}

// mixerLoop owns the sound objects, on one thread, and only looks while there is a
// mixer panel or something to keep muted.
func mixerLoop(a *App) {
	runtime.LockOSThread()
	devices := openSound()
	if devices == nil {
		return
	}
	programs, tried := true, false
	heard := map[string]time.Time{}
	for {
		pause := 5 * time.Second
		if cfg := a.config(); a.hasPanel("mixer") || len(cfg.AlwaysMuted) > 0 {
			done := func() {}
			if !tried {
				tried = true
				programs, done = firstTry("mixer-first-run")
			}
			list := readMixer(devices, cfg.Games, cfg.AlwaysMuted, programs)
			markRecent(list, heard, time.Now())
			a.setMixer(list)
			done()
			pause = a.mediaPause()
		}
		select {
		case <-a.quit:
			return
		case o := <-a.mixerCmd:
			setSound(devices, o)
			heard[o.ID] = time.Now()
			for more := true; more; { // while a slider is dragged, only follow it
				select {
				case o := <-a.mixerCmd:
					setSound(devices, o)
					heard[o.ID] = time.Now()
				case <-time.After(120 * time.Millisecond):
					more = false
				}
			}
		case <-a.mixerWake:
		case <-time.After(pause):
		}
	}
}
