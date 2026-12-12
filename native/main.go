//go:build windows

// Command native is the native companion renderer prototype for Mai: a Win32
// window drawing a spinning, depth-tested 3D cube through Vulkan, plus a
// transparent layered-overlay mode. No WebView2, no browser, no cgo.
//
//	go run . -info                        # list Vulkan devices and exit
//	go run .                              # windowed, runs until closed
//	go run . -frames 3 -hidden             # headless self-test of the pipeline
//	go run . -offscreen 640x480 -out f.png # headless render + PNG readback
//	go run . -overlay -x 1000 -y 100 -w 320 -h 480  # transparent click-through overlay
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/user/mai/native/vrm"
)

func main() {
	runtime.LockOSThread()
	// Physical pixels everywhere: window coordinates, DWM bounds and physics
	// surfaces must share one coordinate system (the old overlay does the
	// same). DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is -4.
	pSetProcessDpiAwarenessContext.Call(^uintptr(3))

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
	overlay := flag.Bool("overlay", false, "transparent click-through layered overlay instead of an opaque window")
	msaa := flag.Uint("msaa", 4, "MSAA sample count for the render pass (1 disables, clamped to device support)")
	vrmPath := flag.String("vrm", "", "render this VRM model instead of the demo cube")
	vrmaPath := flag.String("vrma", "", "play this VRMA animation as the looping idle motion")
	seek := flag.Float64("seek", 0, "start the idle animation at this time (seconds)")
	exprFlag := flag.String("expr", "", "set expressions for testing, e.g. aa=1,blink=0.5")
	walkPath := flag.String("walk", "", "VRMA locomotion clip played while walking")
	walkLeftPath := flag.String("walk-left", "", "VRMA walk clip played moving left (profile)")
	walkRightPath := flag.String("walk-right", "", "VRMA walk clip played moving right (profile)")
	jumpPath := flag.String("jump", "", "VRMA jump action clip (default: vrma/Jump.vrma when present)")
	wavePath := flag.String("wave", "", "VRMA wave action clip (default: vrma/Goodbye.vrma when present)")
	clapPath := flag.String("clap", "", "VRMA clap action clip (default: vrma/Clapping.vrma when present)")
	dancePath := flag.String("dance", "", "VRMA dance clip looped for companion.dance (default: none — no bundled MotionPack clip is a dance)")
	physics := flag.Bool("physics", false, "enable desktop physics (gravity, walking, jumping)")
	autopilot := flag.Bool("autopilot", true, "let the companion wander, perch and rest on her own (-physics only)")
	windowSurfaces := flag.Bool("windows", false, "use desktop window top edges as platforms")
	wsURL := flag.String("ws", "", "companion WebSocket URL, e.g. ws://127.0.0.1:8080/ws (empty = offline)")
	wsToken := flag.String("token", "", "companion server token for -ws (sent as the token query parameter)")
	prim := flag.Int("prim", -1, "debug: draw only this primitive of the model")
	selftest := flag.Bool("selftest", false, "run the synthetic-input interaction self-test and exit")
	flag.Parse()
	debugPrimitive = *prim
	debugCharacter = *verbose

	var char *characterData
	var idleClip, walkClip, walkLeftClip, walkRightClip *animationClip
	var actionClips actionLibrary
	if *vrmPath != "" {
		var err error
		if char, err = loadCharacter(*vrmPath); err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
	}
	loadClip := func(path string) *animationClip {
		if path == "" {
			return nil
		}
		animDoc, err := vrm.Load(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		clips := clipsFromVRMA(animDoc, char.hipsHeight())
		if len(clips) == 0 {
			fmt.Fprintln(os.Stderr, "native: no retargetable animation in", path)
			os.Exit(1)
		}
		if debugCharacter {
			fmt.Printf("[ANIM] %s: %d channels, %.2fs\n", clips[0].Name, len(clips[0].Channels), clips[0].Duration)
		}
		return &clips[0]
	}
	// loadOptionalClip loads an action clip that may legitimately be absent:
	// discovery (resolveActionClipPath) is silent, an explicit flag that
	// fails to load warns once and the action degrades gracefully instead
	// of aborting startup.
	loadOptionalClip := func(flagPath, file, label string) *animationClip {
		if char == nil {
			if flagPath != "" {
				fmt.Fprintf(os.Stderr, "native: warning: %s clip skipped (needs -vrm)\n", label)
			}
			return nil
		}
		path := resolveActionClipPath(flagPath, file)
		if path == "" {
			return nil
		}
		animDoc, err := vrm.Load(path)
		if err != nil {
			if flagPath != "" || debugCharacter {
				fmt.Fprintf(os.Stderr, "native: warning: %s clip %s: %v (skipping)\n", label, path, err)
			}
			return nil
		}
		clips := clipsFromVRMA(animDoc, char.hipsHeight())
		if len(clips) == 0 {
			if flagPath != "" || debugCharacter {
				fmt.Fprintf(os.Stderr, "native: warning: %s clip %s: no retargetable animation (skipping)\n", label, path)
			}
			return nil
		}
		if debugCharacter {
			fmt.Printf("[ANIM] %s action %s: %d channels, %.2fs\n", label, clips[0].Name, len(clips[0].Channels), clips[0].Duration)
		}
		return &clips[0]
	}
	if *vrmaPath != "" {
		if char == nil {
			fmt.Fprintln(os.Stderr, "native: -vrma needs a model (-vrm)")
			os.Exit(1)
		}
		idleClip = loadClip(*vrmaPath)
	}
	if *walkPath != "" {
		if char == nil {
			fmt.Fprintln(os.Stderr, "native: -walk needs a model (-vrm)")
			os.Exit(1)
		}
		walkClip = loadClip(*walkPath)
	}
	for _, dir := range []struct {
		flag string
		path string
		dst  **animationClip
	}{
		{"-walk-left", *walkLeftPath, &walkLeftClip},
		{"-walk-right", *walkRightPath, &walkRightClip},
	} {
		if dir.path == "" {
			continue
		}
		if char == nil {
			fmt.Fprintf(os.Stderr, "native: %s needs a model (-vrm)\n", dir.flag)
			os.Exit(1)
		}
		*dir.dst = loadClip(dir.path)
	}
	// Physical-action clips (jump/wave/clap/dance): optional VRMA files.
	// Dance has no bundled candidate — the MotionPack clips are poses
	// (show/greeting/peace/shoot/spin/pose/squat), so donating one as
	// "dance" would be a lie; -dance supplies a real dance clip and a
	// dropped-in vrma/Dance.vrma is discovered the same way.
	actionClips.jump = loadOptionalClip(*jumpPath, "vrma/Jump.vrma", "jump")
	actionClips.wave = loadOptionalClip(*wavePath, "vrma/Goodbye.vrma", "wave")
	actionClips.clap = loadOptionalClip(*clapPath, "vrma/Clapping.vrma", "clap")
	actionClips.dance = loadOptionalClip(*dancePath, "vrma/Dance.vrma", "dance")
	if *exprFlag != "" && char != nil {
		for _, kv := range strings.Split(*exprFlag, ",") {
			name, val, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			var w float32
			fmt.Sscanf(val, "%f", &w)
			char.setExpression(name, w)
		}
		char.blendMorphs()
		if debugCharacter && len(char.Meshes) > 0 {
			m := char.Meshes[0]
			fmt.Printf("[EXPR] morph targets=%d, base vertex changed=%v\n",
				len(m.MorphWeights), m.Vertices[0] != m.BaseVertices[0])
		}
	}

	if *info {
		if err := printVulkanInfo(); err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		return
	}

	if *offscreen != "" {
		w, h, err := parseSize(*offscreen)
		if err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		path := *out
		r, err := newRenderer(rendererOptions{
			validate: *validate, gpuIndex: *gpuIndex, offscreen: true, width: w, height: h,
			present:   func(raw []byte, w, h uint32) error { return writePNG(path, raw, w, h) },
			character: char, idle: idleClip, walk: walkClip, walkLeft: walkLeftClip, walkRight: walkRightClip, actionClips: actionClips, seek: float32(*seek), samples: uint32(*msaa),
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "native:", err)
			os.Exit(1)
		}
		defer r.destroy()
		if err := r.draw(0.6); err != nil {
			fmt.Fprintln(os.Stderr, "native: offscreen draw:", err)
			os.Exit(1)
		}
		fmt.Printf("GPU: %s (%dx%d) wrote %s\n", r.gpuName, w, h, path)
		return
	}

	window, err := newWindow(windowConfig{
		Title: "Mai Native Companion", Width: int32(*width), Height: int32(*height),
		Visible: !*hidden, Layered: *overlay, X: int32(*x), Y: int32(*y),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "native:", err)
		os.Exit(1)
	}
	defer window.destroy()

	var r *renderer
	if *overlay {
		// Transparent overlay: Vulkan renders offscreen with an alpha-0 clear,
		// the DIB-backed layered window composites it per pixel and passes
		// clicks through where nothing was drawn.
		dib, derr := newDIBSurface(int(*width), int(*height))
		if derr != nil {
			fmt.Fprintln(os.Stderr, "native:", derr)
			os.Exit(1)
		}
		r, err = newRenderer(rendererOptions{
			window: window, validate: *validate, gpuIndex: *gpuIndex,
			offscreen: true, width: uint32(*width), height: uint32(*height),
			present:   withFrameStats(dib.present(window)),
			character: char, idle: idleClip, walk: walkClip, walkLeft: walkLeftClip, walkRight: walkRightClip, actionClips: actionClips, seek: float32(*seek), samples: uint32(*msaa),
		})
		if err == nil {
			r.clearColor = [4]float32{0, 0, 0, 0}
		}
	} else {
		r, err = newRenderer(rendererOptions{
			window: window, validate: *validate, gpuIndex: *gpuIndex, character: char, idle: idleClip, walk: walkClip, walkLeft: walkLeftClip, walkRight: walkRightClip, actionClips: actionClips, seek: float32(*seek), samples: uint32(*msaa),
		})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "native:", err)
		os.Exit(1)
	}
	r.verbose = *verbose
	if *physics {
		r.enablePhysics()
		if *autopilot {
			r.autopilot = newAutopilot(uint32(time.Now().UnixNano()))
		}
	}
	var coreBridge *bridge
	if *wsURL != "" {
		coreBridge = newBridge(*wsURL, *wsToken)
		r.companion = newCompanionState(coreBridge)
		r.companion.logEvents = *verbose
		coreBridge.start()
		defer coreBridge.close()
	} else if char != nil {
		// Offline: interactions still animate the character locally.
		r.companion = newCompanionState(nil)
		r.companion.logEvents = *verbose
	}
	if *windowSurfaces {
		tracker, terr := newWindowTracker(window.HWnd)
		if terr != nil {
			fmt.Fprintln(os.Stderr, "native:", terr)
			os.Exit(1)
		}
		r.tracker = tracker
		defer tracker.close()
	}
	defer r.destroy()

	if *selftest {
		os.Exit(runSelfTest(window, r))
	}

	fmt.Printf("GPU: %s (%dx%d)\n", r.gpuName, r.extent.Width, r.extent.Height)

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

func parseSize(s string) (uint32, uint32, error) {
	var w, h uint32
	if _, err := fmt.Sscanf(s, "%dx%d", &w, &h); err != nil || w == 0 || h == 0 {
		return 0, 0, fmt.Errorf("-offscreen expects WxH, e.g. 640x480")
	}
	return w, h, nil
}

// withFrameStats logs the alpha distribution of the first presented frame.
// A transparent overlay must be mostly alpha 0; an all-opaque frame means the
// render path wrote the clear color with full alpha.
func withFrameStats(present func(raw []byte, w, h uint32) error) func(raw []byte, w, h uint32) error {
	first := true
	return func(raw []byte, w, h uint32) error {
		if first {
			first = false
			var zero, mid, opaque int
			for i := 3; i < len(raw); i += 4 {
				switch a := raw[i]; {
				case a == 0:
					zero++
				case a == 255:
					opaque++
				default:
					mid++
				}
			}
			fmt.Printf("frame alpha: zero=%d mid=%d opaque=%d of %d pixels\n", zero, mid, opaque, len(raw)/4)
		}
		return present(raw, w, h)
	}
}
