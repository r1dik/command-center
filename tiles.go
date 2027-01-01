package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"net/http"
	"slices"
	"strings"
)

// A tile stands in for a few panels. Folded, it takes their place on the dashboard, and pressing it
// opens them over everything but the music player. Every combination of folded tiles is a layout of
// its own: a panel's place in the others is kept in Spots, so folding never disturbs the open layout
// and unfolding brings it back as it was.

const (
	tileOff  = "-"    // Panel.In for a tile that isn't in use
	onButton = "~"    // Panel.In for the OSRS panel while it only shows at a press
	openView = "open" // the layout without any folded tile
	maxTiles = 6
)

// Spot is a place on a 24 by 12 grid: the dashboard's, or a tile's own.
type Spot struct {
	Col int `json:"col"`
	Row int `json:"row"`
	W   int `json:"w"`
	H   int `json:"h"`
}

// TileWant is a tile as the user or Claude wants it.
type TileWant struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Folded bool     `json:"folded"`
	Panels []string `json:"panels"`
}

func (p *Panel) spot() Spot     { return Spot{p.Col, p.Row, p.W, p.H} }
func (p *Panel) moveTo(s Spot)  { p.Col, p.Row, p.W, p.H = s.Col, s.Row, s.W, s.H }
func (p *Panel) isTile() bool   { return p.Type == "tile" }
func (p *Panel) isFolded() bool { return p.Type == "tile" && p.In == "" }

// remember writes to a copy, because undo steps share the old map.
func (p *Panel) remember(view string) {
	m := maps.Clone(p.Spots)
	if m == nil {
		m = map[string]Spot{}
	}
	m[view] = p.spot()
	p.Spots = m
}

// canFold leaves out what has to stay in sight or already opens large by itself.
func canFold(kind string) bool {
	return !slices.Contains([]string{"tile", "media", "mixer", "game", "osrs"}, kind)
}

func viewOf(ps []Panel) string {
	var ids []string
	for i := range ps {
		if ps[i].isFolded() {
			ids = append(ids, ps[i].ID)
		}
	}
	if len(ids) == 0 {
		return openView
	}
	slices.Sort(ids)
	return strings.Join(ids, "+")
}

func allMetrics(p Panel, prefixes ...string) bool {
	if p.Type != "stat" && p.Type != "chart" && p.Type != "meters" {
		return false
	}
	for _, m := range p.Metrics {
		if !slices.ContainsFunc(prefixes, func(x string) bool { return strings.HasPrefix(m, x) }) {
			return false
		}
	}
	return len(p.Metrics) > 0
}

// tileChoices lists the tiles there are, and suggests the two obvious ones. Only panels that are
// plainly about the PC or the server are suggested; anything else is up to the user.
func tileChoices(ps []Panel) []TileWant {
	out, taken := []TileWant{}, map[string]bool{}
	for _, p := range ps {
		if p.isTile() {
			out = append(out, TileWant{p.ID, p.Title, p.isFolded(), append([]string{}, p.Panels...)})
			for _, id := range p.Panels {
				taken[id] = true
			}
		}
	}
	for _, s := range []struct {
		id, title string
		fits      func(Panel) bool
	}{
		{"pc-tile", "PC stats", func(p Panel) bool {
			return allMetrics(p, "gpu.", "cpu.", "ram.", "disk.", "free.", "fan.", "cores.", "game.")
		}},
		{"server-tile", "Server", func(p Panel) bool {
			return p.Type == "services" || p.Type == "containers" || p.Type == "amp" || allMetrics(p, "server.")
		}},
	} {
		if indexPanel(ps, s.id) >= 0 {
			continue
		}
		w := TileWant{ID: s.id, Title: s.title, Panels: []string{}}
		for _, p := range ps {
			if !taken[p.ID] && s.fits(p) {
				w.Panels = append(w.Panels, p.ID)
			}
		}
		if len(w.Panels) > 1 {
			out = append(out, w)
		}
	}
	return out
}

func offerTiles(c *Config) bool {
	return !c.TilesSeen && !slices.ContainsFunc(c.Panels, func(p Panel) bool { return p.isTile() }) && len(tileChoices(c.Panels)) > 0
}

// setTiles changes tiles and gives every panel its place in the layout that results.
func setTiles(ps []Panel, want []TileWant) ([]Panel, error) {
	from, wasIn := viewOf(ps), map[string]string{}
	for i := range ps {
		p := &ps[i]
		wasIn[p.ID] = p.In
		switch p.In {
		case "":
			p.remember(from)
		case tileOff, onButton:
		default:
			p.remember("in " + p.In)
		}
	}
	claimed := map[string]string{}
	for _, w := range want {
		i := indexPanel(ps, w.ID)
		if i >= 0 && !ps[i].isTile() {
			return nil, fmt.Errorf("%q is a panel, not a tile", w.ID)
		}
		if i < 0 {
			if len(ps) >= maxPanels {
				return nil, errors.New("too many panels")
			}
			ps, i = append(ps, Panel{ID: w.ID, Type: "tile", W: 6, H: 3}), len(ps)
		}
		t := &ps[i]
		t.Title, t.In = strings.TrimSpace(w.Title), tileOff
		if t.Title == "" {
			return nil, errors.New("a tile needs a title")
		}
		t.Panels = []string{}
		for _, id := range w.Panels {
			j := indexPanel(ps, id)
			if j < 0 {
				return nil, fmt.Errorf("no panel %q", id)
			}
			if !canFold(ps[j].Type) {
				return nil, fmt.Errorf("%q can't go in a tile; the music player, volume, games and other tiles stay on the dashboard", id)
			}
			if by := claimed[id]; by != "" && by != w.ID {
				return nil, fmt.Errorf("%q can only be in one tile", id)
			}
			if claimed[id] == "" {
				claimed[id] = w.ID
				t.Panels = append(t.Panels, id)
			}
		}
		if err := checkPanel(t); err != nil {
			return nil, err
		}
		if w.Folded {
			if len(t.Panels) == 0 {
				return nil, fmt.Errorf("choose at least one panel for %s", t.Title)
			}
			t.In = ""
		}
	}
	// A panel is in one tile: the one that asked last.
	tiles := 0
	for i := range ps {
		if t := &ps[i]; t.isTile() {
			tiles++
			t.Panels = slices.DeleteFunc(slices.Clone(t.Panels), func(id string) bool {
				return indexPanel(ps, id) < 0 || claimed[id] != "" && claimed[id] != t.ID
			})
			if len(t.Panels) == 0 {
				t.In = tileOff
			}
		}
	}
	if tiles > maxTiles {
		return nil, fmt.Errorf("at most %d tiles", maxTiles)
	}
	for i := range ps {
		if !ps[i].isTile() && ps[i].In != onButton {
			ps[i].In = ""
		}
	}
	for i := range ps {
		if ps[i].isFolded() {
			for _, id := range ps[i].Panels {
				ps[indexPanel(ps, id)].In = ps[i].ID
			}
		}
	}
	setPlaces(ps, from, wasIn)
	for i := range ps {
		if ps[i].isFolded() {
			setInside(ps, ps[i].ID)
		}
	}
	return ps, nil
}

// setPlaces puts everything on the dashboard where it belongs in the layout that is now in use.
func setPlaces(ps []Panel, from string, wasIn map[string]string) {
	to := viewOf(ps)
	var seen, fresh, shown []*Panel // with a place in this layout, new tiles, panels that are back
	hid := false
	for i := range ps {
		p := &ps[i]
		was, known := wasIn[p.ID]
		if p.In != "" {
			hid = hid || !p.isTile() && was == ""
			continue
		}
		if s, ok := p.Spots[to]; ok {
			p.moveTo(s)
			seen = append(seen, p)
		} else if p.isTile() {
			fresh = append(fresh, p)
		} else if known && was != "" {
			shown = append(shown, p)
		} else {
			seen = append(seen, p) // stays where it is in the layout this one starts from
		}
	}
	if len(fresh) > 0 {
		if len(shown) > 0 { // start over from the open layout, since something else grew over their places
			for _, p := range append(slices.Clone(seen), shown...) {
				if s, ok := p.Spots[openView]; ok {
					p.moveTo(s)
				}
				if p.isTile() {
					fresh = append(fresh, p)
				}
			}
			seen = slices.DeleteFunc(append(seen, shown...), func(p *Panel) bool { return p.isTile() })
		}
		settle(seen)
		arrange(seen, fresh)
		return
	}
	for _, p := range shown {
		if s, ok := p.Spots[openView]; ok {
			p.moveTo(s)
		}
	}
	settle(append(seen, shown...))
	if hid && from == to { // one more panel went into a tile that is folded already
		grow(append(seen, shown...), true)
	}
}

// settle moves whatever overlaps something before it to a free spot.
func settle(ps []*Panel) {
	var done []Panel
	for _, p := range ps {
		if slices.ContainsFunc(done, func(q Panel) bool { return overlaps(*p, q) }) {
			place(p, done)
		}
		done = append(done, *p)
	}
}

// ---- filling the space that folding leaves ----

type board [gridRows + 1]uint32 // one bit for each column, one number for each row

func bar(col, w int) uint32 { return (1<<w - 1) << col }

func (b *board) free(col, row, w, h int) bool {
	if col < 1 || row < 1 || col+w-1 > gridCols || row+h-1 > gridRows {
		return false
	}
	for r := row; r < row+h; r++ {
		if b[r]&bar(col, w) != 0 {
			return false
		}
	}
	return true
}

func (b *board) take(p *Panel) {
	for r := p.Row; r < p.Row+p.H && r <= gridRows; r++ {
		b[r] |= bar(p.Col, p.W)
	}
}

func boardOf(ps []*Panel) *board {
	b := &board{}
	for _, p := range ps {
		b.take(p)
	}
	return b
}

func (b *board) blank() int {
	n := gridCols * gridRows
	for _, r := range b[1:] {
		n -= bits.OnesCount32(r)
	}
	return n
}

// grow widens panels on the first screen into the space around them, a step at a time.
func grow(ps []*Panel, wide bool) int {
	b := boardOf(ps)
	step := func(p *Panel, dir int) bool {
		if p.Row+p.H-1 > gridRows {
			return false
		}
		maxW, maxH := gridCols, gridRows
		switch p.Type { // these gain nothing from more room
		case "tile":
			maxW, maxH = 9, 4
		case "game":
			maxW, maxH = 10, 5
		case "meters":
			if fewBars(*p) {
				maxH = 5
			}
		}
		q := *p
		switch dir {
		case 0:
			q.Col--
			q.W++
		case 1:
			q.W++
		case 2:
			q.Row--
			q.H++
		default:
			q.H++
		}
		if q.W > maxW || q.H > maxH {
			return false
		}
		ok := false
		switch dir {
		case 0:
			ok = b.free(q.Col, q.Row, 1, q.H)
		case 1:
			ok = b.free(q.Col+q.W-1, q.Row, 1, q.H)
		case 2:
			ok = b.free(q.Col, q.Row, q.W, 1)
		default:
			ok = b.free(q.Col, q.Row+q.H-1, q.W, 1)
		}
		if ok {
			*p = q
			b.take(p)
		}
		return ok
	}
	ways := [][]int{{0, 1}, {2, 3}, {0, 1}}
	if !wide {
		ways = [][]int{{2, 3}, {0, 1}, {2, 3}}
	}
	for _, dirs := range ways {
		for moved := true; moved; {
			moved = false
			for _, p := range ps {
				for _, d := range dirs {
					moved = step(p, d) || moved
				}
			}
		}
	}
	return b.blank()
}

// arrange finds a place for new tiles beside the panels that are left and lets those fill the rest.
// It tries every spot for the tiles, side by side or stacked, and keeps the one that leaves least empty.
func arrange(rest, tiles []*Panel) {
	all := append(slices.Clone(rest), tiles...)
	start, best, bestScore := make([]Spot, len(all)), []Spot(nil), math.MaxInt
	for i, p := range all {
		start[i] = p.spot()
	}
	fixed, n := boardOf(rest), len(tiles)
	for _, stacked := range []bool{false, true} {
		if stacked && n == 1 {
			continue
		}
		for w := 8; w >= 3; w-- {
			for h := 4; h >= 2; h-- {
				bw, bh := w*n, h
				if stacked {
					bw, bh = w, h*n
				}
				for row := 1; row+bh-1 <= gridRows; row++ {
					for col := 1; col+bw-1 <= gridCols; col++ {
						if !fixed.free(col, row, bw, bh) {
							continue
						}
						for _, wide := range []bool{true, false} {
							for i, p := range all {
								p.moveTo(start[i])
							}
							for i, t := range tiles {
								if stacked {
									t.moveTo(Spot{col, row + i*h, w, h})
								} else {
									t.moveTo(Spot{col + i*w, row, w, h})
								}
							}
							lift(all)
							score := grow(all, wide) * 12
							for _, t := range tiles { // about 6 by 3 reads best
								score += 2*max(0, 5-t.W)*2 + 3*max(0, 3-t.H)*2 + max(0, t.W-7) + max(0, t.H-3)
							}
							if score < bestScore {
								bestScore, best = score, nil
								for _, p := range all {
									best = append(best, p.spot())
								}
							}
						}
					}
				}
			}
		}
	}
	if best == nil { // no room at all on the first screen
		for i, p := range all {
			p.moveTo(start[i])
		}
		var others []Panel
		for _, p := range rest {
			others = append(others, *p)
		}
		for _, t := range tiles {
			t.W, t.H = 6, 3
			place(t, others)
			others = append(others, *t)
		}
		return
	}
	for i, p := range all {
		p.moveTo(best[i])
	}
	if boardOf(all).blank() > gridCols*gridRows/2 { // hardly anything left: line it up from the top
		var done []Panel
		for i, p := range append(slices.Clone(tiles), rest...) {
			if i < len(tiles) {
				p.W, p.H = 8, 4
			}
			place(p, done)
			done = append(done, *p)
		}
	}
}

// lift moves panels from below the first screen up if they fit there now.
func lift(ps []*Panel) {
	for _, p := range ps {
		if p.Row+p.H-1 <= gridRows {
			continue
		}
		b := &board{}
		for _, q := range ps {
			if q != p {
				b.take(q)
			}
		}
		func() {
			for row := 1; row+p.H-1 <= gridRows; row++ {
				for col := 1; col+p.W-1 <= gridCols; col++ {
					if b.free(col, row, p.W, p.H) {
						p.Col, p.Row = col, row
						return
					}
				}
			}
		}()
	}
}

// ---- inside a tile ----

func fewBars(p Panel) bool {
	return p.Type == "meters" && len(p.Metrics) < 4 && !strings.Contains(strings.Join(p.Metrics, " "), "*")
}

func setInside(ps []Panel, tile string) {
	var in []*Panel
	known := 0
	for i := range ps {
		if p := &ps[i]; p.In == tile {
			in = append(in, p)
			if s, ok := p.Spots["in "+tile]; ok {
				p.moveTo(s)
				known++
			} else {
				p.Row = 0
			}
		}
	}
	if known == len(in) {
		settle(in)
		return
	}
	if known > 0 { // a newcomer takes blank space if there is some, so an own arrangement survives
		var done []Panel
		for _, p := range in {
			if p.Row > 0 {
				done = append(done, *p)
			}
		}
		ok := true
		for _, p := range in {
			if p.Row == 0 {
				p.W, p.H = 0, 0
				if ok = ok && fitBlank(p, done, 4, 12, 4, 12); !ok {
					break
				}
				done = append(done, *p)
			}
		}
		if ok {
			return
		}
	}
	spreadInside(in)
}

// spreadInside spreads panels over a tile's own grid: lists get tall columns on the right, numbers and
// charts share the left in two rows.
func spreadInside(in []*Panel) {
	var wide, tall []*Panel
	for _, p := range in {
		switch {
		case p.Type == "meters", p.Type == "services" || p.Type == "containers" || p.Type == "amp":
			tall = append(tall, p)
		default:
			wide = append(wide, p)
		}
	}
	weigh := func(p *Panel) int {
		if fewBars(*p) {
			return 5
		}
		return map[string]int{"meters": 7, "services": 6, "amp": 7, "containers": 9}[p.Type]
	}
	order := []string{"meters", "services", "amp", "containers"}
	slices.SortStableFunc(tall, func(a, b *Panel) int { return slices.Index(order, a.Type) - slices.Index(order, b.Type) })
	if len(tall) > 5 || len(wide) > 0 && len(tall) > 2 {
		wide, tall = append(wide, tall...), nil
	}
	left := 0
	if len(wide) > 0 {
		left = max(8, gridCols-7*len(tall))
		if len(wide) > 2 {
			left = max(12, left)
		}
		if len(tall) == 0 {
			left = gridCols
		}
		rows := 1
		if len(wide) > 1 {
			rows = 2
		}
		for (len(wide)+rows-1)/rows*4 > left && rows < 6 {
			rows++
		}
		spread(wide, 1, left, rows)
	}
	if len(tall) == 0 {
		return
	}
	total, sum, col := gridCols-left, 0, left+1
	for _, p := range tall {
		sum += weigh(p)
	}
	for i, p := range tall {
		w := total * weigh(p) / sum
		if i == len(tall)-1 {
			w = gridCols - col + 1
		}
		p.moveTo(Spot{col, 1, w, gridRows})
		col += w
	}
}

func spread(ps []*Panel, col, width, rows int) {
	h, at := gridRows/rows, 0
	for r := range rows {
		n := (len(ps) - at + rows - r - 1) / (rows - r)
		c := col
		for i := range n {
			w := (col+width-c)/(n-i) + min(1, (col+width-c)%(n-i))
			ps[at].moveTo(Spot{c, 1 + r*h, w, h})
			c += w
			at++
		}
	}
}

// ---- the OSRS panel behind its button ----

// setOnButton hides the OSRS panel until its button is pressed, or gives it its place back. What is
// there by then stays, and the panel goes to a free spot.
func setOnButton(ps []Panel, on bool) []Panel {
	for i := range ps {
		p := &ps[i]
		if p.Type != "osrs" || on == (p.In == onButton) {
			continue
		}
		if p.In = ""; on {
			p.In = onButton
		} else if slices.ContainsFunc(ps, func(q Panel) bool { return q.ID != p.ID && overlaps(*p, q) }) {
			place(p, ps)
		}
	}
	return ps
}

// ---- changes from outside ----

func (a *App) postTiles(r *http.Request) (any, error) {
	var want []TileWant
	if json.NewDecoder(r.Body).Decode(&want) != nil || len(want) == 0 || len(want) > maxTiles {
		return nil, errors.New("couldn't read that")
	}
	return nil, a.changeTiles(want)
}

func (a *App) changeTiles(want []TileWant) error {
	if err := a.changePanels(func(ps []Panel) ([]Panel, error) { return setTiles(ps, want) }); err != nil {
		return err
	}
	return a.tilesSeen()
}

// tilesSeen ends the one-time offer to fold panels.
func (a *App) tilesSeen() error {
	if a.config().TilesSeen {
		return nil
	}
	return a.changeConfig(func(c *Config) error { c.TilesSeen = true; return nil })
}

// withoutPanel removes a panel. A tile gives its panels back first, and one that lost its last
// panel goes too.
func withoutPanel(ps []Panel, id string) ([]Panel, error) {
	i := indexPanel(ps, id)
	if i < 0 {
		return nil, errors.New("no panel with that id")
	}
	if p := ps[i]; p.isFolded() || p.In != "" && p.In != onButton && !p.isTile() && len(ps[indexPanel(ps, p.In)].Panels) == 1 {
		t := p
		if !p.isTile() {
			t = ps[indexPanel(ps, p.In)]
		}
		var err error
		if ps, err = setTiles(ps, []TileWant{{t.ID, t.Title, false, t.Panels}}); err != nil {
			return nil, err
		}
		if t.ID != id {
			ps = slices.Delete(ps, indexPanel(ps, t.ID), indexPanel(ps, t.ID)+1)
		}
		i = indexPanel(ps, id)
	}
	ps = slices.Delete(ps, i, i+1)
	for i := range ps {
		if slices.Contains(ps[i].Panels, id) {
			ps[i].Panels = slices.DeleteFunc(slices.Clone(ps[i].Panels), func(x string) bool { return x == id })
		}
	}
	return ps, nil
}

func tileTool(rw obj) obj {
	return obj{"name": "set_tile", "annotations": rw,
		"description": "Fold panels into one tile, or unfold them. The user presses a folded tile to open its panels over everything but the music player. The tile shows live numbers for them and turns orange when a service or container is down or a drive is filling up. " +
			"Unfolded, the dashboard goes back to the open layout, which is kept as it was. The first time, the remaining panels grow to fill the space. Leave a field out to keep it. Suggested tiles: pc-tile and server-tile.",
		"inputSchema": schema(obj{
			"id":     str("Tile id, e.g. pc-tile"),
			"title":  str("Name on the tile"),
			"panels": obj{"type": "array", "items": obj{"type": "string"}, "description": "Ids of the panels in it. The media, mixer, game and osrs panels can't be in a tile"},
			"folded": obj{"type": "boolean", "description": "true to fold, false to show the panels on the dashboard"},
		}, "id")}
}

func (a *App) setTileTool(args json.RawMessage) (string, error) {
	var in struct {
		ID, Title *string
		Panels    []string
		Folded    *bool
	}
	if json.Unmarshal(args, &in) != nil || in.ID == nil {
		return "", errors.New("bad arguments")
	}
	a.mu.Lock()
	choices := tileChoices(a.cfg.Panels)
	a.mu.Unlock()
	w := TileWant{ID: *in.ID, Folded: true}
	if i := slices.IndexFunc(choices, func(t TileWant) bool { return t.ID == w.ID }); i >= 0 {
		w = choices[i]
		w.Folded = w.Folded || in.Folded == nil && in.Title == nil && in.Panels == nil
	}
	if in.Title != nil {
		w.Title = *in.Title
	}
	if in.Panels != nil {
		w.Panels = in.Panels
	}
	if in.Folded != nil {
		w.Folded = *in.Folded
	}
	if err := a.changeTiles([]TileWant{w}); err != nil {
		return "", err
	}
	if !w.Folded {
		return fmt.Sprintf("%s is unfolded: its panels are on the dashboard.", w.Title), nil
	}
	return fmt.Sprintf("%s is folded, with %s in it.", w.Title, strings.Join(w.Panels, ", ")), nil
}
