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
	wsPopup            = 0x80000000
	wsVisible          = 0x10000000
	wsExTopmost        = 0x00000008
	wsExToolWindow     = 0x00000080
	wsExLayered        = 0x00080000
	wsExNoActivate     = 0x08000000
	swShow             = 5
	swShowNoActivate   = 4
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

// windowConfig describes the Win32 window to create.
type windowConfig struct {
	Title         string
	Width, Height int32
	Visible       bool
	Layered       bool // transparent overlay: WS_POPUP + WS_EX_LAYERED/TOOLWINDOW/NOACTIVATE
	X, Y          int32
}

func newWindow(cfg windowConfig) (*nativeWindow, error) {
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

	style := uintptr(wsOverlappedWindow)
	exStyle := uintptr(wsExTopmost)
	outerW, outerH := cfg.Width, cfg.Height
	if cfg.Layered {
		// A layered popup has no frame: UpdateLayeredWindow owns its position
		// and size, and WS_EX_NOACTIVATE keeps Mai from stealing focus.
		style = wsPopup
		exStyle |= wsExLayered | wsExToolWindow | wsExNoActivate
	} else {
		// Size the outer window so the client area is width x height.
		wr := rect{0, 0, cfg.Width, cfg.Height}
		pAdjustWindowRect.Call(uintptr(unsafe.Pointer(&wr)), wsOverlappedWindow, 0)
		outerW, outerH = wr.Right-wr.Left, wr.Bottom-wr.Top
	}
	if cfg.Visible {
		style |= wsVisible
	}
	px, py := uintptr(cwUseDefault), uintptr(cwUseDefault)
	if cfg.X >= 0 {
		px = uintptr(cfg.X)
	}
	if cfg.Y >= 0 {
		py = uintptr(cfg.Y)
	}
	hwnd, _, err := pCreateWindowExW.Call(
		exStyle, uintptr(unsafe.Pointer(utf16Ptr(className))), uintptr(unsafe.Pointer(utf16Ptr(cfg.Title))),
		style, px, py,
		uintptr(outerW), uintptr(outerH),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("CreateWindowExW: %v", err)
	}
	w := &nativeWindow{
		HWnd:    hwnd,
		Width:   cfg.Width,
		Height:  cfg.Height,
		Running: true,
	}
	theWindow = w
	if cfg.Visible {
		if cfg.Layered {
			// UpdateLayeredWindow supplies the content; show without focus.
			pShowWindow.Call(hwnd, swShowNoActivate)
		} else {
			pShowWindow.Call(hwnd, swShow)
			pUpdateWindow.Call(hwnd)
		}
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
