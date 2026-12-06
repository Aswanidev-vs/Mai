//go:build windows

// Layered-window presentation: Vulkan renders offscreen, the frame is copied
// into a top-down 32-bit DIB section, and UpdateLayeredWindow composites it
// with per-pixel alpha. Fully transparent pixels pass mouse input through to
// the window below without WS_EX_TRANSPARENT, and no D3D interop is needed.
package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	gdi32                = syscall.NewLazyDLL("gdi32.dll")
	pCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	pCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	pSelectObject        = gdi32.NewProc("SelectObject")
	pUpdateLayeredWindow = user32.NewProc("UpdateLayeredWindow")
)

const (
	biRGB        = 0
	dibRGBColors = 0
	ulwAlpha     = 2
	acSrcOver    = 0
	acSrcAlpha   = 1
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type sizeStruct struct{ Cx, Cy int32 }

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

// dibSurface owns the memory DC and DIB that back a layered window.
type dibSurface struct {
	hdc     uintptr
	hBitmap uintptr
	bits    unsafe.Pointer
	width   int
	height  int
}

func newDIBSurface(width, height int) (*dibSurface, error) {
	bi := bitmapInfo{Header: bitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:       int32(width),
		Height:      -int32(height), // negative = top-down rows, same order as Vulkan readback
		Planes:      1,
		BitCount:    32,
		Compression: biRGB,
	}}
	var bits unsafe.Pointer
	hBitmap, _, err := pCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBitmap == 0 || bits == nil {
		return nil, fmt.Errorf("CreateDIBSection: %v", err)
	}
	hdc, _, err := pCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC: %v", err)
	}
	if r, _, err := pSelectObject.Call(hdc, hBitmap); r == 0 {
		return nil, fmt.Errorf("SelectObject: %v", err)
	}
	return &dibSurface{hdc: hdc, hBitmap: hBitmap, bits: bits, width: width, height: height}, nil
}

// present converts BGRA (straight alpha, top-down) into the premultiplied
// alpha the layered window expects and pushes it to the window, keeping the
// window's current position (physics and dragging may move it).
func (d *dibSurface) present(window *nativeWindow) func(raw []byte, w, h uint32) error {
	return func(raw []byte, w, h uint32) error {
		if int(w) != d.width || int(h) != d.height {
			return fmt.Errorf("present size %dx%d does not match DIB %dx%d", w, h, d.width, d.height)
		}
		// Work a whole pixel at a time: the overlay is mostly fully
		// transparent, so the alpha==0 and alpha==255 fast paths cover nearly
		// every pixel and only silhouette edges pay for the multiply.
		src := unsafe.Slice((*uint32)(unsafe.Pointer(&raw[0])), len(raw)/4)
		dst := unsafe.Slice((*uint32)(d.bits), len(raw)/4)
		for i, p := range src {
			a := p >> 24
			switch a {
			case 0:
				dst[i] = 0
			case 255:
				dst[i] = p
			default:
				// Little-endian 0xAARRGGBB: byte 0 is B, 1 is G, 2 is R.
				dst[i] = a<<24 |
					premul8((p>>16)&0xFF, a)<<16 |
					premul8((p>>8)&0xFF, a)<<8 |
					premul8(p&0xFF, a)
			}
		}
		wr := window.windowRect()
		ptDst := point{X: wr.Left, Y: wr.Top}
		size := sizeStruct{Cx: int32(w), Cy: int32(h)}
		ptSrc := point{}
		blend := blendFunction{BlendOp: acSrcOver, SourceConstantAlpha: 255, AlphaFormat: acSrcAlpha}
		r, _, err := pUpdateLayeredWindow.Call(
			window.HWnd, 0,
			uintptr(unsafe.Pointer(&ptDst)), uintptr(unsafe.Pointer(&size)),
			d.hdc, uintptr(unsafe.Pointer(&ptSrc)),
			0, uintptr(unsafe.Pointer(&blend)), ulwAlpha,
		)
		if r == 0 {
			return fmt.Errorf("UpdateLayeredWindow: %v", err)
		}
		return nil
	}
}

// premul8 returns round(c*a/255) exactly, without a division.
func premul8(c, a uint32) uint32 {
	t := c*a + 128
	return (t + (t >> 8)) >> 8
}
