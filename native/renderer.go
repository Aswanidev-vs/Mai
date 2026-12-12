//go:build windows

// Vulkan renderer for the native companion prototype: swapchain, depth buffer,
// graphics pipeline, per-frame uniform buffer and a spinning indexed cube.
// GPU resources are owned by renderer and only touched from the render
// goroutine (main locks the OS thread).
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"math"
	"os"
	"time"
	"unsafe"

	vk "github.com/user/mai/native/third_party/vk"
)

// errZeroExtent means the window surface reported no drawable area (for
// example while a window is being shown or restored). The frame is skipped
// instead of creating a zero-sized image, which faults inside some drivers.
var errZeroExtent = errors.New("zero swapchain extent")

//go:embed shaders/cube_vs.spv
var cubeVertSPV []byte

//go:embed shaders/cube_fs.spv
var cubeFragSPV []byte

//go:embed shaders/vrm_vs.spv
var vrmVertSPV []byte

//go:embed shaders/vrm_fs.spv
var vrmFragSPV []byte

const framesInFlight = 2

type vertex struct {
	Pos   [3]float32
	Color [3]float32
}

type renderer struct {
	window   *nativeWindow
	validate bool

	instance vk.Instance
	surface  vk.SurfaceKHR
	pd       vk.PhysicalDevice
	device   vk.Device
	queue    vk.Queue
	family   uint32
	gpuName  string

	format     vk.Format
	colorSpace uint32
	samples    uint32 // MSAA sample count for the character/cube render pass
	present    vk.PresentMode
	renderPass vk.RenderPass

	setLayout      vk.DescriptorSetLayout
	pipelineLayout vk.PipelineLayout
	descPool       vk.DescriptorPool
	pipeline       vk.Pipeline
	vertModule     vk.ShaderModule
	fragModule     vk.ShaderModule

	swapchain      vk.SwapchainKHR
	extent         vk.Extent2D
	views          []vk.ImageView
	depth          vk.AllocImage
	depthView      vk.ImageView
	framebuffers   []vk.Framebuffer
	renderFinished []vk.Semaphore

	// Offscreen target state (see offscreen.go).
	offscreen       bool
	offscreenWidth  uint32
	offscreenHeight uint32
	clearColor      [4]float32
	presentFrame    func(raw []byte, w, h uint32) error
	color           vk.AllocImage
	colorView       vk.ImageView
	msaaColor       vk.AllocImage
	msaaColorView   vk.ImageView
	readback        vk.AllocBuffer

	pool           vk.CommandPool
	cmds           []vk.CommandBuffer
	imageAvailable []vk.Semaphore
	inFlight       []vk.Fence
	vertexBuffer   vk.AllocBuffer
	indexBuffer    vk.AllocBuffer
	indexCount     uint32
	ubos           []vk.AllocBuffer
	dsets          []vk.DescriptorSet
	frame          int
	verbose        bool
	gpuIndex       int
	messenger      vk.DebugMessenger
	hasMessenger   bool

	// Character model (nil = spinning cube demo).
	charData *characterData
	char     *characterRender
	charPool vk.DescriptorPool

	// Interaction state (Phase 4).
	events    chan interactionEvent
	interact  interactionState
	lastFrame time.Time

	// Animation (Phase 5).
	idle      playbackState
	prev      playbackState // outgoing clip during a crossfade
	blendFrom []nodeTRS
	blink     *blinkState
	act       actionPlayer    // physical actions over the base clip (actions.go)
	idleProc  *proceduralIdle // additive breathing/sway/arm-life layer (idle.go)

	// Action locomotion intent (walk/run actions): re-applied each frame
	// after the autopilot because handleInput rewrites Walk() from the keys.
	actionWalk              actionWalkIntent
	autopilotActionCooldown float32

	// Desktop physics (Phase 6).
	body      *Body
	autopilot *autopilot
	spaceHeld bool
	tracker   *windowTracker
	idleClip  *animationClip
	walkClip  *animationClip
	// Directional walk clips: walking is horizontal, so the profile for the
	// direction of travel reads better than the front walk.
	walkLeftClip  *animationClip
	walkRightClip *animationClip
	fadeLeft      float32
	// Go core integration (Phase 8).
	companion *companionState
}

// actionWalkIntent is a persistent walk/run action request.
type actionWalkIntent struct {
	on  bool
	dir int
	run bool
}

// rendererOptions configures one renderer instance.
type rendererOptions struct {
	window    *nativeWindow
	validate  bool
	gpuIndex  int
	offscreen bool
	width     uint32
	height    uint32
	present   func(raw []byte, w, h uint32) error
	character *characterData
	idle      *animationClip
	walk      *animationClip
	walkLeft  *animationClip
	walkRight *animationClip
	// Optional physical-action clips (jump/wave/clap/dance); any may be nil.
	actionClips actionLibrary
	seek        float32
	samples     uint32
}

func newRenderer(opts rendererOptions) (*renderer, error) {
	r := &renderer{
		window: opts.window, validate: opts.validate, gpuIndex: opts.gpuIndex,
		offscreen: opts.offscreen, offscreenWidth: opts.width, offscreenHeight: opts.height,
		presentFrame: opts.present, charData: opts.character,
		samples:    opts.samples,
		blink:      newBlinkState(uint32(time.Now().UnixNano())),
		idleProc:   newProceduralIdle(uint32(time.Now().UnixNano()) ^ 0x51ab3d9e),
		clearColor: [4]float32{0.09, 0.09, 0.13, 1.0},
		events:     make(chan interactionEvent, 16),
	}
	if opts.idle != nil {
		r.idle = playbackState{clip: opts.idle, loop: true, time: opts.seek}
		r.idleClip = opts.idle
	}
	r.walkClip = opts.walk
	r.walkLeftClip = opts.walkLeft
	r.walkRightClip = opts.walkRight
	r.act.lib = opts.actionClips
	if err := r.init(); err != nil {
		r.destroy()
		return nil, err
	}
	if r.window != nil {
		r.window.hitTest = r.hitTestScreen
	}
	return r, nil
}

func (r *renderer) init() error {
	if err := vk.Load(); err != nil {
		return err
	}
	exts := []string{"VK_KHR_surface", "VK_KHR_win32_surface"}
	if r.offscreen {
		exts = nil
	}
	var layers []string
	if r.validate {
		exts = append(exts, vk.ExtDebugUtils)
		layers = []string{vk.ValidationLayer}
	}
	inst, err := vk.CreateInstance(vk.InstanceConfig{
		ApplicationName: "Mai Native Companion",
		EngineName:      "Mai Native",
		Extensions:      exts,
		Layers:          layers,
	})
	if err != nil {
		return err
	}
	r.instance = inst
	if r.validate {
		if messenger, merr := inst.CreateDebugMessenger(); merr == nil {
			r.messenger, r.hasMessenger = messenger, true
		} else {
			fmt.Fprintf(os.Stderr, "validation messenger unavailable: %v\n", merr)
		}
	}

	if !r.offscreen {
		surf, serr := createWin32SurfaceHandle(uintptr(r.instance), r.window.HWnd)
		if serr != nil {
			return serr
		}
		r.surface = vk.SurfaceKHR(surf)
	}

	devices, err := r.instance.EnumeratePhysicalDevices()
	if err != nil || len(devices) == 0 {
		return fmt.Errorf("no Vulkan devices: %v", err)
	}
	// Prefer a discrete GPU that can both render and present to this surface.
	for i, pd := range devices {
		info := pd.Info()
		fam, ferr := pd.GraphicsFamily()
		if ferr != nil {
			continue
		}
		if r.surface != 0 && !pd.SurfaceSupport(fam, r.surface) {
			continue
		}
		if r.gpuIndex >= 0 {
			if i == r.gpuIndex {
				r.pd, r.family, r.gpuName = pd, fam, info.Name
				break
			}
			continue
		}
		if r.pd == 0 || info.Type == vk.DeviceTypeDiscreteGPU {
			r.pd, r.family, r.gpuName = pd, fam, info.Name
			if info.Type == vk.DeviceTypeDiscreteGPU {
				break
			}
		}
	}
	if r.pd == 0 {
		return fmt.Errorf("no Vulkan device with graphics + presentation support")
	}
	// MSAA is optional: clamp the requested count to what this device supports
	// for both color and depth attachments.
	if info := r.pd.Info(); r.samples > 1 {
		r.samples = pickSamples(r.samples, info.ColorSampleCounts, info.DepthSampleCounts)
	} else {
		r.samples = 1
	}

	deviceExts := []string{}
	if !r.offscreen {
		deviceExts = append(deviceExts, "VK_KHR_swapchain")
	}
	dev, queue, err := r.pd.CreateDevice(vk.DeviceConfig{GraphicsFamily: r.family, Extensions: deviceExts})
	if err != nil {
		return err
	}
	r.device, r.queue = dev, queue

	r.format = vk.FormatB8G8R8A8Unorm
	finalLayout := vk.LayoutTransferSrcOptimal
	if !r.offscreen {
		r.format, r.colorSpace = chooseFormat(r.pd, r.surface)
		r.present = choosePresentMode(r.pd, r.surface)
		finalLayout = vk.LayoutPresentSrcKHR
	}

	rp, err := r.createRenderPass(r.format, vk.FormatD32Sfloat, finalLayout, r.samples)
	if err != nil {
		return err
	}
	r.renderPass = rp

	pool, err := r.device.CreateCommandPool(r.family)
	if err != nil {
		return err
	}
	r.pool = pool
	if r.cmds, err = r.device.AllocateCommandBuffers(r.pool, framesInFlight); err != nil {
		return err
	}

	if r.charData != nil {
		if err := r.initCharacter(r.charData); err != nil {
			return err
		}
	} else {
		verts, indices := cubeGeometry()
		if r.vertexBuffer, err = r.device.CreateDeviceLocalBuffer(r.pd, r.queue, r.pool, asBytes(verts), vk.BufferUsageVertexBuffer); err != nil {
			return err
		}
		if r.indexBuffer, err = r.device.CreateDeviceLocalBuffer(r.pd, r.queue, r.pool, asBytes(indices), vk.BufferUsageIndexBuffer); err != nil {
			return err
		}
		r.indexCount = uint32(len(indices))

		if r.setLayout, err = r.device.CreateDescriptorSetLayout([]vk.DescriptorBinding{
			{Binding: 0, Type: vk.DescriptorUniformBuffer, Count: 1, Stages: vk.ShaderStageVertex},
		}); err != nil {
			return err
		}
		if r.pipelineLayout, err = r.device.CreatePipelineLayout([]vk.DescriptorSetLayout{r.setLayout}, 0, 0); err != nil {
			return err
		}
		if r.descPool, err = r.device.CreateDescriptorPool(framesInFlight, map[vk.DescriptorType]uint32{
			vk.DescriptorUniformBuffer: framesInFlight,
		}); err != nil {
			return err
		}

		uboSize := vk.DeviceSize(unsafe.Sizeof(mat4{}))
		r.ubos = make([]vk.AllocBuffer, framesInFlight)
		r.dsets = make([]vk.DescriptorSet, framesInFlight)
		for i := 0; i < framesInFlight; i++ {
			r.ubos[i], err = r.device.CreateBuffer(r.pd, vk.BufferConfig{
				Size: uboSize, Usage: vk.BufferUsageUniformBuffer,
				Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent, Map: true,
			})
			if err != nil {
				return err
			}
			if r.dsets[i], err = r.device.AllocateDescriptorSet(r.descPool, r.setLayout); err != nil {
				return err
			}
			r.device.UpdateBufferDescriptor(r.dsets[i], 0, vk.DescriptorUniformBuffer, r.ubos[i].Buffer, 0, uboSize)
		}

		if r.vertModule, err = r.device.CreateShaderModule(cubeVertSPV); err != nil {
			return err
		}
		if r.fragModule, err = r.device.CreateShaderModule(cubeFragSPV); err != nil {
			return err
		}
		pipelineCfg := vk.GraphicsPipelineConfig{
			Layout: r.pipelineLayout, RenderPass: r.renderPass,
			VertexShader: r.vertModule, FragShader: r.fragModule,
			Bindings: []vk.VertexInputBinding{{Binding: 0, Stride: uint32(unsafe.Sizeof(vertex{})), InputRate: vk.VertexInputRateVertex}},
			Attributes: []vk.VertexInputAttribute{
				{Location: 0, Binding: 0, Format: vk.FormatR32G32B32Sfloat, Offset: 0},
				{Location: 1, Binding: 0, Format: vk.FormatR32G32B32Sfloat, Offset: 12},
			},
			Topology: vk.TopologyTriangleList, PolygonMode: vk.PolygonFill, CullMode: vk.CullNone,
			FrontFace: vk.FrontFaceCounterClockwise, DepthTest: true, DepthWrite: true,
			Samples: r.samples,
		}
		if r.pipeline, err = r.device.CreateGraphicsPipeline(pipelineCfg); err != nil {
			return err
		}
	}

	if r.offscreen {
		return r.initOffscreen(r.offscreenWidth, r.offscreenHeight)
	}
	if err := r.createSwapchain(); err != nil {
		return err
	}
	// Per-frame synchronization is independent of the swapchain, so it is
	// allocated once here and survives swapchain recreation. (Allocating it
	// with the swapchain would zero these slices on every resize and make the
	// next vkWaitForFences call fault on a null handle.)
	r.imageAvailable = make([]vk.Semaphore, framesInFlight)
	r.inFlight = make([]vk.Fence, framesInFlight)
	for i := 0; i < framesInFlight; i++ {
		if r.imageAvailable[i], err = r.device.CreateSemaphore(); err != nil {
			return err
		}
		if r.inFlight[i], err = r.device.CreateFence(true); err != nil {
			return err
		}
	}
	return nil
}

func (r *renderer) createSwapchain() error {
	caps, err := r.pd.SurfaceCapabilities(r.surface)
	if err != nil {
		return err
	}
	extent := caps.CurrentExtent
	if extent.Width == math.MaxUint32 || extent.Width == 0 || extent.Height == 0 {
		extent = vk.Extent2D{
			Width:  clampU32(uint32(r.window.Width), caps.MinImageExtent.Width, caps.MaxImageExtent.Width),
			Height: clampU32(uint32(r.window.Height), caps.MinImageExtent.Height, caps.MaxImageExtent.Height),
		}
	}
	if extent.Width == 0 || extent.Height == 0 {
		// Some drivers briefly report a zero surface while a window is being
		// shown or restored. Never hand vkCreateImage a zero extent: that is a
		// driver-level divide-by-zero on at least one AMD build.
		return fmt.Errorf("%w (window %dx%d)", errZeroExtent, r.window.Width, r.window.Height)
	}
	if r.verbose {
		fmt.Printf("[SWAP] extent=%dx%d window=%dx%d\n", extent.Width, extent.Height, r.window.Width, r.window.Height)
	}
	minCount := caps.MinImageCount + 1
	if caps.MaxImageCount > 0 && minCount > caps.MaxImageCount {
		minCount = caps.MaxImageCount
	}
	sc, err := r.device.CreateSwapchain(vk.SwapchainConfig{
		Surface: r.surface, MinImageCount: minCount, Format: r.format, ColorSpace: r.colorSpace,
		Extent: extent, PresentMode: r.present, PreTransform: caps.CurrentTransform,
	})
	if err != nil {
		return err
	}
	r.swapchain, r.extent = sc, extent

	images, err := r.device.SwapchainImages(sc)
	if err != nil {
		return err
	}
	for _, img := range images {
		view, verr := r.device.CreateImageView(img, r.format, vk.AspectColor)
		if verr != nil {
			return verr
		}
		r.views = append(r.views, view)
	}
	if r.depth, err = r.device.CreateImage2DMipsSamples(r.pd, vk.FormatD32Sfloat, extent, vk.ImageUsageDepthStencilAttachment, 1, r.samples); err != nil {
		return err
	}
	if r.depthView, err = r.device.CreateImageView(r.depth.Image, vk.FormatD32Sfloat, vk.AspectDepth); err != nil {
		return err
	}
	if r.samples > 1 {
		if r.msaaColor, err = r.device.CreateImage2DMipsSamples(r.pd, r.format, extent, vk.ImageUsageColorAttachment, 1, r.samples); err != nil {
			return err
		}
		if r.msaaColorView, err = r.device.CreateImageView(r.msaaColor.Image, r.format, vk.AspectColor); err != nil {
			return err
		}
	}
	for _, view := range r.views {
		attachments := []vk.ImageView{view, r.depthView}
		if r.samples > 1 {
			// Render into the MSAA image, resolve into the swapchain image.
			attachments = []vk.ImageView{r.msaaColorView, r.depthView, view}
		}
		fb, ferr := r.device.CreateFramebuffer(r.renderPass, attachments, extent)
		if ferr != nil {
			return ferr
		}
		r.framebuffers = append(r.framebuffers, fb)
		sem, serr := r.device.CreateSemaphore()
		if serr != nil {
			return serr
		}
		r.renderFinished = append(r.renderFinished, sem)
	}
	return nil
}

// stepPhysics advances the body and places the window at its anchor. While
// the pointer is dragging her, the drag owns the window position (the anchor
// is synced from the window in handleInput), so it is not overwritten here.
func (r *renderer) stepPhysics(dt float32, surf []Surface) {
	wasGrounded := r.body.Grounded
	impact := r.body.Vel.Y
	r.body.Step(dt, surf, desktopBounds())
	if !wasGrounded && r.body.Grounded && impact > 400 && r.companion != nil {
		r.companion.onLanded(impact)
	}
	if !r.interact.dragging {
		tl := r.body.WindowTopLeft()
		r.window.moveTo(int32(tl.X), int32(tl.Y))
	}
	if r.verbose && r.frame%30 == 0 {
		fmt.Printf("[PHYS] feet=(%.0f,%.0f) vel=(%.0f,%.0f) state=%s grounded=%v surfaces=%d dragging=%v\n",
			r.body.Feet.X, r.body.Feet.Y, r.body.Vel.X, r.body.Vel.Y,
			r.body.AnimationState(), r.body.Grounded, len(surf), r.interact.dragging)
	}
}

func (r *renderer) draw(angle float32) error {
	fi := r.frame % framesInFlight
	dt := float32(0)
	if r.window != nil {
		dt = float32(1.0 / 60.0)
		if !r.lastFrame.IsZero() {
			dt = float32(time.Since(r.lastFrame).Seconds())
			if dt > 0.25 {
				dt = 0.25
			}
		}
		r.lastFrame = time.Now()
		r.handleInput(dt)
		if r.companion != nil {
			r.companion.drainInteractions(r.events)
			r.companion.update(dt)
			if r.verbose && r.frame%30 == 0 {
				fmt.Printf("[CORE] %s\n", describeCompanion(r.companion))
			}
		}
	}
	if r.charData != nil {
		r.poseCharacter(dt)
	}
	if r.body != nil && r.window != nil {
		// Physics runs on the window position; platforms come from tracked
		// desktop windows when enabled, plus the screen floor.
		surf := r.desktopSurfaces()
		if r.autopilot != nil {
			suspended := r.interact.dragging
			if r.companion != nil && r.companion.speaking {
				suspended = true
			}
			r.autopilot.Update(dt, r.body, surf, desktopBounds(), suspended)
		}
		// A core-requested walk/run intent re-asserts itself after the
		// autopilot (handleInput already rewrote Walk() from the keys, and
		// key input clears the intent, so the user always wins).
		r.applyActionLocomotion()
		r.stepPhysics(dt, surf)
	}
	if r.window != nil && r.window.minimized() {
		// No drawable surface while iconic; skip before touching the swapchain.
		return nil
	}
	if r.offscreen {
		// Offscreen targets are single-shot: submit, wait, read back.
		if err := r.recordAndSubmit(r.framebuffers[0], r.cmds[0], 0, angle, 0, 0); err != nil {
			return err
		}
		if err := r.queue.WaitIdle(); err != nil {
			return err
		}
		r.frame++
		return r.readbackPixels()
	}
	if err := r.device.WaitFence(r.inFlight[fi], math.MaxUint64); err != nil {
		return err
	}
	if r.swapchain == 0 {
		// A previous recreation failed (typically a transient zero extent).
		// Rebuild before acquiring; the frame is skipped until the surface has
		// a real size again.
		if err := r.createSwapchain(); err != nil {
			if errors.Is(err, errZeroExtent) {
				return nil
			}
			return err
		}
	}
	imgIndex, res := r.device.AcquireNextImage(r.swapchain, r.imageAvailable[fi], math.MaxUint64)
	if r.verbose && r.frame < 5 {
		fmt.Printf("frame %d: acquire=%s image=%d\n", r.frame, res, imgIndex)
	}
	if res == vk.ErrorOutOfDateKHR {
		if r.verbose {
			fmt.Printf("[SWAP] acquire out of date, recreating (window %dx%d)\n", r.window.Width, r.window.Height)
		}
		if err := r.recreateSwapchain(); err != nil {
			if errors.Is(err, errZeroExtent) {
				return nil
			}
			return err
		}
		return nil
	} else if !res.Ok() && res != vk.SuboptimalKHR {
		return fmt.Errorf("acquire: %s", res)
	}
	if err := r.device.ResetFence(r.inFlight[fi]); err != nil {
		return err
	}

	if err := r.recordAndSubmit(r.framebuffers[imgIndex], r.cmds[fi], fi, angle, r.renderFinished[imgIndex], r.inFlight[fi]); err != nil {
		return err
	}
	pres := r.queue.Present(r.swapchain, imgIndex, r.renderFinished[imgIndex])
	if r.verbose && r.frame < 5 {
		fmt.Printf("frame %d: present=%s\n", r.frame, pres)
	}
	if pres == vk.ErrorOutOfDateKHR || pres == vk.SuboptimalKHR {
		if r.verbose {
			fmt.Printf("[SWAP] present %s, recreating (window %dx%d)\n", pres, r.window.Width, r.window.Height)
		}
		if err := r.recreateSwapchain(); err != nil {
			if errors.Is(err, errZeroExtent) {
				return nil
			}
			return err
		}
		return nil
	}
	r.frame++
	return nil
}

// recordAndSubmit records the current scene (character or cube) into cmd
// targeting fb and submits it. fi is the frame slot cmd belongs to: the
// character's descriptor sets and UBOs are per-slot, so recording into cmd
// while binding another slot's set would present an empty frame. signal/fence
// may be zero (offscreen path, which waits idle afterwards).
func (r *renderer) recordAndSubmit(fb vk.Framebuffer, cmd vk.CommandBuffer, fi int, angle float32, signal vk.Semaphore, fence vk.Fence) error {
	if err := cmd.Reset(); err != nil {
		return err
	}
	if err := cmd.Begin(0); err != nil {
		return err
	}
	area := vk.Rect2D{Extent: r.extent}
	cmd.BeginRenderPass(r.renderPass, fb, area, []vk.ClearValue{
		vk.ClearColor(r.clearColor[0], r.clearColor[1], r.clearColor[2], r.clearColor[3]), vk.ClearDepthStencil(1.0, 0),
	})
	cmd.SetViewport(vk.Viewport{Width: float32(r.extent.Width), Height: float32(r.extent.Height), MaxDepth: 1})
	cmd.SetScissor(area)

	if r.char != nil {
		r.updateCharacter(fi, r.characterViewProj())
		r.recordCharacter(fi)
	} else {
		proj := perspective4(float32(math.Pi)/3, float32(r.extent.Width)/float32(r.extent.Height), 0.1, 100)
		view := translation4(0, 0, -4)
		model := mul4(rotationY4(angle), rotationX4(angle*0.5))
		mvp := mul4(proj, mul4(view, model))
		vk.CopyToMapped(r.ubos[fi].Mapped, asBytes(mvp[:]))
		cmd.BindPipeline(r.pipeline)
		cmd.BindDescriptorSet(r.pipelineLayout, 0, r.dsets[fi])
		cmd.BindVertexBuffer(r.vertexBuffer.Buffer, 0)
		cmd.BindIndexBuffer(r.indexBuffer.Buffer, 0, vk.IndexTypeUint16)
		cmd.DrawIndexed(r.indexCount, 1, 0, 0, 0)
	}
	cmd.EndRenderPass()
	if err := cmd.End(); err != nil {
		return err
	}

	cfg := vk.SubmitConfig{Command: cmd}
	if signal != 0 || fence != 0 {
		cfg.Wait = r.imageAvailable[fi]
		cfg.WaitStage = vk.StageColorAttachmentOutput
		cfg.Signal = signal
		cfg.Fence = fence
	}
	return r.queue.Submit(cfg)
}

func (r *renderer) recreateSwapchain() error {
	_ = r.device.WaitIdle()
	for _, sem := range r.renderFinished {
		r.device.DestroySemaphore(sem)
	}
	for _, fb := range r.framebuffers {
		r.device.DestroyFramebuffer(fb)
	}
	r.device.DestroyImageView(r.depthView)
	r.device.DestroyImage(r.depth)
	for _, v := range r.views {
		r.device.DestroyImageView(v)
	}
	r.device.DestroySwapchain(r.swapchain)
	r.renderFinished, r.framebuffers, r.views = nil, nil, nil
	// Clear the handles we just destroyed. If createSwapchain fails (for
	// example a transient zero extent), draw sees swapchain == 0 and retries
	// instead of acquiring from a dead swapchain, and destroy does not free
	// the same handles twice.
	r.swapchain = 0
	r.depthView = 0
	r.depth = vk.AllocImage{}
	if r.msaaColorView != 0 {
		r.device.DestroyImageView(r.msaaColorView)
	}
	if r.msaaColor.Image != 0 {
		r.device.DestroyImage(r.msaaColor)
	}
	r.msaaColorView = 0
	r.msaaColor = vk.AllocImage{}
	return r.createSwapchain()
}

func (r *renderer) destroy() {
	if r.device != 0 {
		_ = r.device.WaitIdle()
	}
	r.destroyCharacter()
	for i := range r.inFlight {
		if r.inFlight[i] != 0 {
			r.device.DestroyFence(r.inFlight[i])
		}
		if i < len(r.imageAvailable) && r.imageAvailable[i] != 0 {
			r.device.DestroySemaphore(r.imageAvailable[i])
		}
	}
	for _, sem := range r.renderFinished {
		r.device.DestroySemaphore(sem)
	}
	for _, fb := range r.framebuffers {
		r.device.DestroyFramebuffer(fb)
	}
	if r.depthView != 0 {
		r.device.DestroyImageView(r.depthView)
	}
	if r.depth.Image != 0 {
		r.device.DestroyImage(r.depth)
	}
	if r.msaaColorView != 0 {
		r.device.DestroyImageView(r.msaaColorView)
	}
	if r.msaaColor.Image != 0 {
		r.device.DestroyImage(r.msaaColor)
	}
	for _, v := range r.views {
		r.device.DestroyImageView(v)
	}
	if r.colorView != 0 {
		r.device.DestroyImageView(r.colorView)
	}
	if r.color.Image != 0 {
		r.device.DestroyImage(r.color)
	}
	if r.readback.Buffer != 0 {
		r.device.DestroyBuffer(r.readback)
	}
	if r.swapchain != 0 {
		r.device.DestroySwapchain(r.swapchain)
	}
	if r.pipeline != 0 {
		r.device.DestroyPipeline(r.pipeline)
	}
	if r.vertModule != 0 {
		r.device.DestroyShaderModule(r.vertModule)
	}
	if r.fragModule != 0 {
		r.device.DestroyShaderModule(r.fragModule)
	}
	for _, u := range r.ubos {
		if u.Buffer != 0 {
			r.device.DestroyBuffer(u)
		}
	}
	if r.descPool != 0 {
		r.device.DestroyDescriptorPool(r.descPool)
	}
	if r.pipelineLayout != 0 {
		r.device.DestroyPipelineLayout(r.pipelineLayout)
	}
	if r.setLayout != 0 {
		r.device.DestroyDescriptorSetLayout(r.setLayout)
	}
	if r.vertexBuffer.Buffer != 0 {
		r.device.DestroyBuffer(r.vertexBuffer)
	}
	if r.indexBuffer.Buffer != 0 {
		r.device.DestroyBuffer(r.indexBuffer)
	}
	if r.pool != 0 {
		r.device.DestroyCommandPool(r.pool)
	}
	if r.renderPass != 0 {
		r.device.DestroyRenderPass(r.renderPass)
	}
	if r.device != 0 {
		r.device.Destroy()
	}
	if r.surface != 0 {
		r.instance.DestroySurface(r.surface)
	}
	if r.hasMessenger {
		r.messenger.Destroy()
	}
	if r.instance != 0 {
		r.instance.Destroy()
	}
}

// pickSamples returns the largest power-of-two sample count up to want that
// every mask supports (VkSampleCountFlags uses one bit per count).
func pickSamples(want uint32, masks ...uint32) uint32 {
	mask := ^uint32(0)
	for _, m := range masks {
		mask &= m
	}
	s := uint32(1)
	for s*2 <= want && mask&(s*2) != 0 {
		s *= 2
	}
	return s
}

func chooseFormat(pd vk.PhysicalDevice, surf vk.SurfaceKHR) (vk.Format, uint32) {
	formats, _ := pd.SurfaceFormats(surf)
	for _, f := range formats {
		if f.Format == vk.FormatB8G8R8A8Unorm && f.ColorSpace == vk.ColorSpaceSRGBNonlinear {
			return f.Format, f.ColorSpace
		}
	}
	if len(formats) > 0 {
		return formats[0].Format, formats[0].ColorSpace
	}
	return vk.FormatB8G8R8A8Unorm, vk.ColorSpaceSRGBNonlinear
}

func choosePresentMode(pd vk.PhysicalDevice, surf vk.SurfaceKHR) vk.PresentMode {
	modes, _ := pd.SurfacePresentModes(surf)
	// FIFO is universally supported and blocks on the display; MAILBOX can
	// drop frames when nothing consumes them.
	for _, m := range modes {
		if m == vk.PresentModeFIFO {
			return m
		}
	}
	return vk.PresentModeFIFO
}

func clampU32(v, lo, hi uint32) uint32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func asBytes[T any](s []T) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*int(unsafe.Sizeof(s[0])))
}

// cubeGeometry returns 24 vertices (4 per face, distinct face colours) and 36
// triangle indices.
func cubeGeometry() ([]vertex, []uint16) {
	type face struct {
		normal [3]float32
		color  [3]float32
	}
	faces := []face{
		{[3]float32{1, 0, 0}, [3]float32{0.90, 0.28, 0.25}},
		{[3]float32{-1, 0, 0}, [3]float32{0.20, 0.70, 0.75}},
		{[3]float32{0, 1, 0}, [3]float32{0.35, 0.78, 0.35}},
		{[3]float32{0, -1, 0}, [3]float32{0.75, 0.30, 0.75}},
		{[3]float32{0, 0, 1}, [3]float32{0.30, 0.45, 0.90}},
		{[3]float32{0, 0, -1}, [3]float32{0.85, 0.75, 0.25}},
	}
	var verts []vertex
	var idx []uint16
	for _, f := range faces {
		n := f.normal
		// Build two tangents orthogonal to the normal.
		up := [3]float32{0, 1, 0}
		if n[1] != 0 {
			up = [3]float32{1, 0, 0}
		}
		t1 := cross(n, up)
		t2 := cross(n, t1)
		base := uint16(len(verts))
		for _, s := range [][2]float32{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
			verts = append(verts, vertex{
				Pos: [3]float32{
					n[0] + t1[0]*s[0] + t2[0]*s[1],
					n[1] + t1[1]*s[0] + t2[1]*s[1],
					n[2] + t1[2]*s[0] + t2[2]*s[1],
				},
				Color: f.color,
			})
		}
		idx = append(idx, base, base+1, base+2, base, base+2, base+3)
	}
	return verts, idx
}

func cross(a, b [3]float32) [3]float32 {
	return [3]float32{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
