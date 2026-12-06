//go:build windows

// Minimal Win32 window used by the native companion renderer. Only the
// message plumbing the renderer needs is wrapped; everything else stays in the
// design document until the interaction phases.
package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW = user32.NewProc("RegisterClassExW")
	pCreateWindowExW  = user32.NewProc("CreateWindowExW")
	pShowWindow       = user32.NewProc("ShowWindow")
	pUpdateWindow     = user32.NewProc("UpdateWindow")
	pPeekMessageW     = user32.NewProc("PeekMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessageW = user32.NewProc("DispatchMessageW")
	pDefWindowProcW   = user32.NewProc("DefWindowProcW")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pPostQuitMessage  = user32.NewProc("PostQuitMessage")
	pGetClientRect    = user32.NewProc("GetClientRect")
	pAdjustWindowRect = user32.NewProc("AdjustWindowRect")
	pLoadCursorW      = user32.NewProc("LoadCursorW")
	pBeginPaint       = user32.NewProc("BeginPaint")
	pEndPaint         = user32.NewProc("EndPaint")
	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsExTopmost        = 0x00000008
	swShow             = 5
	swHide             = 0
	pmRemove           = 0x0001
	cwUseDefault       = 0x80000000

	wmDestroy    = 0x0002
	wmSize       = 0x0005
	wmPaint      = 0x000F
	wmClose      = 0x0010
	wmEraseBkgnd = 0x0014
	wmMouseMove  = 0x0200
	wmLButtonDn  = 0x0201
	wmLButtonUp  = 0x0202
	wmRButtonDn  = 0x0204
	wmNcHitTest  = 0x0084
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }

// paintStruct matches PAINTSTRUCT { hdc, fErase, rcPaint, fRestore, fIncUpdate, rgbReserved[32] }.
type paintStruct struct {
	HDC         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

// nativeWindow owns one HWND and the input state the renderer reads.
type nativeWindow struct {
	HWnd      uintptr
	Width     int32
	Height    int32
	Running   bool
	Resized   bool
	MouseX    int32
	MouseY    int32
	MouseDown bool
	RightDown bool
}

var (
	theWindow  *nativeWindow
	wndProcPtr uintptr
	className  = "MaiNativeCompanion"
)

func newWindow(title string, width, height int32, visible bool, x, y int32) (*nativeWindow, error) {
	hInstance, _, _ := pGetModuleHandleW.Call(0)
	cursor, _, _ := pLoadCursorW.Call(0, 32512) // IDC_ARROW

	class := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         0x0002 | 0x0001, // CS_HREDRAW | CS_VREDRAW
		LpfnWndProc:   wndProcPtr,
		HInstance:     hInstance,
		HCursor:       cursor,
		LpszClassName: utf16Ptr(className),
	}
	if r, _, err := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&class))); r == 0 {
		return nil, fmt.Errorf("RegisterClassExW: %v", err)
	}

	// Size the outer window so the client area is width x height.
	wr := rect{0, 0, width, height}
	pAdjustWindowRect.Call(uintptr(unsafe.Pointer(&wr)), wsOverlappedWindow, 0)
	style := uintptr(wsOverlappedWindow)
	if visible {
		style |= wsVisible
	}
	px, py := uintptr(cwUseDefault), uintptr(cwUseDefault)
	if x >= 0 {
		px = uintptr(x)
	}
	if y >= 0 {
		py = uintptr(y)
	}
	hwnd, _, err := pCreateWindowExW.Call(
		wsExTopmost, uintptr(unsafe.Pointer(utf16Ptr(className))), uintptr(unsafe.Pointer(utf16Ptr(title))),
		style, px, py,
		uintptr(wr.Right-wr.Left), uintptr(wr.Bottom-wr.Top),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("CreateWindowExW: %v", err)
	}
	w := &nativeWindow{
		HWnd:    hwnd,
		Width:   width,
		Height:  height,
		Running: true,
	}
	theWindow = w
	if visible {
		pShowWindow.Call(hwnd, swShow)
		pUpdateWindow.Call(hwnd)
	}
	return w, nil
}

func (w *nativeWindow) pollEvents() bool {
	var m msg
	for {
		r, _, _ := pPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
		if r == 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	if w.Resized {
		w.Resized = false
		var cr rect
		pGetClientRect.Call(w.HWnd, uintptr(unsafe.Pointer(&cr)))
		if cr.Right > 0 && cr.Bottom > 0 {
			w.Width, w.Height = cr.Right, cr.Bottom
		}
	}
	return w.Running
}

func (w *nativeWindow) destroy() {
	if w.HWnd != 0 {
		pDestroyWindow.Call(w.HWnd)
		w.HWnd = 0
	}
}

func windowProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	w := theWindow
	switch message {
	case wmDestroy:
		if w != nil {
			w.Running = false
		}
		pPostQuitMessage.Call(0)
		return 0
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmSize:
		if w != nil {
			w.Resized = true
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		// Must validate the update region or Windows re-posts WM_PAINT
		// forever and the render loop never gets to run.
		var ps paintStruct
		pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmMouseMove:
		if w != nil {
			w.MouseX = int32(int16(lParam & 0xFFFF))
			w.MouseY = int32(int16((lParam >> 16) & 0xFFFF))
		}
		return 0
	case wmLButtonDn:
		if w != nil {
			w.MouseDown = true
		}
		return 0
	case wmLButtonUp:
		if w != nil {
			w.MouseDown = false
		}
		return 0
	case wmRButtonDn:
		if w != nil {
			w.RightDown = true
		}
		return 0
	case wmNcHitTest:
		// The whole window is interactive for now. Selective per-pixel hit
		// testing arrives with the transparent presentation phase.
		return 1 // HTCLIENT
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func utf16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}

func init() {
	wndProcPtr = syscall.NewCallback(windowProc)
}
