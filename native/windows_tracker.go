//go:build windows

// Desktop window tracking: enumerates top-level windows, keeps their bounds
// current through SetWinEventHook events, and exposes their top edges as
// physics platforms. The hook is out-of-context (no DLL injection), so events
// arrive through this thread's message queue and only mark the tracker dirty.
package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	pEnumWindows           = user32.NewProc("EnumWindows")
	pIsWindowVisible       = user32.NewProc("IsWindowVisible")
	pGetWindowTextW        = user32.NewProc("GetWindowTextW")
	pGetWindowPlacement    = user32.NewProc("GetWindowPlacement")
	pSetWinEventHook       = user32.NewProc("SetWinEventHook")
	pUnhookWinEvent        = user32.NewProc("UnhookWinEvent")
	dwmapi                 = syscall.NewLazyDLL("dwmapi.dll")
	pDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
)

const (
	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14

	wineventOutOfContext   = 0x0000
	wineventSkipOwnProcess = 0x0002

	eventSystemForeground     = 0x0003
	eventSystemMinimizeStart  = 0x0016
	eventSystemMinimizeEnd    = 0x0017
	eventObjectCreate         = 0x8000
	eventObjectDestroy        = 0x8001
	eventObjectShow           = 0x8002
	eventObjectHide           = 0x8003
	eventObjectLocationChange = 0x800B

	objIDWindow     = 0
	swShowMinimized = 2

	// fallbackRefresh bounds how stale the window list can get when a hook
	// event is dropped (the event queue can overflow while windows move).
	fallbackRefresh = time.Second
)

// trackedWindow is one visible top-level application window.
type trackedWindow struct {
	HWND  uintptr
	Rect  rect
	Title string
}

// windowTracker keeps the list of platform-eligible windows current.
type windowTracker struct {
	ownHWND  uintptr // the companion window, excluded from surfaces
	dirty    bool
	loaded   bool
	lastEnum time.Time
	windows  []trackedWindow
	hook     uintptr
	events   chan struct{}
}

// newWindowTracker enumerates windows now and subscribes to WinEvent hooks.
func newWindowTracker(ownHWND uintptr) (*windowTracker, error) {
	t := &windowTracker{ownHWND: ownHWND, dirty: true, events: make(chan struct{}, 1)}
	if err := t.refresh(); err != nil {
		return nil, err
	}
	// The callback runs on this thread while messages are dispatched
	// (WINEVENT_OUTOFCONTEXT): it must only mark the tracker dirty.
	cb := syscall.NewCallback(func(hook, event, hwnd, idObject, idChild, thread, eventTime uintptr) uintptr {
		if int32(idObject) != objIDWindow {
			return 0
		}
		switch uint32(event) {
		case eventObjectLocationChange, eventObjectCreate, eventObjectDestroy,
			eventObjectShow, eventObjectHide, eventSystemForeground,
			eventSystemMinimizeStart, eventSystemMinimizeEnd:
		default:
			return 0
		}
		t.dirty = true
		select {
		case t.events <- struct{}{}:
		default:
		}
		return 0
	})
	hook, _, err := pSetWinEventHook.Call(
		eventSystemForeground, eventObjectLocationChange, 0, cb, 0, 0,
		wineventOutOfContext|wineventSkipOwnProcess,
	)
	if hook == 0 {
		return nil, fmt.Errorf("SetWinEventHook: %v", err)
	}
	t.hook = hook
	return t, nil
}

// close removes the WinEvent hook.
func (t *windowTracker) close() {
	if t.hook != 0 {
		pUnhookWinEvent.Call(t.hook)
		t.hook = 0
	}
}

// refresh re-enumerates when something changed since the last call, and at
// least once a second so dropped hook events cannot hide a window for good.
func (t *windowTracker) refresh() error {
	if !t.dirty && t.loaded && time.Since(t.lastEnum) < fallbackRefresh {
		return nil
	}
	t.dirty = false
	t.loaded = true
	t.lastEnum = time.Now()
	t.windows = t.windows[:0]

	var enumErr error
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if hwnd == t.ownHWND {
			return 1 // continue
		}
		var titleBuf [256]uint16
		pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
		title := syscall.UTF16ToString(titleBuf[:])
		if title == "" {
			return 1
		}
		if r, _, _ := pIsWindowVisible.Call(hwnd); r == 0 {
			return 1
		}
		// Cloaked windows (other virtual desktops, suspended UWP apps) are
		// visible to the API but not on screen.
		var cloaked uint32
		pDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
		if cloaked != 0 {
			return 1
		}
		// Minimized windows are not on screen.
		var placement windowPlacement
		placement.length = uint32(unsafe.Sizeof(placement))
		if r, _, _ := pGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&placement))); r != 0 {
			if placement.showCmd == swShowMinimized {
				return 1
			}
		}
		// DWM extended bounds exclude the invisible resize border; fall back
		// to GetWindowRect when DWM has nothing for this window.
		var wr rect
		if res, _, _ := pDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&wr)), unsafe.Sizeof(wr)); res != 0 {
			pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
		}
		if wr.Right-wr.Left < 50 || wr.Bottom-wr.Top < 20 {
			return 1
		}
		t.windows = append(t.windows, trackedWindow{HWND: hwnd, Rect: wr, Title: title})
		return 1
	})
	if r, _, err := pEnumWindows.Call(cb, 0); r == 0 {
		enumErr = fmt.Errorf("EnumWindows: %v", err)
	}
	if debugCharacter {
		for _, w := range t.windows {
			fmt.Printf("[WIN] %q rect=(%d,%d)-(%d,%d)\n", w.Title, w.Rect.Left, w.Rect.Top, w.Rect.Right, w.Rect.Bottom)
		}
	}
	return enumErr
}

// surfaces exposes each window's top edge as a platform, in screen pixels.
func (t *windowTracker) surfaces() []Surface {
	_ = t.refresh()
	out := make([]Surface, 0, len(t.windows))
	for _, w := range t.windows {
		out = append(out, Surface{
			Left:  float32(w.Rect.Left),
			Right: float32(w.Rect.Right),
			Top:   float32(w.Rect.Top),
			Owner: w.HWND,
		})
	}
	return out
}

// windowPlacement mirrors WINDOWPLACEMENT.
type windowPlacement struct {
	length           uint32
	flags            uint32
	showCmd          uint32
	ptMinPosition    point
	ptMaxPosition    point
	rcNormalPosition rect
}
