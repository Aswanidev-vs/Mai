//go:build windows

// Command native is the Phase 1 prototype of Mai's native companion renderer:
// a Win32 window presenting a spinning, depth-tested 3D cube through Vulkan.
// No WebView2, no browser, no cgo.
//
//	go run . -info          # list Vulkan devices and exit
//	go run .                # windowed, runs until closed
//	go run . -frames 3 -hidden   # headless self-test of the whole pipeline
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"
)

func main() {
	runtime.LockOSThread()

	width := flag.Int("w", 520, "window width")
	height := flag.Int("h", 720, "window height")
	x := flag.Int("x", -1, "window left (-1 = centered by the system)")
	y := flag.Int("y", -1, "window top (-1 = centered by the system)")
	frames := flag.Int("frames", 0, "stop after N frames (0 = until the window closes)")
	hidden := flag.Bool("hidden", false, "create the window without showing it")
	info := flag.Bool("info", false, "list Vulkan devices and exit")
	verbose := flag.Bool("verbose", false, "log acquire/present results for the first frames")
	validate := flag.Bool("validate", false, "enable the Khronos validation layer")
	gpuIndex := flag.Int("gpu", -1, "physical device index to use (-1 = prefer discrete GPU)")
	offscreen := flag.String("offscreen", "", "render one frame offscreen at WxH, write a PNG to -out, and exit")
	out := flag.String("out", "native_frame.png", "PNG path for -offscreen")
	flag.Parse()

	if *info {
		if err := printVulkanInfo(); err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		return
	}

	if *offscreen != "" {
		var w, h uint32
		if _, err := fmt.Sscanf(*offscreen, "%dx%d", &w, &h); err != nil || w == 0 || h == 0 {
			fmt.Fprintln(os.Stderr, "native: -offscreen expects WxH, e.g. 640x480")
			os.Exit(1)
		}
		r, err := newRenderer(nil, *validate, *gpuIndex, true, w, h, *out)
		if err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		defer r.destroy()
		if err := r.draw(0.6); err != nil {
			fmt.Fprintln(os.Stderr, "native: offscreen draw:", err)
			os.Exit(1)
		}
		fmt.Printf("GPU: %s (%dx%d) wrote %s\n", r.gpuName, w, h, *out)
		return
	}

	window, err := newWindow("Mai Native Companion", int32(*width), int32(*height), !*hidden, int32(*x), int32(*y))
	if err != nil {
		fmt.Fprintln(os.Stderr, "native:", err)
		os.Exit(1)
	}
	defer window.destroy()

	r, err := newRenderer(window, *validate, *gpuIndex, false, 0, 0, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "native:", err)
		os.Exit(1)
	}
	r.verbose = *verbose
	defer r.destroy()

	fmt.Printf("GPU: %s (%dx%d, present mode %d)\n", r.gpuName, r.extent.Width, r.extent.Height, r.present)

	start := time.Now()
	count := 0
	for window.pollEvents() {
		angle := float32(time.Since(start).Seconds())
		if err := r.draw(angle); err != nil {
			fmt.Fprintln(os.Stderr, "native: draw:", err)
			os.Exit(1)
		}
		count++
		if *frames > 0 && count >= *frames {
			break
		}
		time.Sleep(16 * time.Millisecond)
	}
	_ = r.device.WaitIdle()
	fmt.Printf("rendered %d frames in %.2fs\n", count, time.Since(start).Seconds())
}
