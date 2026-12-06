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

	pRegisterClassExW              = user32.NewProc("RegisterClassExW")
	pCreateWindowExW               = user32.NewProc("CreateWindowExW")
	pShowWindow                    = user32.NewProc("ShowWindow")
	pUpdateWindow                  = user32.NewProc("UpdateWindow")
	pPeekMessageW                  = user32.NewProc("PeekMessageW")
	pTranslateMessage              = user32.NewProc("TranslateMessage")
	pDispatchMessageW              = user32.NewProc("DispatchMessageW")
	pDefWindowProcW                = user32.NewProc("DefWindowProcW")
	pDestroyWindow                 = user32.NewProc("DestroyWindow")
	pPostQuitMessage               = user32.NewProc("PostQuitMessage")
	pGetClientRect                 = user32.NewProc("GetClientRect")
	pAdjustWindowRect              = user32.NewProc("AdjustWindowRect")
	pLoadCursorW                   = user32.NewProc("LoadCursorW")
	pBeginPaint                    = user32.NewProc("BeginPaint")
	pEndPaint                      = user32.NewProc("EndPaint")
	pScreenToClient                = user32.NewProc("ScreenToClient")
	pClientToScreen                = user32.NewProc("ClientToScreen")
	pSendMessageW                  = user32.NewProc("SendMessageW")
	pSetCursorPos                  = user32.NewProc("SetCursorPos")
	pGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pSystemParametersInfoW         = user32.NewProc("SystemParametersInfoW")
	pGetCursorPos                  = user32.NewProc("GetCursorPos")
	pGetWindowRect                 = user32.NewProc("GetWindowRect")
	pSetWindowPos                  = user32.NewProc("SetWindowPos")
	pSetCapture                    = user32.NewProc("SetCapture")
	pReleaseCapture                = user32.NewProc("ReleaseCapture")
	pGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	pIsIconic                      = user32.NewProc("IsIconic")
	pCreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	pAppendMenuW                   = user32.NewProc("AppendMenuW")
	pTrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	pDestroyMenu                   = user32.NewProc("DestroyMenu")
	pGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
)

// Menu commands returned by popupMenu.
const (
	menuQuit         = 1
	menuClickThrough = 2
)

const (
	// WS_OVERLAPPEDWINDOW without WS_THICKFRAME/WS_MAXIMIZEBOX: the companion
	// is a fixed-size character window, and a user resize would force a
	// swapchain recreation mid-animation for no benefit.
	wsOverlappedWindow = 0x00CF0000 &^ (0x00040000 | 0x00010000)
	wsPopup            = 0x80000000
	wsVisible          = 0x10000000
	wsExTopmost        = 0x00000008
	wsExToolWindow     = 0x00000080
	wsExTransparent    = 0x00000020
	wsExLayered        = 0x00080000
	wsExNoActivate     = 0x08000000
	swShow             = 5
	swShowNoActivate   = 4
	swHide             = 0

	hwndTopmost     = ^uintptr(0) // HWND_TOPMOST (int -1)
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	gwlExStyle      = ^uintptr(19) // GWL_EXSTYLE (-20)
	mfString        = 0x0000
	tpmReturnCmd    = 0x0100
	tpmNoNotify     = 0x0080
	csDblClks       = 0x0008
	pmRemove        = 0x0001
	cwUseDefault    = 0x80000000

	vkLeft  = 0x25
	vkRight = 0x27
	vkSpace = 0x20

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCxVirtualScreen = 78
	smCyVirtualScreen = 79

	spiGetWorkArea = 0x0030

	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmPaint          = 0x000F
	wmClose          = 0x0010
	wmEraseBkgnd     = 0x0014
	wmCaptureChanged = 0x001F
	wmKeyDown        = 0x0100
	wmKeyUp          = 0x0101
	wmMouseMove      = 0x0200
	wmLButtonDn      = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonDn      = 0x0204
	wmNcHitTest      = 0x0084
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

	// Edge-triggered input, cleared by takeInput.
	PressX       int32
	PressY       int32
	MouseUp      bool
	DoubleClick  bool
	CaptureLost  bool
	consumePress bool

	// hitTest decides per screen position whether the window accepts the
	// mouse event (WM_NCHITTEST).
	hitTest      func(screenX, screenY int32) bool
	clickThrough bool

	// Held keys (arrow keys walk, space jumps).
	KeyLeft, KeyRight, KeySpace bool
}

// windowInput is one frame's worth of input edges.
type windowInput struct {
	pressed      bool
	released     bool
	doubleClick  bool
	rightPressed bool
	captureLost  bool
	moves        bool
	mouseX       int32
	mouseY       int32
	pressX       int32
	pressY       int32
	left, right  bool // held
	space        bool // held
}

// takeInput snapshots the pending input and clears the edge flags.
func (w *nativeWindow) takeInput() windowInput {
	in := windowInput{
		pressed:      w.MouseDown && !w.consumePress,
		released:     w.MouseUp,
		doubleClick:  w.DoubleClick,
		rightPressed: w.RightDown,
		captureLost:  w.CaptureLost,
		moves:        w.MouseDown,
		mouseX:       w.MouseX,
		mouseY:       w.MouseY,
		pressX:       w.PressX,
		pressY:       w.PressY,
		left:         w.KeyLeft,
		right:        w.KeyRight,
		space:        w.KeySpace,
	}
	// A held button is only a "press" on the first frame; keep MouseDown for
	// the drag but stop re-emitting the press edge.
	if in.pressed {
		w.consumePress = true
	}
	w.MouseUp = false
	w.DoubleClick = false
	w.RightDown = false
	w.CaptureLost = false
	return in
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
		Style:         0x0002 | 0x0001 | csDblClks, // CS_HREDRAW | CS_VREDRAW | CS_DBLCLKS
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

// minimized reports whether the window is iconic. Rendering a minimized
// swapchain can produce a zero-sized surface and a driver fault on some AMD
// builds, so the draw loop skips frames while it is true.
func (w *nativeWindow) minimized() bool {
	if w == nil || w.HWnd == 0 {
		return false
	}
	r, _, _ := pIsIconic.Call(w.HWnd)
	return r != 0
}

// screenToClient converts screen coordinates to client coordinates.
func (w *nativeWindow) screenToClient(sx, sy int32) (int32, int32, bool) {
	pt := point{X: sx, Y: sy}
	if r, _, _ := pScreenToClient.Call(w.HWnd, uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0, false
	}
	return pt.X, pt.Y, true
}

// cursorPos returns the current cursor position in screen coordinates.
func cursorPos() (point, bool) {
	var pt point
	if r, _, _ := pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return point{}, false
	}
	return pt, true
}

// clientToScreen converts client coordinates to screen coordinates.
func (w *nativeWindow) clientToScreen(cx, cy int32) (int32, int32) {
	pt := point{X: cx, Y: cy}
	pClientToScreen.Call(w.HWnd, uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y
}

// sendMessage delivers a message to the window procedure synchronously.
func (w *nativeWindow) sendMessage(msg uint32, wParam, lParam uintptr) uintptr {
	r, _, _ := pSendMessageW.Call(w.HWnd, uintptr(msg), wParam, lParam)
	return r
}

// makeLParam packs two 16-bit coordinates the way Win32 mouse messages do.
func makeLParam(x, y int32) uintptr {
	return uintptr(uint16(x)) | uintptr(uint16(y))<<16
}

func setCursorPos(x, y int32) {
	pSetCursorPos.Call(uintptr(x), uintptr(y))
}

// virtualScreenBounds returns the multi-monitor desktop rectangle as
// [left, top, right, bottom].
func virtualScreenBounds() [4]float32 {
	metric := func(index uintptr) float32 {
		v, _, _ := pGetSystemMetrics.Call(index)
		return float32(int32(v))
	}
	left := metric(smXVirtualScreen)
	top := metric(smYVirtualScreen)
	return [4]float32{left, top, left + metric(smCxVirtualScreen), top + metric(smCyVirtualScreen)}
}

// desktopBounds is the physics bounds: the virtual desktop rectangle with the
// floor raised to the work area bottom (the taskbar top when it is docked at
// the bottom of the screen), so she stands on the taskbar instead of sinking
// behind it.
func desktopBounds() [4]float32 {
	b := virtualScreenBounds()
	var wa rect
	if ok, _, _ := pSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0); ok != 0 {
		if float32(wa.Bottom) > b[1] && float32(wa.Bottom) <= b[3] {
			b[3] = float32(wa.Bottom)
		}
	}
	return b
}

// windowRect returns the window's position and size.
func (w *nativeWindow) windowRect() rect {
	var r rect
	pGetWindowRect.Call(w.HWnd, uintptr(unsafe.Pointer(&r)))
	return r
}

// moveTo repositions the window without resizing or activating it.
func (w *nativeWindow) moveTo(x, y int32) {
	pSetWindowPos.Call(w.HWnd, hwndTopmost, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoActivate)
}

// setCapture routes all mouse input to the window until released.
func (w *nativeWindow) setCapture(on bool) {
	if on {
		pSetCapture.Call(w.HWnd)
	} else {
		pReleaseCapture.Call()
	}
}

// setClickThrough toggles WS_EX_TRANSPARENT. It is only ever set as an
// explicit user choice, never left on permanently.
func (w *nativeWindow) setClickThrough(on bool) {
	w.clickThrough = on
	ex, _, _ := pGetWindowLongPtrW.Call(w.HWnd, gwlExStyle)
	if on {
		ex |= wsExTransparent
	} else {
		ex &^= wsExTransparent
	}
	pSetWindowLongPtrW.Call(w.HWnd, gwlExStyle, ex)
	pSetWindowPos.Call(w.HWnd, 0, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate|swpFrameChanged)
}

// popupMenu shows the companion menu at the cursor and returns the chosen
// command (0 when dismissed).
func (w *nativeWindow) popupMenu() int {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return 0
	}
	defer pDestroyMenu.Call(menu)
	pAppendMenuW.Call(menu, mfString, menuQuit, uintptr(unsafe.Pointer(utf16Ptr("Quit Mai"))))
	label := "Enable click-through"
	if w.clickThrough {
		label = "Disable click-through"
	}
	pAppendMenuW.Call(menu, mfString, menuClickThrough, uintptr(unsafe.Pointer(utf16Ptr(label))))

	pt, _ := cursorPos()
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X), uintptr(pt.Y), 0, w.HWnd, 0)
	return int(cmd)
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
	case wmLButtonDn, wmLButtonDblClk:
		if w != nil {
			w.MouseDown = true
			w.PressX = int32(int16(lParam & 0xFFFF))
			w.PressY = int32(int16((lParam >> 16) & 0xFFFF))
			if message == wmLButtonDblClk {
				w.DoubleClick = true
			}
		}
		return 0
	case wmLButtonUp:
		if w != nil {
			w.MouseDown = false
			w.MouseUp = true
			w.consumePress = false
		}
		return 0
	case wmRButtonDn:
		if w != nil {
			w.RightDown = true
		}
		return 0
	case wmCaptureChanged:
		if w != nil {
			w.CaptureLost = true
		}
		return 0
	case wmKeyDown, wmKeyUp:
		if w != nil {
			down := message == wmKeyDown
			switch wParam {
			case vkLeft:
				w.KeyLeft = down
			case vkRight:
				w.KeyRight = down
			case vkSpace:
				w.KeySpace = down
			}
		}
		return 0
	case wmNcHitTest:
		// Per-pixel: the character's hitboxes accept the event, everything
		// else passes it to the window underneath. Layered windows already
		// pass through alpha-0 pixels; this also covers the opaque window.
		sx := int32(int16(lParam & 0xFFFF))
		sy := int32(int16((lParam >> 16) & 0xFFFF))
		if w != nil && w.hitTest != nil && w.hitTest(sx, sy) {
			return 1 // HTCLIENT
		}
		return ^uintptr(0) // HTTRANSPARENT (-1)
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
