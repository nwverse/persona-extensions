package rig

import (
	"encoding/binary"
	"image"
	"math"
)

const spacing = 7

type vec struct{ x, y float32 }
type basis struct {
	roll                          vec
	head, yaw, breath, body, hair float32
}
type bump struct {
	center, move vec
	radius       float32
}
type grid struct {
	w, h, n       int
	edges         [4]bool
	margin        float64
	fields        []basis
	nodes, points []vec
	deform        map[string][]bump
}

func smoothWeight(v float64) float64 { t := min(1., max(0., v)); return t * t * (3 - 2*t) }
func (g *grid) pin(x, y int) float64 {
	d := max(g.w, g.h)
	for i, v := range [4]int{x, y, g.w - 1 - x, g.h - 1 - y} {
		if g.edges[i] {
			d = min(d, v)
		}
	}
	return smoothWeight(float64(d) / g.margin)
}
func reflectEdge(x, n int) int {
	if x < 0 {
		return -x
	}
	if x >= n {
		return 2*n - 2 - x
	}
	return x
}
func region(p *Pack, r Doc, x, y float64) float64 {
	if r == nil {
		return 0
	}
	if name, ok := r["mask"].(string); ok {
		m := p.Images[name]
		var sum float64
		for j := -3; j <= 3; j++ {
			for i := -3; i <= 3; i++ {
				sum += maskPixel(m, reflectEdge(min(int(x), p.W-1)+i, p.W), reflectEdge(min(int(y), p.H-1)+j, p.H))
			}
		}
		return sum / 49
	}
	dist := 0.
	if a := r["ellipse"]; a != nil {
		dx, dy := x-coord(a, 0), y-coord(a, 1)
		u := math.Hypot(dx/coord(a, 2), dy/coord(a, 3))
		if u > 1 {
			dist = math.Hypot(dx, dy) * (1 - 1/u)
		}
	} else {
		a := r["rect"]
		dx, dy := x-coord(a, 0), y-coord(a, 1)
		dist = math.Hypot(max(-dx, dx-coord(a, 2), 0), max(-dy, dy-coord(a, 3), 0))
	}
	if dist == 0 {
		return 1
	}
	return 1 - smoothWeight(dist/realNum(r["feather"]))
}
func newGrid(p *Pack) *grid {
	rig := obj(p.Spec["rig"])
	nx, ny := coord(rig["neck"], 0), coord(rig["neck"], 1)
	head := obj(rig["head"])
	breath := obj(rig["breath"])
	ground := float64(p.H)
	if breath["ground"] != nil {
		ground = realNum(breath["ground"])
	}
	g := &grid{w: p.W, h: p.H, n: (p.W+spacing-2)/spacing + 1, margin: max(1., realNum(rig["pin_margin"])), edges: [4]bool{true, true, true, true}, deform: map[string][]bump{}}
	for i, v := range list(rig["pin_edges"]) {
		g.edges[i] = v == true
	}
	count := g.n * ((p.H+spacing-2)/spacing + 1)
	g.fields = make([]basis, count)
	g.nodes = make([]vec, count)

	regions := obj(rig["regions"])
	for k := range count {
		ix, iy := k%g.n*spacing, k/g.n*spacing
		x, y := float64(ix), float64(iy)
		pin := g.pin(ix, iy)
		weight := func(name string) float64 { return region(p, obj(regions[name]), x, y) * pin }
		wh := weight("head")
		wb := max(wh, weight("body"))
		profile := min(1., max(0., (ground-y)/max(1., ground-ny)))
		g.fields[k] = basis{vec{float32((ny - y) * wh), float32((x - nx) * wh)}, float32(wh), float32(realNum(head["turn_px"])*wh + realNum(head["face_turn_px"])*weight("face")), float32(realNum(breath["amp_px"]) * profile * wb), float32(wb), float32(weight("hair"))}
	}
	pair := func(v any) vec { return vec{float32(coord(v, 0)), float32(coord(v, 1))} }
	for name, points := range obj(rig["deformers"]) {
		for _, v := range list(points) {
			pt := obj(v)
			g.deform[name] = append(g.deform[name], bump{pair(pt["at"]), pair(pt["move"]), float32(realNum(pt["radius"]))})
		}
	}
	return g
}
func (g *grid) apply(dst, src *image.NRGBA, s State) {
	roll, pitch, yaw, breath := float32(s.HeadRoll*math.Pi/180), float32(s.HeadPitch-s.HeadLift), float32(s.HeadYaw), float32(-s.Breath)
	if roll == 0 && pitch == 0 && yaw == 0 && breath == 0 && s.Shift == [2]float64{} && s.HairLag == [2]float64{} && len(s.Deform) == 0 {
		copy(dst.Pix, src.Pix)
		return
	}
	for i, b := range g.fields {
		g.nodes[i] = vec{float32(i%g.n*spacing) - (b.roll.x*roll + b.yaw*yaw + b.body*float32(s.Shift[0]) + b.hair*float32(s.HairLag[0])), float32(i/g.n*spacing) - (b.roll.y*roll + b.head*pitch + b.breath*breath + b.body*float32(s.Shift[1]) + b.hair*float32(s.HairLag[1]))}
	}
	// Local deformations need full-resolution fields, otherwise we can
	// rasterize directly from the coarse grid and keep the working set small.
	if len(s.Deform) == 0 {
		g.drawCells(dst.Pix, src.Pix)
		return
	}
	if g.points == nil {
		g.points = make([]vec, g.w*g.h)
	}
	// Upsample the displacement grid with the same centre alignment as
	// resizing by seven and removing a three-pixel border.
	for y := range g.h {
		v := float32(y%spacing) / spacing
		start := (y / spacing) * g.n
		next := min(start+g.n, len(g.nodes)-g.n)
		line := g.points[y*g.w:][:g.w]
		var prev vec
		for j := range g.n {
			a, b := g.nodes[start+j], g.nodes[next+j]
			cur := vec{a.x*(1-v) + b.x*v, a.y*(1-v) + b.y*v}
			if j > 0 {
				for t := 0; t < spacing; t++ {
					x := (j-1)*spacing + t
					if x >= g.w {
						break
					}
					u := float32(t) / spacing
					line[x] = vec{prev.x*(1-u) + cur.x*u, prev.y*(1-u) + cur.y*u}
				}
			}
			prev = cur
		}
		if (g.w-1)%spacing == 0 {
			line[g.w-1] = prev
		}
	}
	for name, weight := range s.Deform {
		if weight == 0 {
			continue
		}
		for _, b := range g.deform[name] {
			cx, cy, r := b.center.x, b.center.y, b.radius
			for y := max(0, int(cy-r)); y < min(g.h, int(cy+r)+2); y++ {
				dy := float32(y) - cy
				for x := max(0, int(cx-r)); x < min(g.w, int(cx+r)+2); x++ {
					dx := float32(x) - cx
					q := 1 - (dx*dx+dy*dy)/(r*r)
					if q <= 0 {
						continue
					}
					k := q * q * float32(weight*g.pin(x, y))
					m := &g.points[y*g.w+x]
					m.x -= k * b.move.x
					m.y -= k * b.move.y
				}
			}
		}
	}
	if g.edges[2] {
		for y := range g.h {
			g.points[(y+1)*g.w-1] = vec{float32(g.w - 1), float32(y)}
		}
	}
	if g.edges[3] {
		for x := range g.w {
			g.points[(g.h-1)*g.w+x] = vec{float32(x), float32(g.h - 1)}
		}
	}
	remap(dst.Pix, src.Pix, g.points, g.w, g.h)
}

// Each lane has 20 bits: an 8-bit sample times a 10-bit bilinear
// weight, plus rounding, fits without carrying into the next channel.
func lanes(b []byte) uint64 {
	c := uint64(binary.LittleEndian.Uint32(b))
	return (c & 255) | ((c & 0xff00) << 12) | ((c & 0xff0000) << 24)
}
func remap(dst, src []byte, points []vec, w, h int) {
	for i, p := range points {
		samplePixel(dst, src, p, w, h, i)
	}
}
func samplePixel(dst, src []byte, p vec, w, h, i int) {
	x := max(0, min((w-1)*32, int(p.x*32+.5)))
	y := max(0, min((h-1)*32, int(p.y*32+.5)))
	ix, iy := x>>5, y>>5
	a := (iy*w + ix) * 4
	b := a + 4
	c := a + w*4
	if ix == w-1 {
		b = a
	}
	if iy == h-1 {
		c = a
	}
	d := c + (b - a)
	u, v := uint64(x&31), uint64(y&31)
	top := lanes(src[a:])*(32-u) + lanes(src[b:])*u
	bottom := lanes(src[c:])*(32-u) + lanes(src[d:])*u
	rgb := (top*(32-v) + bottom*v + 512*(1+1<<20+1<<40)) >> 10
	binary.LittleEndian.PutUint32(dst[4*i:], uint32(rgb&255|(rgb>>12)&0xff00|(rgb>>24)&0xff0000)|0xff000000)
}

// A bilinear mesh cell samples inside the bounding box of its four
// control points. If the entire footprint is one colour, including all
// interpolation neighbours, no pixel in that cell needs a lookup.
func (g *grid) drawCells(dst, src []byte) {
	for row := 0; row+1 < len(g.nodes)/g.n; row++ {
		y := row * spacing
		h := min(spacing, g.h-y)
		if row+2 == len(g.nodes)/g.n {
			h = g.h - y
		}
		for col := 0; col+1 < g.n; col++ {
			x := col * spacing
			w := min(spacing, g.w-x)
			if col+2 == g.n {
				w = g.w - x
			}
			i := row*g.n + col
			a, b, c, d := g.nodes[i], g.nodes[i+1], g.nodes[i+g.n], g.nodes[i+g.n+1]
			if w == spacing && h == spacing && x+w < g.w && y+h < g.h && g.flat(dst, src, x, y, a, b, c, d) {
				continue
			}
			for j := range h {
				v := float32(j) / spacing
				l := vec{a.x*(1-v) + c.x*v, a.y*(1-v) + c.y*v}
				r := vec{b.x*(1-v) + d.x*v, b.y*(1-v) + d.y*v}
				for t := range w {
					u := float32(t) / spacing
					p := vec{l.x*(1-u) + r.x*u, l.y*(1-u) + r.y*u}
					if (g.edges[2] && x+t == g.w-1) || (g.edges[3] && y+j == g.h-1) {
						p = vec{float32(x + t), float32(y + j)}
					}
					samplePixel(dst, src, p, g.w, g.h, (y+j)*g.w+x+t)
				}
			}
		}
	}
}
func (g *grid) flat(dst, src []byte, x, y int, a, b, c, d vec) bool {
	left := max(0, int(min(a.x, b.x, c.x, d.x))-1)
	right := min(g.w, int(max(a.x, b.x, c.x, d.x))+2)
	top := max(0, int(min(a.y, b.y, c.y, d.y))-1)
	bottom := min(g.h, int(max(a.y, b.y, c.y, d.y))+2)
	if right-left < 2 || bottom <= top || right-left > 20 || bottom-top > 20 {
		return false
	}
	start := (top*g.w + left) * 4
	pixel := binary.LittleEndian.Uint32(src[start:])
	twice := uint64(pixel) * 0x100000001
	for j := top; j < bottom; j++ {
		line := src[(j*g.w+left)*4 : (j*g.w+right)*4]
		for k := 0; k <= len(line)-8; k += 8 {
			if binary.LittleEndian.Uint64(line[k:]) != twice {
				return false
			}
		}
		if binary.LittleEndian.Uint32(line[len(line)-4:]) != pixel {
			return false
		}
	}
	for j := y; j < y+spacing; j++ {
		line := dst[(j*g.w+x)*4:][:28]
		binary.LittleEndian.PutUint64(line, twice)
		binary.LittleEndian.PutUint64(line[8:], twice)
		binary.LittleEndian.PutUint64(line[16:], twice)
		binary.LittleEndian.PutUint32(line[24:], pixel)
	}
	return true
}
