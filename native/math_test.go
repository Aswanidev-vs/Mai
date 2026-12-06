package main

import (
	"math"
	"testing"
)

// transform applies a column-major mat4 to a point and returns NDC.
func transform(m mat4, x, y, z float32) (float32, float32, float32) {
	cx := m[0]*x + m[4]*y + m[8]*z + m[12]
	cy := m[1]*x + m[5]*y + m[9]*z + m[13]
	cz := m[2]*x + m[6]*y + m[10]*z + m[14]
	cw := m[3]*x + m[7]*y + m[11]*z + m[15]
	return cx / cw, cy / cw, cz / cw
}

func TestCubeMVPStaysOnScreen(t *testing.T) {
	proj := perspective4(float32(math.Pi)/3, 640.0/480.0, 0.1, 100)
	view := translation4(0, 0, -4)
	model := mul4(rotationY4(0.6), rotationX4(0.3))
	mvp := mul4(proj, mul4(view, model))

	verts, _ := cubeGeometry()
	for _, v := range verts {
		x, y, z := transform(mvp, v.Pos[0], v.Pos[1], v.Pos[2])
		if x < -1 || x > 1 || y < -1 || y > 1 {
			t.Fatalf("vertex %v maps outside NDC: (%f, %f)", v.Pos, x, y)
		}
		if z < 0 || z > 1 {
			t.Fatalf("vertex %v has depth %f outside [0,1]", v.Pos, z)
		}
	}
}
