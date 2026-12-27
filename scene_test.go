package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"testing"
)

func i32(ns ...int) (b []byte) {
	for _, n := range ns {
		b = binary.LittleEndian.AppendUint32(b, uint32(int32(n)))
	}
	return b
}

func testTex(format, freeImage, tw, th, w, h int, packed bool, data []byte) []byte {
	b := append([]byte("TEXV0005\x00TEXI0001\x00"), i32(format, 0, tw, th, w, h, 0)...)
	b = append(append(b, "TEXB0004\x00"...), i32(1, freeImage, 0, 1, tw, th)...)
	full := len(data)
	if packed { // one run of literals is valid LZ4
		n, enc := len(data)-15, []byte{0xf0}
		for ; n >= 255; n -= 255 {
			enc = append(enc, 255)
		}
		data = append(append(enc, byte(n)), data...)
	}
	on := 0
	if packed {
		on = 1
	}
	return append(append(b, i32(on, full, len(data))...), data...)
}

func testPkg(files map[string][]byte) []byte {
	head, body := append(i32(8), "PKGV0018"...), []byte{}
	head = append(head, i32(len(files))...)
	for k, v := range files {
		head = append(append(append(head, i32(len(k))...), k...), i32(len(body), len(v))...)
		body = append(body, v...)
	}
	return append(head, body...)
}

func testScene() (pkg []byte, preview image.Image) {
	// Left half green, right half blue, as a png; a red DXT1 square; a white overlay the preview doesn't have.
	back := image.NewNRGBA(image.Rect(0, 0, 1600, 900))
	for i := 0; i < len(back.Pix); i += 4 {
		c := color.NRGBA{0, 180, 40, 255}
		if i/4%1600 >= 800 {
			c = color.NRGBA{20, 40, 200, 255}
		}
		copy(back.Pix[i:], []byte{c.R, c.G, c.B, c.A})
	}
	var pn bytes.Buffer
	png.Encode(&pn, back)
	red := bytes.Repeat([]byte{0x00, 0xf8, 0, 0, 0, 0, 0, 0}, 64*64)
	white := bytes.Repeat([]byte{255, 255, 255, 200}, 64*64)
	mat := func(tex string) []byte {
		return []byte(`{"passes":[{"blending":"translucent","textures":["` + tex + `"]}]}`)
	}
	files := map[string][]byte{
		"scene.json": []byte(`{"general":{"orthogonalprojection":{"width":1600,"height":900}},"objects":[
			{"id":1,"name":"back","image":"models/a.json","origin":"800 450 0","scale":"1 1 1","size":"1600 900","visible":true},
			{"id":2,"name":"square","image":"models/b.json","origin":"800 700 0","scale":"1 1 1","visible":{"user":"x","value":true}},
			{"id":3,"name":"glare","image":"models/c.json","origin":"800 450 0","scale":"25 14.1 1"},
			{"id":4,"name":"hidden","image":"models/c.json","origin":"800 450 0","scale":"25 14.1 1","visible":false},
			{"id":5,"name":"broken","image":"models/nope.json"}]}`),
		"models/a.json": []byte(`{"material":"materials/a.json"}`), "models/b.json": []byte(`{"material":"materials/b.json"}`), "models/c.json": []byte(`{"material":"materials/c.json"}`),
		"materials/a.json": mat("a"), "materials/b.json": mat("b"), "materials/c.json": mat("c"),
		"materials/a.tex": testTex(0, 13, 1600, 900, 1600, 900, false, pn.Bytes()),
		"materials/b.tex": testTex(7, -1, 256, 256, 200, 200, true, red),
		"materials/c.tex": testTex(0, -1, 64, 64, 64, 64, true, white),
	}
	want := image.NewNRGBA(image.Rect(0, 0, 90, 90)) // the middle of the scene
	for y := range 90 {
		for x := range 90 {
			c := color.NRGBA{0, 180, 40, 255}
			if x >= 45 {
				c = color.NRGBA{20, 40, 200, 255}
			}
			if x >= 35 && x < 55 && y >= 10 && y < 30 {
				c = color.NRGBA{255, 0, 0, 255}
			}
			want.SetNRGBA(x, y, c)
		}
	}
	return testPkg(files), want
}

func TestScene(t *testing.T) {
	d := t.TempDir()
	pkg, preview := testScene()
	os.WriteFile(d+"/scene.pkg", pkg, 0o600)
	var b bytes.Buffer
	png.Encode(&b, preview)
	os.WriteFile(d+"/preview.png", b.Bytes(), 0o600)
	out, note, err := scenePicture(d+"/scene.pkg", d+"/preview.png")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(note)
	m, _ := jpeg.Decode(bytes.NewReader(out))
	if m.Bounds().Dx() != 1600 || m.Bounds().Dy() != 900 {
		t.Fatal(m.Bounds())
	}
	for _, c := range []struct{ x, y, r, g, b int }{{100, 100, 0, 180, 40}, {1500, 800, 20, 40, 200}, {800, 200, 255, 0, 0}, {800, 320, 20, 40, 200}} {
		r, g, bl, _ := m.At(c.x, c.y).RGBA()
		for i, v := range [3]int{int(r>>8) - c.r, int(g>>8) - c.g, int(bl>>8) - c.b} {
			if max(v, -v) > 12 {
				t.Errorf("%d,%d channel %d off by %d", c.x, c.y, i, v)
			}
		}
	}
	// Without a preview it settles for the largest layer
	if _, note, err := scenePicture(d+"/scene.pkg", ""); err != nil {
		t.Error(err)
	} else {
		t.Log(note)
	}
}

// Wallpapers are made by strangers: damaged ones must fail cleanly.
func TestSceneDamaged(t *testing.T) {
	d := t.TempDir()
	pkg, _ := testScene()
	r := rand.New(rand.NewSource(1))
	for range 60 {
		b := bytes.Clone(pkg)
		for range 12 {
			b[r.Intn(1200)] = byte(r.Intn(256))
		}
		os.WriteFile(d+"/scene.pkg", b[:len(b)-r.Intn(2000)], 0o600)
		scenePicture(d+"/scene.pkg", "")
	}
	for range 20000 {
		b := make([]byte, r.Intn(64))
		r.Read(b)
		unpackLZ4(b, 500)
		readTexture(append([]byte("TEXV0005\x00TEXI0001\x00"), b...))
	}
	if _, err := os.Stat(d + "/scene.pkg"); err != nil {
		t.Error(err)
	}
}

func TestUnpack(t *testing.T) {
	// "abcd" then an overlapping copy of 8 from 4 back, then "z"
	if b, err := unpackLZ4([]byte("\x44abcd\x04\x00\x10z"), 13); err != nil || string(b) != "abcdabcdabcdz" {
		t.Errorf("%q %v", b, err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	unpackDXT(img, append([]byte{255, 0, 1, 0, 0, 0, 0, 0}, 0x1f, 0, 0, 0xf8, 0, 0, 0, 0), 4)
	if c := img.NRGBAAt(0, 0); c != (color.NRGBA{0, 0, 255, 0}) {
		t.Error(c)
	}
	if c := img.NRGBAAt(1, 1); c != (color.NRGBA{0, 0, 255, 255}) {
		t.Error(c)
	}
}
