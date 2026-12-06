//go:build windows

// Win32 Vulkan surface creation. The generated binding has no platform
// surface commands (upstream examples use an SDL backend), so this resolves
// vkCreateWin32SurfaceKHR from the system loader directly.
package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// VkWin32SurfaceCreateInfoKHR { sType, pNext, flags, hinstance, hwnd }.
type win32SurfaceCreateInfo struct {
	SType     uint32
	_         uint32
	PNext     unsafe.Pointer
	Flags     uint32
	_         uint32
	HInstance uintptr
	HWnd      uintptr
}

const structureTypeWin32Surface = 1000009000

var createWin32Surface func(instance uintptr, info unsafe.Pointer, alloc unsafe.Pointer, surface *uint64) int32

func createWin32SurfaceHandle(instance uintptr, hwnd uintptr) (uint64, error) {
	if createWin32Surface == nil {
		lib, err := syscall.LoadLibrary("vulkan-1.dll")
		if err != nil {
			return 0, fmt.Errorf("load vulkan-1.dll: %w", err)
		}
		addr, err := syscall.GetProcAddress(lib, "vkGetInstanceProcAddr")
		if err != nil {
			return 0, fmt.Errorf("vkGetInstanceProcAddr: %w", err)
		}
		var getInstanceProcAddr func(instance uintptr, name string) uintptr
		purego.RegisterFunc(&getInstanceProcAddr, addr)
		proc := getInstanceProcAddr(instance, "vkCreateWin32SurfaceKHR")
		if proc == 0 {
			return 0, fmt.Errorf("vkCreateWin32SurfaceKHR unavailable")
		}
		purego.RegisterFunc(&createWin32Surface, proc)
	}

	hinstance, _, _ := pGetModuleHandleW.Call(0)
	info := win32SurfaceCreateInfo{
		SType:     structureTypeWin32Surface,
		HInstance: hinstance,
		HWnd:      hwnd,
	}
	var surface uint64
	res := createWin32Surface(instance, unsafe.Pointer(&info), nil, &surface)
	_ = info
	if res != 0 {
		return 0, fmt.Errorf("vkCreateWin32SurfaceKHR: VkResult(%d)", res)
	}
	return surface, nil
}
