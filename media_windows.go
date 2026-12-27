package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Now playing comes from Windows itself: the same list the volume flyout shows.
// Spotify, YouTube in a browser and YouTube Music apps all report there.
// Interface numbers and method positions are from the public Windows metadata (Windows.Media.Control).

type guid struct {
	a    uint32
	b, c uint16
	d    [8]byte
}

var (
	iidManagerStatics = guid{0x2050c4ee, 0x11a0, 0x57de, [8]byte{0xae, 0xd7, 0xc9, 0x7c, 0x70, 0x33, 0x82, 0x45}}
	iidAsyncInfo      = guid{0x00000036, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidStream         = guid{0x0000000c, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}

	combase       = syscall.NewLazyDLL("combase.dll")
	shcore        = syscall.NewLazyDLL("shcore.dll")
	pRoInit       = combase.NewProc("RoInitialize")
	pRoFactory    = combase.NewProc("RoGetActivationFactory")
	pNewString    = combase.NewProc("WindowsCreateString")
	pFreeString   = combase.NewProc("WindowsDeleteString")
	pStringBuffer = combase.NewProc("WindowsGetStringRawBuffer")
	pStreamOver   = shcore.NewProc("CreateStreamOverRandomAccessStream")
)

// com is a COM object. Its first word points at its table of methods.
type com struct{ methods *[64]uintptr }

func (o *com) call(method int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(r) < 0 {
		return fmt.Errorf("Windows media error %#x", uint32(r))
	}
	return nil
}

func (o *com) release() {
	if o != nil {
		syscall.SyscallN(o.methods[2], uintptr(unsafe.Pointer(o)))
	}
}

func (o *com) object(method int, args ...uintptr) (*com, error) {
	var out *com
	err := o.call(method, append(args, uintptr(unsafe.Pointer(&out)))...)
	if err == nil && out == nil {
		err = fmt.Errorf("Windows returned nothing")
	}
	return out, err
}

func (o *com) text(method int) string {
	var h uintptr
	if o.call(method, uintptr(unsafe.Pointer(&h))) != nil || h == 0 {
		return ""
	}
	defer pFreeString.Call(h)
	var n uint32
	p, _, _ := pStringBuffer.Call(h, uintptr(unsafe.Pointer(&n)))
	if p == 0 || n == 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(*(**uint16)(unsafe.Pointer(&p)), n))
}

func (o *com) number(method int) int32 {
	var v int32
	o.call(method, uintptr(unsafe.Pointer(&v)))
	return v
}

func (o *com) long(method int) int64 {
	var v int64
	o.call(method, uintptr(unsafe.Pointer(&v)))
	return v
}

// maybe reads a value that a player can leave out.
func (o *com) maybe(method int, read func(*com)) {
	if v, err := o.object(method); err == nil {
		read(v)
		v.release()
	}
}

func (o *com) flag(method int) bool {
	var v byte
	return o.call(method, uintptr(unsafe.Pointer(&v))) == nil && v != 0
}

// wait finishes an asynchronous call and releases it.
func (o *com) wait(out unsafe.Pointer) error {
	defer o.release()
	var info *com
	if err := o.call(0, uintptr(unsafe.Pointer(&iidAsyncInfo)), uintptr(unsafe.Pointer(&info))); err != nil {
		return err
	}
	defer info.release()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		switch info.number(7) {
		case 1:
			return o.call(8, uintptr(out))
		case 0:
			if time.Now().Before(end) {
				continue
			}
			info.call(9) // cancel
			return fmt.Errorf("the player took too long to answer")
		default:
			return fmt.Errorf("the player couldn't answer")
		}
	}
}

func (o *com) waitObject(method int) (*com, error) {
	op, err := o.object(method)
	if err != nil {
		return nil, err
	}
	var out *com
	if err := op.wait(unsafe.Pointer(&out)); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("Windows returned nothing")
	}
	return out, nil
}

func openMedia() (*com, error) {
	pRoInit.Call(1)
	if err := pRoFactory.Find(); err != nil {
		return nil, err
	}
	name, _ := syscall.UTF16FromString("Windows.Media.Control.GlobalSystemMediaTransportControlsSessionManager")
	var h uintptr
	pNewString.Call(uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)-1), uintptr(unsafe.Pointer(&h)))
	defer pFreeString.Call(h)
	var statics *com
	if r, _, _ := pRoFactory.Call(h, uintptr(unsafe.Pointer(&iidManagerStatics)), uintptr(unsafe.Pointer(&statics))); int32(r) < 0 || statics == nil {
		return nil, fmt.Errorf("this Windows doesn't share what's playing (%#x)", uint32(r))
	}
	defer statics.release()
	return statics.waitObject(6)
}

func playbackOf(s *com) (status int32, next, prev bool) {
	info, err := s.object(9)
	if err != nil {
		return 0, false, false
	}
	defer info.release()
	status = info.number(7)
	if c, err := info.object(6); err == nil {
		next, prev = c.flag(12), c.flag(13)
		c.release()
	}
	return
}

// details fills in what only the shown player needs: length, position, shuffle and repeat.
func details(s *com, n, prev *NowPlaying) (start int64) {
	const second = 1e7 // Windows counts in tenths of a microsecond
	if info, err := s.object(9); err == nil {
		if c, err := info.object(6); err == nil {
			n.CanShuffle, n.CanRepeat, n.CanSeek = c.flag(17), c.flag(18), c.flag(20)
			c.release()
		}
		info.maybe(11, func(v *com) { n.Shuffle = v.flag(6) })
		info.maybe(9, func(v *com) { n.Repeat = v.number(6) })
		info.release()
	}
	if t, err := s.object(8); err == nil {
		start = t.long(6)
		n.Length = max(0, float64(t.long(7)-start)/second)
		n.Position = max(0, float64(t.long(10)-start)/second)
		n.PositionAt = positionTime(t.long(11), n.Position, prev, time.Now().UnixMilli())
		t.release()
	}
	return start
}

// obey carries out one button press on a player.
func obey(s *com, o mediaOrder) {
	var op *com
	var err error
	switch o.Do {
	case "toggle":
		op, err = s.object(20)
	case "next":
		op, err = s.object(16)
	case "prev":
		op, err = s.object(17)
	default:
		var n NowPlaying
		start := details(s, &n, nil)
		switch {
		case o.Do == "seek" && n.CanSeek:
			op, err = s.object(24, uintptr(start+int64(o.Seconds*1e7)))
		case o.Do == "shuffle" && n.CanShuffle:
			on := uintptr(1)
			if n.Shuffle {
				on = 0
			}
			op, err = s.object(23, on)
		case o.Do == "repeat" && n.CanRepeat: // off, whole list, this track
			op, err = s.object(21, map[int32]uintptr{0: 2, 2: 1, 1: 0}[n.Repeat])
		}
	}
	if op != nil && err == nil {
		var done byte
		op.wait(unsafe.Pointer(&done))
	}
}

func artOf(props *com) (string, []byte, error) {
	ref, err := props.object(15)
	if err != nil {
		return "", nil, fmt.Errorf("no cover: %w", err)
	}
	defer ref.release()
	ras, err := ref.waitObject(6)
	if err != nil {
		return "", nil, fmt.Errorf("opening the cover: %w", err)
	}
	defer ras.release()
	var st *com
	if r, _, _ := pStreamOver.Call(uintptr(unsafe.Pointer(ras)), uintptr(unsafe.Pointer(&iidStream)), uintptr(unsafe.Pointer(&st))); int32(r) < 0 || st == nil {
		return "", nil, fmt.Errorf("reading the cover: %#x", uint32(r))
	}
	defer st.release()
	var out []byte
	buf := make([]byte, 64<<10)
	for len(out) < 3<<20 {
		var n uint32
		if err = st.call(3, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n))); err != nil || n == 0 {
			break
		}
		out = append(out, buf[:n]...)
	}
	typ := imageType(out)
	if typ == "" {
		return "", nil, fmt.Errorf("the cover isn't a picture (%d bytes, %v)", len(out), err)
	}
	return typ, out, nil
}

// mediaLoop owns every media object, because they must stay on one thread.
func mediaLoop(a *App) {
	runtime.LockOSThread()
	mgr, err := openMedia()
	if err != nil {
		return // older Windows: the bar simply never appears
	}
	pick := mediaPick{}
	artFor := ""
	var prev *NowPlaying
	look := func(order mediaOrder) {
		if order.Do == "use" {
			pick.pinned = order.Player
		}
		list, err := mgr.object(7)
		if err != nil {
			return
		}
		defer list.release()
		var found []mediaSeen
		var sessions []*com
		for i := int32(0); i < min(list.number(7), 16); i++ {
			s, err := list.object(6, uintptr(i))
			if err != nil {
				continue
			}
			sessions = append(sessions, s)
			st, next, prev := playbackOf(s)
			found = append(found, mediaSeen{App: s.text(6), Playing: st == 4, Paused: st == 5, Next: next, Prev: prev})
		}
		defer func() {
			for _, s := range sessions {
				s.release()
			}
		}()
		i := pick.choose(found)
		if i < 0 {
			artFor, prev = "", nil
			a.setMedia(nil, "", nil)
			return
		}
		s := sessions[i]
		if order.Do != "" && order.Do != "use" {
			obey(s, order)
			return // the next look, a moment later, shows the result
		}
		props, err := s.waitObject(7)
		if err != nil {
			return
		}
		defer props.release()
		n := &NowPlaying{App: appName(found[i].App), Title: props.text(6), Artist: props.text(9), Playing: found[i].Playing, Next: found[i].Next, Prev: found[i].Prev, Album: props.text(10), Players: []Player{}}
		details(s, n, prev)
		prev = n
		for j, f := range found {
			if f.Playing || f.Paused {
				name := appName(f.App)
				if name == "" {
					name = "Another app"
				}
				n.Players = append(n.Players, Player{f.App, name, f.Playing, j == i})
			}
		}
		if n.Artist == "" {
			n.Artist = props.text(8)
		}
		if n.Title == "" {
			a.setMedia(nil, "", nil)
			return
		}
		key := strings.Join([]string{found[i].App, n.Title, n.Artist}, "\x00")
		if key == artFor {
			a.setMedia(n, "", nil)
			return
		}
		typ, art, err := artOf(props)
		a.artProblem.Store(fmt.Sprint(err))
		if typ != "" {
			artFor = key // otherwise try again: covers often arrive a little late
		}
		a.setMedia(n, key, &artwork{typ, art})
	}
	for {
		look(mediaOrder{})
		select {
		case <-a.quit:
			return
		case cmd := <-a.mediaCmd:
			look(cmd)
			time.Sleep(250 * time.Millisecond)
		case <-time.After(a.mediaPause()):
		}
	}
}
