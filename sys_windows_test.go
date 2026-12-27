package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func cache(level byte, size uint32, mask uint64) []byte {
	b := make([]byte, 56)
	binary.LittleEndian.PutUint32(b, 2)
	binary.LittleEndian.PutUint32(b[4:], 56)
	b[8] = level
	binary.LittleEndian.PutUint32(b[12:], size)
	binary.LittleEndian.PutUint64(b[40:], mask)
	return b
}

func TestMask(t *testing.T) {
	x3d := append(append(cache(3, 96<<20, 0xffff), cache(2, 1<<20, 3)...), cache(3, 32<<20, 0xffff0000)...)
	if m := offVCacheMask(x3d); m != 0xffff0000 {
		t.Errorf("7950X3D: %x", m)
	}
	if m := offVCacheMask(append(cache(3, 32<<20, 0xff), cache(3, 32<<20, 0xff00)...)); m != 0 {
		t.Errorf("same caches: %x", m)
	}
	if m, ok := pickMonitor([]rect{{0, 0, 2560, 1440}, {2560, 0, 6400, 2160}, {-3440, 0, 0, 1440}}); !ok || m.L != -3440 {
		t.Error(m, ok)
	}
	if _, ok := pickMonitor([]rect{{0, 0, 2560, 1440}}); ok {
		t.Error("picked a normal screen")
	}
}

func TestRead(t *testing.T) {
	s := newSource()
	m := map[string]float64{}
	s.read(m)
	t.Log(m, fullscreenApp())
	if m["ram.pct"] <= 0 || m["ram.pct"] > 100 || m["ram.total_gb"] < 1 {
		t.Error("memory", m)
	}
	if len(m) < 4 {
		t.Error("no drives", m)
	}
	beQuiet(true)
}

func TestProtect(t *testing.T) {
	a, err := protect([]byte("hunter2"))
	if err != nil || string(a) == "hunter2" {
		t.Fatal(a, err)
	}
	if b, err := unprotect(a); err != nil || string(b) != "hunter2" {
		t.Error(b, err)
	}
	found := false
	for _, n := range processNames() {
		found = found || strings.EqualFold(n, filepath.Base(os.Args[0]))
	}
	if !found {
		t.Error("can't see running programs", processNames())
	}
}

func TestMedia(t *testing.T) {
	m, err := openMedia()
	if err != nil {
		t.Skip("no media service here:", err)
	}
	defer m.release()
	list, err := m.object(7)
	if err != nil {
		t.Fatal(err)
	}
	defer list.release()
	t.Log("players:", list.number(7))
}

// TestNowPlaying needs testdata/player.ps1 running; the release build starts it.
func TestNowPlaying(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("MEDIA_TEST isn't set")
	}
	a := newApp(defaultConfig(), false)
	go mediaLoop(a)
	defer a.stop()
	for range 60 {
		time.Sleep(500 * time.Millisecond)
		a.mu.Lock()
		n, art := a.state.Media, a.art
		a.mu.Unlock()
		if n != nil && art.typ != "" {
			t.Logf("%+v, cover %s, %d bytes", *n, art.typ, len(art.data))
			if n.Title != "Test song" || n.Artist != "Test artist" || !n.Playing || !n.Next || n.Prev || art.typ != "image/png" ||
				n.Album != "Test album" || n.Length != 200 || n.Position != 50 || !n.Shuffle || n.Repeat != 2 || len(n.Players) != 1 {
				t.Error("wrong details")
			}
			for _, o := range []mediaOrder{{Do: "toggle"}, {Do: "seek", Seconds: 90}, {Do: "shuffle"}, {Do: "repeat"}, {Do: "use", Player: "x"}} {
				if err := a.mediaDo(o); err != nil {
					t.Error(o, err)
				}
			}
			time.Sleep(2 * time.Second)
			return
		}
	}
	t.Errorf("nothing found: %+v, cover: %v", a.state.Media, a.artProblem.Load())
}

// TestMediaCommands sends the commands the stand-in player doesn't offer, to prove the calls themselves are sound.
func TestMediaCommands(t *testing.T) {
	if os.Getenv("MEDIA_TEST") == "" {
		t.Skip("MEDIA_TEST isn't set")
	}
	m, err := openMedia()
	if err != nil {
		t.Fatal(err)
	}
	defer m.release()
	s, err := m.object(6)
	if err != nil {
		t.Fatal(err)
	}
	defer s.release()
	for name, c := range map[string][2]uintptr{"seek": {24, 90 * 1e7}, "shuffle": {23, 0}, "repeat": {21, 1}} {
		op, err := s.object(int(c[0]), c[1])
		if err != nil {
			t.Error(name, err)
			continue
		}
		var done byte
		t.Log(name, op.wait(unsafe.Pointer(&done)), done)
	}
	n := NowPlaying{}
	details(s, &n, nil)
	if n.Length != 200 {
		t.Errorf("player unreadable afterwards: %+v", n)
	}
}
