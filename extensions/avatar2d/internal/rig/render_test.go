package rig

import (
	"bytes"
	"image"
	"math/rand"
	"testing"
)

// Compare the flat-cell fast path to the full displacement map, including
// dimensions whose final pixel lies exactly on a mesh node.
func TestGridFastPath(t *testing.T) {
	for _, size := range []image.Point{{X: 64, Y: 64}, {X: 112, Y: 96}, {X: 512, Y: 128}} {
		w, h := size.X, size.Y
		p := &Pack{W: w, H: h, Spec: Doc{"rig": Doc{"regions": Doc{"head": Doc{"ellipse": []any{32., 28., 23., 34.}, "feather": 18.}}, "head": Doc{"turn_px": 3.}, "neck": []any{30., 45.}, "pin_margin": 7.}}}
		g := newGrid(p)
		src := surface(w, h)
		a, b := surface(w, h), surface(w, h)
		rng := rand.New(rand.NewSource(81))
		for i := range w * h {
			c := src.Pix[i*4:]
			c[3] = 255
			if i%w > w/2 || i%43 == 4 {
				c[0], c[1], c[2] = byte(rng.Intn(256)), 196, 22
			}
		}
		for _, yaw := range []float64{-.8, 0., .55, 1.} {
			s := State{HeadRoll: 3, HeadYaw: yaw, Shift: [2]float64{.9, -.3}}
			g.apply(a, src, s)
			s.Deform = map[string]float64{"unused": 1}
			g.apply(b, src, s)
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Fatalf("fast path changed pixels at %dx%d, yaw %g", w, h, yaw)
			}
		}
	}
}
