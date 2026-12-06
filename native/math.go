package main

import "math"

// mat4 is a column-major 4x4 matrix, matching HLSL's default cbuffer layout.
type mat4 [16]float32

func identity4() mat4 {
	var m mat4
	m[0], m[5], m[10], m[15] = 1, 1, 1, 1
	return m
}

func mul4(a, b mat4) mat4 {
	var m mat4
	for c := 0; c < 4; c++ {
		for r := 0; r < 4; r++ {
			var s float32
			for k := 0; k < 4; k++ {
				s += a[k*4+r] * b[c*4+k]
			}
			m[c*4+r] = s
		}
	}
	return m
}

func translation4(x, y, z float32) mat4 {
	m := identity4()
	m[12], m[13], m[14] = x, y, z
	return m
}

func rotationX4(a float32) mat4 {
	m := identity4()
	c, s := float32(math.Cos(float64(a))), float32(math.Sin(float64(a)))
	m[5], m[6], m[9], m[10] = c, s, -s, c
	return m
}

func rotationY4(a float32) mat4 {
	m := identity4()
	c, s := float32(math.Cos(float64(a))), float32(math.Sin(float64(a)))
	m[0], m[2], m[8], m[10] = c, -s, s, c
	return m
}

// perspective4 is a right-handed Vulkan projection (z in [0,1], Y flipped to
// match Vulkan's NDC where +Y points down).
func perspective4(fovy, aspect, near, far float32) mat4 {
	var m mat4
	f := 1 / float32(math.Tan(float64(fovy)/2))
	m[0] = f / aspect
	m[5] = -f
	m[10] = far / (near - far)
	m[11] = -1
	m[14] = (far * near) / (near - far)
	return m
}
