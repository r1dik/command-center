// Draws the app's icon and writes it for the page, the window and the program file.
// Run from the main folder: go run ./icon
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
)

// On a 16 by 16 grid, so it stays sharp at the taskbar's sizes: a dark tile with three panels.
var shapes = []struct {
	x, y, w, h, r float64
	c             color.NRGBA
}{
	{0, 0, 16, 16, 3.2, color.NRGBA{0x2a, 0x2f, 0x33, 255}},
	{0.4, 0.4, 15.2, 15.2, 2.8, color.NRGBA{0x15, 0x18, 0x1b, 255}},
	{2, 2, 12, 6, 1.1, color.NRGBA{0x33, 0x8c, 0xed, 255}},
	{2, 9, 7, 5, 1.1, color.NRGBA{0xe7, 0x66, 0x24, 255}},
	{10, 9, 4, 5, 1.1, color.NRGBA{0x00, 0xa8, 0x88, 255}},
}

func draw(size int) *image.NRGBA {
	const n = 8 // samples each way
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := range size * size {
		var r, g, b, a float64
		for j := range n * n {
			x := (float64(i%size) + (float64(j%n)+.5)/n) * 16 / float64(size)
			y := (float64(i/size) + (float64(j/n)+.5)/n) * 16 / float64(size)
			for k := len(shapes) - 1; k >= 0; k-- {
				s := shapes[k]
				dx := max(s.x+s.r-x, x-(s.x+s.w-s.r), 0)
				dy := max(s.y+s.r-y, y-(s.y+s.h-s.r), 0)
				if math.Hypot(dx, dy) <= s.r {
					r, g, b, a = r+float64(s.c.R), g+float64(s.c.G), b+float64(s.c.B), a+1
					break
				}
			}
		}
		if a > 0 {
			img.SetNRGBA(i%size, i/size, color.NRGBA{uint8(r/a + .5), uint8(g/a + .5), uint8(b/a + .5), uint8(a/(n*n)*255 + .5)})
		}
	}
	return img
}

func pngOf(size int) []byte {
	var b bytes.Buffer
	png.Encode(&b, draw(size))
	return b.Bytes()
}

// bitmapOf is the older form Windows wants for the small sizes.
func bitmapOf(size int) []byte {
	img, le := draw(size), binary.LittleEndian
	b := le.AppendUint32(nil, 40)
	b = le.AppendUint32(b, uint32(size))
	b = le.AppendUint32(b, uint32(size*2))
	b = le.AppendUint16(b, 1)
	b = le.AppendUint16(b, 32)
	b = append(b, make([]byte, 24)...)
	for y := size - 1; y >= 0; y-- {
		for x := range size {
			c := img.NRGBAAt(x, y)
			b = append(b, c.B, c.G, c.R, c.A)
		}
	}
	return append(b, make([]byte, (size+31)/32*4*size)...) // the mask; the picture's own alpha is used
}

func main() {
	le := binary.LittleEndian
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	var pics [][]byte
	group := []byte{0, 0, 1, 0, byte(len(sizes)), 0}
	for i, s := range sizes {
		p := bitmapOf(s)
		if s == 256 {
			p = pngOf(s)
		}
		pics = append(pics, p)
		group = append(group, byte(s), byte(s), 0, 0, 1, 0, 32, 0)
		group = le.AppendUint32(group, uint32(len(p)))
		group = le.AppendUint16(group, uint16(i+1))
	}

	// The resource section: type, then id, then language, then where the data is.
	datas := append(append([][]byte{}, pics...), group)
	n := len(datas)
	dir := func(b []byte, ids int) []byte { return append(append(b, make([]byte, 12)...), 0, 0, byte(ids), 0) }
	entry := func(b []byte, id, at int, more bool) []byte {
		v := uint32(at)
		if more {
			v |= 1 << 31
		}
		return le.AppendUint32(le.AppendUint32(b, uint32(id)), v)
	}
	iconDir := 16 + 2*8
	groupDir := iconDir + 16 + len(pics)*8
	langs := groupDir + 16 + 8
	entries := langs + n*24
	start := entries + n*16
	sec := entry(entry(dir(nil, 2), 3, iconDir, true), 14, groupDir, true)
	sec = dir(sec, len(pics))
	for i := range pics {
		sec = entry(sec, i+1, langs+i*24, true)
	}
	sec = entry(dir(sec, 1), 1, langs+len(pics)*24, true)
	for i := range datas {
		sec = entry(dir(sec, 1), 1033, entries+i*16, false)
	}
	var relocs, body []byte
	for i, d := range datas {
		relocs = le.AppendUint32(relocs, uint32(entries+i*16))
		relocs = le.AppendUint32(relocs, 0)
		relocs = le.AppendUint16(relocs, 3) // address without the program's base
		sec = le.AppendUint32(sec, uint32(start+len(body)))
		sec = le.AppendUint32(sec, uint32(len(d)))
		sec = append(sec, make([]byte, 8)...)
		body = append(body, d...)
		for len(body)%8 != 0 {
			body = append(body, 0)
		}
	}
	sec = append(sec, body...)

	obj := le.AppendUint16(nil, 0x8664)
	obj = le.AppendUint16(obj, 1)
	obj = le.AppendUint32(obj, 0)
	obj = le.AppendUint32(obj, uint32(60+len(sec)+len(relocs))) // symbols
	obj = le.AppendUint32(obj, 1)
	obj = append(obj, 0, 0, 0, 0)
	obj = append(obj, ".rsrc\x00\x00\x00"...)
	for _, v := range []int{0, 0, len(sec), 60, 60 + len(sec), 0} {
		obj = le.AppendUint32(obj, uint32(v))
	}
	obj = le.AppendUint16(obj, uint16(n))
	obj = le.AppendUint16(obj, 0)
	obj = le.AppendUint32(obj, 0x40000040)
	obj = append(append(obj, sec...), relocs...)
	obj = append(obj, ".rsrc\x00\x00\x00"...)
	obj = append(obj, 0, 0, 0, 0, 1, 0, 0, 0, 3, 0)
	obj = append(obj, 4, 0, 0, 0)

	for name, b := range map[string][]byte{"web/icon.png": pngOf(256), "icon_windows_amd64.syso": obj} {
		if err := os.WriteFile(name, b, 0o644); err != nil {
			panic(err)
		}
	}
}
