package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

// Animated scene wallpapers keep their artwork in a scene.pkg. This reads the layers out of it and
// stacks them into one still, checking each against the wallpaper's own preview picture so a layer
// that only makes sense with its effects running is left out. The files come from other people, so
// every size in them is checked before it's used.

const (
	maxEntry  = 512 << 20 // bytes in one file of the package
	maxSide   = 16384
	maxPixels = 8192 * 8192
)

var errScene = errors.New("the wallpaper's file isn't laid out as expected")

type pkgEntry struct{ off, size int64 }

type scenePkg struct {
	r     io.ReaderAt
	files map[string]pkgEntry
}

func openPkg(r io.ReaderAt, size int64) (*scenePkg, error) {
	s := io.NewSectionReader(r, 0, size)
	num := func() (int64, error) {
		var n int32
		err := binary.Read(s, binary.LittleEndian, &n)
		return int64(n), err
	}
	str := func(most int64) (string, error) {
		n, err := num()
		if err != nil || n < 0 || n > most {
			return "", errScene
		}
		b := make([]byte, n)
		_, err = io.ReadFull(s, b)
		return string(b), err
	}
	if m, err := str(32); err != nil || !strings.HasPrefix(m, "PKGV") {
		return nil, errScene
	}
	count, err := num()
	if err != nil || count < 0 || count > 100000 {
		return nil, errScene
	}
	p := &scenePkg{r, map[string]pkgEntry{}}
	for range count {
		name, err := str(4096)
		off, err2 := num()
		n, err3 := num()
		if err != nil || err2 != nil || err3 != nil || off < 0 || n < 0 {
			return nil, errScene
		}
		p.files[strings.ToLower(name)] = pkgEntry{off, n}
	}
	start, _ := s.Seek(0, io.SeekCurrent)
	for k, e := range p.files {
		if e.off += start; e.off+e.size > size {
			return nil, errScene
		}
		p.files[k] = e
	}
	return p, nil
}

func (p *scenePkg) read(name string) ([]byte, error) {
	e, ok := p.files[strings.ToLower(strings.ReplaceAll(name, `\`, "/"))]
	if !ok {
		return nil, fmt.Errorf("%s is missing", name)
	}
	if e.size > maxEntry {
		return nil, fmt.Errorf("%s is too large", name)
	}
	b := make([]byte, e.size)
	_, err := p.r.ReadAt(b, e.off)
	if err == io.EOF {
		err = nil
	}
	return b, err
}

func (p *scenePkg) json(name string, v any) error {
	b, err := p.read(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), v)
}

// ---- textures ----

type texture struct {
	format, image int // image is set when a level holds a whole png or jpeg
	w, h          int // the picture's size; levels are padded beyond it
	tw, th        int
	levels        []texLevel
}

type texLevel struct {
	w, h, full int
	packed     bool
	data       []byte
}

func readTexture(b []byte) (t *texture, err error) {
	pos := 0
	num := func() int {
		if pos+4 > len(b) {
			err = errScene
			return 0
		}
		pos += 4
		return int(int32(binary.LittleEndian.Uint32(b[pos-4:])))
	}
	magic := func() string {
		if pos+9 > len(b) {
			err = errScene
			return ""
		}
		pos += 9
		return string(b[pos-9 : pos-1])
	}
	if magic() != "TEXV0005" || magic() != "TEXI0001" {
		return nil, errScene
	}
	t = &texture{image: -1, format: num()}
	flags := num()
	t.tw, t.th, t.w, t.h = num(), num(), num(), num()
	num()
	box := magic()
	images := num()
	version := 0
	switch box {
	case "TEXB0001":
		version = 1
	case "TEXB0002", "TEXB0003", "TEXB0004":
		version = 2
	default:
		return nil, fmt.Errorf("unknown texture type %q", box)
	}
	if box == "TEXB0003" || box == "TEXB0004" {
		t.image = num()
	}
	if box == "TEXB0004" && num() == 1 || flags&32 != 0 {
		return nil, errors.New("a video layer")
	}
	if flags&4 != 0 {
		return nil, errors.New("an animated layer")
	}
	count := num()
	if err != nil || images < 1 || count < 1 || count > 32 || !sane(t.w, t.h) || !sane(t.tw, t.th) {
		return nil, errScene
	}
	for range count {
		l := texLevel{w: num(), h: num()}
		if version == 2 {
			l.packed, l.full = num() == 1, num()
		}
		n := num()
		if err != nil || n < 0 || pos+n > len(b) || !sane(l.w, l.h) || l.full < 0 || l.full > maxEntry {
			return nil, errScene
		}
		l.data = b[pos : pos+n]
		pos += n
		t.levels = append(t.levels, l)
	}
	return t, nil
}

func sane(w, h int) bool { return w > 0 && h > 0 && w <= maxSide && h <= maxSide && w*h <= maxPixels }

// picture decodes the smallest level that still has at least want pixels across.
func (t *texture) picture(want int) (*image.NRGBA, error) {
	l := t.levels[0]
	for _, x := range t.levels[1:] {
		if x.w*t.w/t.tw >= want {
			l = x
		}
	}
	data := l.data
	if l.packed {
		var err error
		if data, err = unpackLZ4(data, l.full); err != nil {
			return nil, err
		}
	}
	if t.image >= 0 {
		c, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || !sane(c.Width, c.Height) {
			return nil, fmt.Errorf("picture type %d can't be read", t.image)
		}
		src, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return toNRGBA(src), nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, l.w, l.h))
	need := 0
	switch t.format {
	case 0:
		need = l.w * l.h * 4
	case 8:
		need = l.w * l.h * 2
	case 9:
		need = l.w * l.h
	case 7:
		need = (l.w + 3) / 4 * ((l.h + 3) / 4) * 8
	case 4, 6:
		need = (l.w + 3) / 4 * ((l.h + 3) / 4) * 16
	default:
		return nil, fmt.Errorf("texture format %d can't be read", t.format)
	}
	if len(data) < need {
		return nil, errScene
	}
	switch t.format {
	case 0:
		copy(img.Pix, data)
	case 8: // gray with alpha
		for i := range l.w * l.h {
			g := data[i*2]
			copy(img.Pix[i*4:], []byte{g, g, g, data[i*2+1]})
		}
	case 9:
		for i := range l.w * l.h {
			g := data[i]
			copy(img.Pix[i*4:], []byte{g, g, g, 255})
		}
	default:
		unpackDXT(img, data, t.format)
	}
	// cut the padding off
	return img.SubImage(image.Rect(0, 0, max(1, l.w*t.w/t.tw), max(1, l.h*t.h/t.th))).(*image.NRGBA), nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	if n, ok := src.(*image.NRGBA); ok && b.Min == (image.Point{}) {
		return n
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	i := 0
	yc, jpg := src.(*image.YCbCr)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if jpg {
				k, c := yc.YOffset(x, y), yc.COffset(x, y)
				r, g, bl := color.YCbCrToRGB(yc.Y[k], yc.Cb[c], yc.Cr[c])
				out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = r, g, bl, 255
			} else {
				c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
				out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = c.R, c.G, c.B, c.A
			}
			i += 4
		}
	}
	return out
}

func unpackLZ4(in []byte, size int) ([]byte, error) {
	out := make([]byte, 0, size)
	i := 0
	length := func(n int) int {
		for n >= 15 {
			if i >= len(in) {
				return -1
			}
			c := int(in[i])
			i++
			if n += c; c != 255 {
				break
			}
		}
		return n
	}
	for i < len(in) {
		token := in[i]
		i++
		n := length(int(token >> 4))
		if n < 0 || i+n > len(in) || len(out)+n > size {
			return nil, errScene
		}
		out = append(out, in[i:i+n]...)
		if i += n; i == len(in) {
			break
		}
		if i+2 > len(in) {
			return nil, errScene
		}
		back := int(in[i]) | int(in[i+1])<<8
		i += 2
		n = length(int(token & 15))
		if n < 0 || back == 0 || back > len(out) || len(out)+n+4 > size {
			return nil, errScene
		}
		for range n + 4 {
			out = append(out, out[len(out)-back])
		}
	}
	return out, nil
}

// unpackDXT decodes DXT1 (7), DXT3 (6) and DXT5 (4) blocks.
func unpackDXT(img *image.NRGBA, data []byte, format int) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	size := 16
	if format == 7 {
		size = 8
	}
	for by := 0; by < h; by += 4 {
		for bx := 0; bx < w; bx += 4 {
			b := data[:size]
			data = data[size:]
			var a [8]int
			var alpha uint64
			c := b
			if format != 7 {
				c = b[8:]
				alpha = binary.LittleEndian.Uint64(b)
				if format == 4 {
					a[0], a[1] = int(b[0]), int(b[1])
					alpha >>= 16
					if a[0] > a[1] {
						for k := 2; k < 8; k++ {
							a[k] = ((8-k)*a[0] + (k-1)*a[1]) / 7
						}
					} else {
						for k := 2; k < 6; k++ {
							a[k] = ((6-k)*a[0] + (k-1)*a[1]) / 5
						}
						a[7] = 255
					}
				}
			}
			c0, c1 := int(binary.LittleEndian.Uint16(c)), int(binary.LittleEndian.Uint16(c[2:]))
			bits := binary.LittleEndian.Uint32(c[4:])
			var p [4][4]int
			for k, v := range [2]int{c0, c1} {
				r, g, bl := v>>11, v>>5&63, v&31
				p[k] = [4]int{r<<3 | r>>2, g<<2 | g>>4, bl<<3 | bl>>2, 255}
			}
			for ch := range 3 {
				if c0 > c1 || format != 7 {
					p[2][ch], p[3][ch] = (2*p[0][ch]+p[1][ch])/3, (p[0][ch]+2*p[1][ch])/3
				} else {
					p[2][ch] = (p[0][ch] + p[1][ch]) / 2
				}
			}
			p[2][3] = 255
			if c0 > c1 || format != 7 {
				p[3][3] = 255
			}
			for i := range 16 {
				x, y := bx+i%4, by+i/4
				if x >= w || y >= h {
					continue
				}
				q := p[bits>>(2*i)&3]
				switch format {
				case 4:
					q[3] = a[alpha>>(3*i)&7]
				case 6:
					q[3] = int(alpha>>(4*i)&15) * 17
				}
				o := img.PixOffset(x, y)
				img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = uint8(q[0]), uint8(q[1]), uint8(q[2]), uint8(q[3])
			}
		}
	}
}

// ---- layers ----

type layer struct {
	name, tex  string
	x, y, w, h float64 // in the scene, from the top left; w is 0 until the texture's size is known
	cx, cy     float64
	sx, sy     float64
	alpha      float64
	tint       [3]float64
	flipX      bool
	flipY      bool
}

// setting unwraps values that can be plain or {"value": ..., "script" or "user": ...}.
func setting(v any) any {
	if m, ok := v.(map[string]any); ok {
		return m["value"]
	}
	return v
}

func vector(v any, def ...float64) []float64 {
	out := append([]float64{}, def...)
	switch v := setting(v).(type) {
	case string:
		for i, f := range strings.Fields(v) {
			if n, err := strconv.ParseFloat(f, 64); err == nil && i < len(out) && !math.IsNaN(n) && !math.IsInf(n, 0) {
				out[i] = n
			}
		}
	case float64:
		for i := range out {
			out[i] = v
		}
	}
	return out
}

func (p *scenePkg) layers() (ls []*layer, w, h float64, err error) {
	var s struct {
		General map[string]any   `json:"general"`
		Objects []map[string]any `json:"objects"`
	}
	if err := p.json("scene.json", &s); err != nil {
		return nil, 0, 0, err
	}
	if o, ok := s.General["orthogonalprojection"].(map[string]any); ok {
		w, h = vector(o["width"], 0)[0], vector(o["height"], 0)[0]
	}
	byID := map[any]map[string]any{}
	for _, o := range s.Objects {
		if id, ok := o["id"].(float64); ok {
			byID[id] = o
		}
	}
	hidden := func(o map[string]any) bool { v, ok := setting(o["visible"]).(bool); return ok && !v }
	for _, o := range s.Objects {
		img, _ := o["image"].(string)
		if img == "" || hidden(o) || vector(o["colorBlendMode"], 0)[0] != 0 {
			continue
		}
		var model struct {
			Material string `json:"material"`
		}
		var mat struct {
			Passes []struct {
				Blending string `json:"blending"`
				Textures []any  `json:"textures"`
			} `json:"passes"`
		}
		if p.json(img, &model) != nil || p.json(model.Material, &mat) != nil || len(mat.Passes) == 0 || len(mat.Passes[0].Textures) == 0 || mat.Passes[0].Blending == "additive" {
			continue
		}
		tex, _ := mat.Passes[0].Textures[0].(string)
		if tex == "" || strings.HasPrefix(tex, "_rt_") {
			continue
		}
		at, sc, size := vector(o["origin"], 0, 0, 0), vector(o["scale"], 1, 1, 1), vector(o["size"], 0, 0)
		turn := vector(o["angles"], 0, 0, 0)[2]
		skip := false
		for up, n := o, 0; n < 16; n++ {
			id, ok := up["parent"].(float64)
			if !ok || byID[id] == nil {
				break
			}
			up = byID[id]
			po, ps := vector(up["origin"], 0, 0, 0), vector(up["scale"], 1, 1, 1)
			for i := range 2 {
				at[i], sc[i] = po[i]+at[i]*ps[i], sc[i]*ps[i]
			}
			turn += vector(up["angles"], 0, 0, 0)[2]
			skip = skip || hidden(up)
		}
		if skip || math.Abs(turn) > .01 {
			continue
		}
		name, _ := o["name"].(string)
		l := &layer{name: name, tex: "materials/" + tex + ".tex", cx: at[0], cy: at[1], sx: math.Abs(sc[0]), sy: math.Abs(sc[1]),
			w: size[0], h: size[1], alpha: min(1, max(0, vector(o["alpha"], 1)[0])), flipX: sc[0] < 0, flipY: sc[1] < 0}
		copy(l.tint[:], vector(o["color"], 1, 1, 1))
		if bright := vector(o["brightness"], 1)[0]; bright != 1 {
			for i := range l.tint {
				l.tint[i] *= bright
			}
		}
		if ls = append(ls, l); len(ls) >= 200 {
			break
		}
	}
	return ls, w, h, nil
}

func (l *layer) place(t *texture, sceneH float64) {
	if l.w <= 0 || l.h <= 0 {
		l.w, l.h = float64(t.w), float64(t.h)
	}
	w, h := l.w*l.sx, l.h*l.sy
	l.x, l.y = l.cx-w/2, sceneH-l.cy-h/2 // scenes count up from the bottom
}

// draw puts a layer on the canvas, k canvas pixels to a scene unit.
func (l *layer) draw(dst *image.RGBA, src *image.NRGBA, k float64) {
	x0, y0, w, h := l.x*k, l.y*k, l.w*l.sx*k, l.h*l.sy*k
	if !(w >= 1 && h >= 1 && w < 1e6 && h < 1e6) {
		return
	}
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	fx, fy := float64(sw)/w, float64(sh)/h
	n := min(4, max(1, int(math.Ceil(max(fx, fy)*.75)))) // samples across a pixel when shrinking
	b := image.Rect(int(math.Floor(max(x0, -1))), int(math.Floor(max(y0, -1))), int(math.Ceil(min(x0+w, 1e5))), int(math.Ceil(min(y0+h, 1e5)))).Intersect(dst.Rect)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var r, g, bl, a float64
			for i := range n * n {
				u := (float64(x) + (float64(i%n)+.5)/float64(n) - x0) * fx
				v := (float64(y) + (float64(i/n)+.5)/float64(n) - y0) * fy
				if u < 0 || v < 0 || u >= float64(sw) || v >= float64(sh) {
					continue
				}
				if l.flipX {
					u = float64(sw) - u
				}
				if l.flipY {
					v = float64(sh) - v
				}
				u, v = max(0, u-.5), max(0, v-.5)
				ux, vy := min(int(u), sw-1), min(int(v), sh-1)
				du, dv := u-float64(ux), v-float64(vy)
				for c := range 4 {
					px, py := min(ux+c&1, sw-1), min(vy+c>>1, sh-1)
					f := (1 - du) * (1 - dv)
					switch c {
					case 1:
						f = du * (1 - dv)
					case 2:
						f = (1 - du) * dv
					case 3:
						f = du * dv
					}
					q := src.Pix[py*src.Stride+px*4:]
					f *= float64(q[3])
					r, g, bl, a = r+f*float64(q[0]), g+f*float64(q[1]), bl+f*float64(q[2]), a+f
				}
			}
			if a == 0 {
				continue
			}
			o := dst.PixOffset(x, y)
			cover := a / float64(n*n) / 255 * l.alpha
			for c, v := range [3]float64{r, g, bl} {
				dst.Pix[o+c] = uint8(min(255, v/a*l.tint[c])*cover + float64(dst.Pix[o+c])*(1-cover) + .5)
			}
		}
	}
}

// gist shrinks the middle of a picture, in the given shape, to a small grid for comparing.
func gist(img image.Image, shape float64) (out [32 * 32 * 3]float64) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	if w/h > shape {
		w = h * shape
	} else {
		h = w / shape
	}
	x0, y0 := (float64(b.Dx())-w)/2, (float64(b.Dy())-h)/2
	for i := range 32 * 32 * 16 {
		cell := i / 16
		u := (float64(cell%32) + (float64(i%4)+.5)/4) / 32
		v := (float64(cell/32) + (float64(i/4%4)+.5)/4) / 32
		r, g, bl, _ := img.At(b.Min.X+int(x0+u*w), b.Min.Y+int(y0+v*h)).RGBA()
		for c, p := range [3]uint32{r, g, bl} {
			out[cell*3+c] += float64(p>>8) / 16
		}
	}
	return out
}

func gap(a, b [32 * 32 * 3]float64) (sum float64) {
	for i := range a {
		sum += math.Abs(a[i] - b[i])
	}
	return sum / float64(len(a))
}

// scenePicture makes one full-size still from a scene wallpaper. note says what it's made of.
func scenePicture(file, preview string) (jpg []byte, note string, err error) {
	defer func() {
		if r := recover(); r != nil {
			jpg, err = nil, fmt.Errorf("couldn't read the wallpaper's file: %v", r)
		}
	}()
	f, err := os.Open(file)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	p, err := openPkg(f, st.Size())
	if err != nil {
		return nil, "", err
	}
	ls, w, h, err := p.layers()
	if err != nil {
		return nil, "", err
	}
	load := func(l *layer) (*texture, error) {
		b, err := p.read(l.tex)
		if err != nil {
			return nil, err
		}
		t, err := readTexture(b)
		if err != nil {
			return nil, err
		}
		return t, nil
	}
	if w <= 0 || h <= 0 { // no set size: the largest layer decides
		for _, l := range ls {
			if t, err := load(l); err == nil && float64(t.w)*float64(t.h) > w*h {
				w, h = float64(t.w), float64(t.h)
			}
		}
	}
	if !(w >= 16 && h >= 16 && w <= maxSide && h <= maxSide) {
		return nil, "", fmt.Errorf("no artwork found in %d layers", len(ls))
	}
	var goal *[32 * 32 * 3]float64
	shape := 1.0
	if pf, err := os.Open(preview); err == nil {
		if c, _, err := image.DecodeConfig(pf); err == nil && sane(c.Width, c.Height) {
			pf.Seek(0, io.SeekStart)
			if m, _, err := image.Decode(pf); err == nil {
				shape = float64(c.Width) / float64(c.Height)
				g := gist(m, shape)
				goal = &g
			}
		}
		pf.Close()
	}
	// First small, to choose the layers; then the chosen ones at full size.
	k := 480 / w
	small := image.NewRGBA(image.Rect(0, 0, 480, max(1, int(h*k))))
	for i := 3; i < len(small.Pix); i += 4 {
		small.Pix[i] = 255
	}
	var use []*layer
	var biggest *layer
	most, best, start := 0.0, 0.0, 0.0
	if goal != nil {
		best = gap(gist(small, shape), *goal)
		start = best
	}
	said := []string{}
	for _, l := range ls {
		t, err := load(l)
		if err != nil {
			said = append(said, fmt.Sprintf("%s: %v", l.name, err))
			continue
		}
		l.place(t, h)
		cw := min(l.x+l.w*l.sx, w) - max(l.x, 0)
		ch := min(l.y+l.h*l.sy, h) - max(l.y, 0)
		if cw <= 0 || ch <= 0 || cw*ch < w*h/500 {
			continue
		}
		src, err := t.picture(int(l.w * l.sx * k))
		if err != nil {
			said = append(said, fmt.Sprintf("%s: %v", l.name, err))
			continue
		}
		if cw*ch > most*1.02 {
			most, biggest = cw*ch, l
		}
		if goal == nil {
			continue
		}
		before := bytes.Clone(small.Pix)
		l.draw(small, src, k)
		if d := gap(gist(small, shape), *goal); d < best {
			best, use = d, append(use, l)
		} else {
			small.Pix = before
		}
	}
	if biggest == nil {
		return nil, "", fmt.Errorf("no artwork found in %d layers; %s", len(ls), strings.Join(said, "; "))
	}
	if len(use) == 0 {
		use = []*layer{biggest}
	}
	k = min(1, 3840/w)
	// Artwork can be sharper than the scene's own size
	if t, err := load(biggest); err == nil {
		k = min(3840/w, max(k, float64(t.w)/(biggest.w*biggest.sx)))
	}
	out := image.NewRGBA(image.Rect(0, 0, int(w*k), int(h*k)))
	for i := 3; i < len(out.Pix); i += 4 {
		out.Pix[i] = 255
	}
	names := []string{}
	for _, l := range use {
		t, err := load(l)
		if err != nil {
			continue
		}
		src, err := t.picture(int(l.w * l.sx * k))
		if err != nil {
			continue
		}
		l.draw(out, src, k)
		names = append(names, l.name)
	}
	if _, blank := look(out); blank {
		return nil, "", errors.New("the artwork came out empty; " + strings.Join(said, "; "))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 90}); err != nil {
		return nil, "", err
	}
	note = fmt.Sprintf("%dx%d from %d of %d layers (%s), off from the preview by %.0f of %.0f", out.Rect.Dx(), out.Rect.Dy(), len(names), len(ls), strings.Join(names, ", "), best, start)
	if len(said) > 0 {
		note += "; left out " + strings.Join(said, "; ")
	}
	return buf.Bytes(), note, nil
}
