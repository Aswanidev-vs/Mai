//go:build windows

// Render pass construction and the offscreen render+readback target.
//
// The offscreen path is the ground truth for automated verification: it runs
// the same pipeline and drawing as the window path, then copies the color
// image into host memory and writes a PNG. Window presentation problems can
// then be debugged separately from rendering problems.
package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime"
	"unsafe"

	vk "github.com/user/mai/native/third_party/vk"
	vulkan "github.com/user/mai/native/third_party/vulkan"
)

// createRenderPass builds a single-subpass color+depth render pass. finalLayout
// is PRESENT_SRC_KHR for a swapchain target and TRANSFER_SRC_OPTIMAL for an
// offscreen image that will be read back. With samples > 1 the color and depth
// attachments are multisampled and resolved into a single-sample attachment:
// attachment 0 is MSAA color, 1 is MSAA depth, 2 is the resolve target (which
// receives finalLayout). The swapchain image or readback image is always the
// resolve target.
func (r *renderer) createRenderPass(colorFormat, depthFormat vk.Format, finalLayout vk.ImageLayout, samples uint32) (vk.RenderPass, error) {
	if samples < 1 {
		samples = 1
	}
	color := vulkan.VkAttachmentDescription{
		Format:         vulkan.VkFormat(colorFormat),
		Samples:        vulkan.VkSampleCountFlagBits(samples),
		LoadOp:         vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpClear),
		StoreOp:        vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpStore),
		StencilLoadOp:  vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpDontCare),
		StencilStoreOp: vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpDontCare),
		InitialLayout:  vulkan.VkImageLayout(vk.LayoutUndefined),
		FinalLayout:    vulkan.VkImageLayout(finalLayout),
	}
	attachments := []vulkan.VkAttachmentDescription{
		color,
		{
			Format:         vulkan.VkFormat(depthFormat),
			Samples:        vulkan.VkSampleCountFlagBits(samples),
			LoadOp:         vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpClear),
			StoreOp:        vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpDontCare),
			StencilLoadOp:  vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpDontCare),
			StencilStoreOp: vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpDontCare),
			InitialLayout:  vulkan.VkImageLayout(vk.LayoutUndefined),
			FinalLayout:    vulkan.VkImageLayout(vk.LayoutDepthStencilAttachmentOptimal),
		},
	}
	var resolveRef vulkan.VkAttachmentReference
	if samples > 1 {
		// The multisampled attachment is only ever read by the resolve, so
		// its contents can be discarded after the subpass (Vulkan guide:
		// MSAA storeOp DONT_CARE + in-subpass resolve).
		attachments[0].StoreOp = vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpDontCare)
		attachments[0].FinalLayout = vulkan.VkImageLayout(vk.LayoutColorAttachmentOptimal)
		attachments = append(attachments, vulkan.VkAttachmentDescription{
			Format:         vulkan.VkFormat(colorFormat),
			Samples:        vulkan.VkSampleCountFlagBits(vk.SampleCount1),
			LoadOp:         vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpDontCare),
			StoreOp:        vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpStore),
			StencilLoadOp:  vulkan.VkAttachmentLoadOp(vk.AttachmentLoadOpDontCare),
			StencilStoreOp: vulkan.VkAttachmentStoreOp(vk.AttachmentStoreOpDontCare),
			InitialLayout:  vulkan.VkImageLayout(vk.LayoutUndefined),
			FinalLayout:    vulkan.VkImageLayout(finalLayout),
		})
		resolveRef = vulkan.VkAttachmentReference{Attachment: 2, Layout: vulkan.VkImageLayout(vk.LayoutColorAttachmentOptimal)}
	}
	colorRef := vulkan.VkAttachmentReference{Attachment: 0, Layout: vulkan.VkImageLayout(vk.LayoutColorAttachmentOptimal)}
	depthRef := vulkan.VkAttachmentReference{Attachment: 1, Layout: vulkan.VkImageLayout(vk.LayoutDepthStencilAttachmentOptimal)}
	subpass := vulkan.VkSubpassDescription{
		PipelineBindPoint:       vulkan.VkPipelineBindPoint(vk.BindPointGraphics),
		ColorAttachmentCount:    1,
		PColorAttachments:       unsafe.Pointer(&colorRef),
		PDepthStencilAttachment: unsafe.Pointer(&depthRef),
	}
	if samples > 1 {
		subpass.PResolveAttachments = unsafe.Pointer(&resolveRef)
	}
	dependency := vulkan.VkSubpassDependency{
		SrcSubpass:    vk.SubpassExternal,
		DstSubpass:    0,
		SrcStageMask:  vk.StageColorAttachmentOutput | vk.StageEarlyFragmentTests,
		DstStageMask:  vk.StageColorAttachmentOutput | vk.StageEarlyFragmentTests,
		DstAccessMask: vk.AccessColorAttachmentWrite | vk.AccessDepthStencilAttachmentWrite,
	}
	ci := vulkan.VkRenderPassCreateInfo{
		SType:           vulkan.VkStructureType(38), // VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO
		AttachmentCount: uint32(len(attachments)),
		PAttachments:    unsafe.Pointer(&attachments[0]),
		SubpassCount:    1,
		PSubpasses:      unsafe.Pointer(&subpass),
		DependencyCount: 1,
		PDependencies:   unsafe.Pointer(&dependency),
	}
	var rp vulkan.VkRenderPass
	res := vk.Result(vulkan.VkCreateRenderPass(vulkan.VkDevice(r.device), unsafe.Pointer(&ci), nil, unsafe.Pointer(&rp)))
	runtime.KeepAlive(attachments)
	runtime.KeepAlive(&colorRef)
	runtime.KeepAlive(&depthRef)
	runtime.KeepAlive(&resolveRef)
	runtime.KeepAlive(&subpass)
	runtime.KeepAlive(&dependency)
	runtime.KeepAlive(&ci)
	if res != vk.Success {
		return 0, fmt.Errorf("vkCreateRenderPass: %s", res)
	}
	return vk.RenderPass(rp), nil
}

// initOffscreen creates the color/depth attachments and the host-visible
// readback buffer for -offscreen mode. With MSAA the color image is the
// single-sample resolve target that gets read back, and a multisampled image
// is the actual render attachment.
func (r *renderer) initOffscreen(width, height uint32) error {
	r.extent = vk.Extent2D{Width: width, Height: height}
	r.offscreen = true

	var err error
	r.color, err = r.device.CreateImage2D(r.pd, r.format, r.extent, vk.ImageUsageColorAttachment|vk.ImageUsageTransferSrc)
	if err != nil {
		return err
	}
	if r.colorView, err = r.device.CreateImageView(r.color.Image, r.format, vk.AspectColor); err != nil {
		return err
	}
	if r.samples > 1 {
		if r.msaaColor, err = r.device.CreateImage2DMipsSamples(r.pd, r.format, r.extent, vk.ImageUsageColorAttachment, 1, r.samples); err != nil {
			return err
		}
		if r.msaaColorView, err = r.device.CreateImageView(r.msaaColor.Image, r.format, vk.AspectColor); err != nil {
			return err
		}
	}
	if r.depth, err = r.device.CreateImage2DMipsSamples(r.pd, vk.FormatD32Sfloat, r.extent, vk.ImageUsageDepthStencilAttachment, 1, r.samples); err != nil {
		return err
	}
	if r.depthView, err = r.device.CreateImageView(r.depth.Image, vk.FormatD32Sfloat, vk.AspectDepth); err != nil {
		return err
	}
	views := []vk.ImageView{r.colorView, r.depthView}
	if r.samples > 1 {
		views = []vk.ImageView{r.msaaColorView, r.depthView, r.colorView}
	}
	fb, err := r.device.CreateFramebuffer(r.renderPass, views, r.extent)
	if err != nil {
		return err
	}
	r.framebuffers = append(r.framebuffers, fb)
	r.readback, err = r.device.CreateBuffer(r.pd, vk.BufferConfig{
		Size:       vk.DeviceSize(width) * vk.DeviceSize(height) * 4,
		Usage:      vk.BufferUsageTransferDst,
		Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent,
		Map:        true,
	})
	return err
}

// readbackPixels copies the rendered color image (already in
// TRANSFER_SRC_OPTIMAL after the render pass) into host memory and hands the
// BGRA pixels to the renderer's present callback.
func (r *renderer) readbackPixels() error {
	cmd := r.cmds[0]
	if err := cmd.Reset(); err != nil {
		return err
	}
	if err := cmd.Begin(vk.CommandBufferOneTimeSubmit); err != nil {
		return err
	}
	region := vulkan.VkBufferImageCopy{
		ImageSubresource: vulkan.VkImageSubresourceLayers{
			AspectMask:     vulkan.VkImageAspectFlags(vk.AspectColor),
			MipLevel:       0,
			BaseArrayLayer: 0,
			LayerCount:     1,
		},
		ImageExtent: vulkan.VkExtent3D{Width: r.extent.Width, Height: r.extent.Height, Depth: 1},
	}
	vulkan.VkCmdCopyImageToBuffer(
		vulkan.VkCommandBuffer(cmd),
		vulkan.VkImage(r.color.Image),
		vulkan.VkImageLayout(vk.LayoutTransferSrcOptimal),
		vulkan.VkBuffer(r.readback.Buffer),
		1,
		unsafe.Pointer(&region),
	)
	runtime.KeepAlive(&region)
	if err := cmd.End(); err != nil {
		return err
	}
	if err := r.queue.Submit(vk.SubmitConfig{Command: cmd}); err != nil {
		return err
	}
	if err := r.queue.WaitIdle(); err != nil {
		return err
	}

	raw := unsafe.Slice((*byte)(r.readback.Mapped), int(r.extent.Width)*int(r.extent.Height)*4)
	if debugCharacter {
		// Exact coverage of the rendered model against the clear color, read
		// straight from the GPU copy (no external image tooling involved).
		c := r.clearColor
		cb := [3]int{int(c[2]*255 + 0.5), int(c[1]*255 + 0.5), int(c[0]*255 + 0.5)}
		near := func(v int, ref int) bool { d := v - ref; return d >= -2 && d <= 2 }
		var nonClear int
		minX, minY, maxX, maxY := int(r.extent.Width), int(r.extent.Height), -1, -1
		for y := 0; y < int(r.extent.Height); y++ {
			for x := 0; x < int(r.extent.Width); x++ {
				p := raw[(y*int(r.extent.Width)+x)*4:]
				if near(int(p[0]), cb[0]) && near(int(p[1]), cb[1]) && near(int(p[2]), cb[2]) {
					continue
				}
				nonClear++
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
		fmt.Printf("[VRM] rendered coverage: %d of %d pixels, bbox (%d,%d)-(%d,%d)\n",
			nonClear, int(r.extent.Width)*int(r.extent.Height), minX, minY, maxX, maxY)
	}
	return r.presentFrame(raw, r.extent.Width, r.extent.Height)
}

// writePNG is the default present callback: BGRA -> RGBA, saved as a PNG.
func writePNG(path string, raw []byte, w, h uint32) error {
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	for i := 0; i < int(w)*int(h); i++ {
		img.Pix[i*4+0] = raw[i*4+2]
		img.Pix[i*4+1] = raw[i*4+1]
		img.Pix[i*4+2] = raw[i*4+0]
		img.Pix[i*4+3] = 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
