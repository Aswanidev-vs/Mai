//go:build windows

// Character rendering: uploads a parsed VRM (see vrm_character.go for the
// adapter) as skinned vertex/index buffers with per-material textures, and
// draws it with the MToon-subset pipeline.
package main

import (
	"math"
	"unsafe"

	vk "github.com/user/mai/native/third_party/vk"
	vulkan "github.com/user/mai/native/third_party/vulkan"
)

// maxJoints caps the joint palette declared in the shader (mat4 joints[256]).
const maxJoints = 256

// debugCharacter prints the loaded model inventory and per-frame coverage;
// enabled by -verbose.
var debugCharacter = false

// debugPrimitive, when >= 0, draws only that primitive (bisecting which
// primitive rasterizes).
var debugPrimitive = -1

// characterVertex is the interleaved skinned vertex layout (56 bytes).
type characterVertex struct {
	Pos     [3]float32
	Normal  [3]float32
	UV      [2]float32
	Joints  [4]uint16
	Weights [4]float32
}

type characterTexture struct {
	Width, Height uint32
	RGBA          []byte // RGBA8, row-major, top-down
}

type characterMaterial struct {
	BaseColor    [4]float32
	Shade        [3]float32
	Toony        float32
	Shift        float32
	AlphaCutoff  float32
	AlphaMode    int // 0 = OPAQUE, 1 = MASK, 2 = BLEND
	Texture      int // index into characterData.Textures, -1 = none
	ShadeTexture int // MToon shadeMultiplyTexture, index into Textures, -1 = none
}

type characterMesh struct {
	Vertices []characterVertex
	Indices  []uint32
	Material int
	Node     int // node that instantiates this primitive

	// Morph targets (expressions). Only meshes with targets carry these;
	// they are blended on the CPU into a host-visible vertex buffer.
	MorphPositions [][]float32 // per target: len(Vertices)*3
	MorphNormals   [][]float32 // per target: len(Vertices)*3, may be nil
	MorphWeights   []float32   // current weight per target
	MorphSources   [][]morphSource
	BaseVertices   []characterVertex
}

// morphSource contributes to one morph target's weight.
type morphSource struct {
	Expression string
	Weight     float32
}

// appendTargetSource adds a source to the per-target source list.
func appendTargetSource(sources [][]morphSource, target int, src morphSource) [][]morphSource {
	for len(sources) <= target {
		sources = append(sources, nil)
	}
	sources[target] = append(sources[target], src)
	return sources
}

// expressionBind drives one morph target of one mesh.
type expressionBind struct {
	Mesh   int
	Target int
	Weight float32
}

// expressionDef is one VRM expression (aa, blink, happy, ...).
type expressionDef struct {
	Binds []expressionBind
}

// springJointDef and springBoneDef are the adapter's spring-bone input.
type springJointDef struct {
	Node         int
	Stiffness    float32
	GravityPower float32
	DragForce    float32
	HitRadius    float32
	GravityDir   [3]float32
}

type springBoneDef struct {
	Name           string
	Joints         []springJointDef
	ColliderGroups []int
}

// nodeTRS is one node's local transform.
type nodeTRS struct {
	Translation [3]float32
	Rotation    [4]float32
	Scale       [3]float32
}

// characterNode is the hierarchy the per-frame pose evaluation walks.
type characterNode struct {
	Children []int
	Rest     nodeTRS
}

// characterData is the renderer-ready form of one VRM model: geometry,
// materials, decoded textures, the current joint palette and world bounds.
type characterData struct {
	Meshes        []characterMesh
	Materials     []characterMaterial
	Textures      []characterTexture
	JointMatrices []mat4
	BoundsMin     [3]float32
	BoundsMax     [3]float32
	Hitboxes      []capsule
	HitboxDefs    []hitboxDef
	HeadJoint     int // palette index of the head joint, -1 if unknown

	// Skeleton state for per-frame posing.
	Nodes        []characterNode
	Parents      []int32
	Local        []nodeTRS // current pose; starts at the rest pose
	Humanoid     map[string]int
	PaletteNodes []int  // palette index -> node index
	InverseBind  []mat4 // per palette entry
	Global       []mat4 // scratch: world matrix per node

	// Expressions (morph target blends keyed by VRM expression name).
	Expressions map[string]expressionDef
	ExprWeights map[string]float32

	// Spring bones (hair physics).
	SpringChains    []springChain
	SpringColliders [][]springCollider
}

// hitboxDef is a capsule definition tied to two humanoid bones, so the
// capsules can be rebuilt from the posed skeleton every frame.
type hitboxDef struct {
	Part   bodyPart
	BoneA  string
	BoneB  string
	Radius float32
}

// updateHitboxes rebuilds the interaction capsules from the current global node
// transforms: hitboxes always match the rendered pose, not a stale rest pose.
func (d *characterData) updateHitboxes() {
	if len(d.HitboxDefs) == 0 {
		return
	}
	d.Hitboxes = d.Hitboxes[:0]
	for _, def := range d.HitboxDefs {
		na, okA := d.Humanoid[def.BoneA]
		nb, okB := d.Humanoid[def.BoneB]
		if !okA || !okB || na >= len(d.Global) || nb >= len(d.Global) {
			continue
		}
		a, b := d.Global[na], d.Global[nb]
		d.Hitboxes = append(d.Hitboxes, capsule{
			Part:   def.Part,
			A:      [3]float32{a[12], a[13], a[14]},
			B:      [3]float32{b[12], b[13], b[14]},
			Radius: def.Radius,
		})
	}
}

// setExpression sets one expression weight (0..1). Lip sync, blink and emotion
// all drive expressions through this.
func (d *characterData) setExpression(name string, weight float32) {
	if weight < 0 {
		weight = 0
	}
	if weight > 1 {
		weight = 1
	}
	if d.ExprWeights == nil {
		d.ExprWeights = map[string]float32{}
	}
	d.ExprWeights[name] = weight
}

// blendMorphs recomputes morph target weights from the expression state and
// rewrites the vertices of every mesh that changed.
func (d *characterData) blendMorphs() {
	for mi := range d.Meshes {
		m := &d.Meshes[mi]
		if len(m.MorphPositions) == 0 {
			continue
		}
		changed := false
		for ti := range m.MorphWeights {
			var w float32
			if ti < len(m.MorphSources) {
				for _, src := range m.MorphSources[ti] {
					w += d.ExprWeights[src.Expression] * src.Weight
				}
			}
			if w > 1 {
				w = 1
			}
			if w != m.MorphWeights[ti] {
				m.MorphWeights[ti] = w
				changed = true
			}
		}
		if !changed {
			continue
		}
		copy(m.Vertices, m.BaseVertices)
		for ti, w := range m.MorphWeights {
			if w == 0 || ti >= len(m.MorphPositions) {
				continue
			}
			pos := m.MorphPositions[ti]
			for v := range m.Vertices {
				m.Vertices[v].Pos[0] += pos[v*3] * w
				m.Vertices[v].Pos[1] += pos[v*3+1] * w
				m.Vertices[v].Pos[2] += pos[v*3+2] * w
			}
			if ti < len(m.MorphNormals) && len(m.MorphNormals[ti]) >= len(m.Vertices)*3 {
				nrm := m.MorphNormals[ti]
				for v := range m.Vertices {
					m.Vertices[v].Normal[0] += nrm[v*3] * w
					m.Vertices[v].Normal[1] += nrm[v*3+1] * w
					m.Vertices[v].Normal[2] += nrm[v*3+2] * w
				}
			}
		}
	}
}

// updateJointMatrices evaluates the node hierarchy from the current local
// pose and rebuilds the joint palette (jointMatrix = global x inverseBind).
// Animation and spring bones write into Local before this runs.
func (d *characterData) updateJointMatrices() {
	for i := range d.Global {
		d.Global[i] = identity4()
	}
	var walk func(idx int, parent mat4)
	walk = func(idx int, parent mat4) {
		if idx < 0 || idx >= len(d.Nodes) {
			return
		}
		l := d.Local[idx]
		local := mul4(translation4(l.Translation[0], l.Translation[1], l.Translation[2]),
			mul4(quaternion4(l.Rotation), scale4(l.Scale[0], l.Scale[1], l.Scale[2])))
		g := mul4(parent, local)
		d.Global[idx] = g
		for _, child := range d.Nodes[idx].Children {
			walk(child, g)
		}
	}
	for i := range d.Nodes {
		if d.Parents[i] < 0 {
			walk(i, identity4())
		}
	}
	for i, node := range d.PaletteNodes {
		if node >= 0 && node < len(d.Global) {
			d.JointMatrices[i] = mul4(d.Global[node], d.InverseBind[i])
		}
	}
	d.updateHitboxes()
}

// materialPush matches the push constant block in shaders/vrm.frag.
type materialPush struct {
	BaseColor [4]float32
	Shade     [4]float32 // rgb, w = toony
	Params    [4]float32 // x = shift, y = alphaCutoff, z = hasTexture
}

// charDraw is one indexed primitive with its material state.
type charDraw struct {
	vertexBuffer vk.AllocBuffer
	indexBuffer  vk.AllocBuffer
	indexCount   uint32
	material     int
	push         materialPush
	mesh         int            // index into characterData.Meshes
	mapped       unsafe.Pointer // host-visible vertex memory (morphable meshes)
}

// characterRender owns the GPU resources of the loaded model.
type characterRender struct {
	draws []charDraw

	setLayout0     vk.DescriptorSetLayout // frame: scene + bones
	setLayout1     vk.DescriptorSetLayout // material: base color sampler
	pipelineLayout vk.PipelineLayout
	pipelineOpaque vk.Pipeline
	pipelineBlend  vk.Pipeline
	vertModule     vk.ShaderModule
	fragModule     vk.ShaderModule

	sceneUBOs []vk.AllocBuffer // one per frame in flight
	boneUBOs  []vk.AllocBuffer
	sets0     []vk.DescriptorSet // one per frame in flight
	sets1     []vk.DescriptorSet // one per material

	sampler   vk.Sampler
	whiteView vk.ImageView
	white     vk.AllocImage
	images    []vk.AllocImage
	views     []vk.ImageView
}

var vrmVertexSize = uint32(unsafe.Sizeof(characterVertex{}))

func (r *renderer) initCharacter(data *characterData) error {
	c := &characterRender{}
	r.char = c

	// ── Pipelines ──
	var err error
	if c.setLayout0, err = r.device.CreateDescriptorSetLayout([]vk.DescriptorBinding{
		{Binding: 0, Type: vk.DescriptorUniformBuffer, Count: 1, Stages: vk.ShaderStageVertex},
		{Binding: 1, Type: vk.DescriptorUniformBuffer, Count: 1, Stages: vk.ShaderStageVertex},
	}); err != nil {
		return err
	}
	if c.setLayout1, err = r.device.CreateDescriptorSetLayout([]vk.DescriptorBinding{
		{Binding: 0, Type: vk.DescriptorCombinedImageSampler, Count: 1, Stages: vk.ShaderStageFragment},
		{Binding: 1, Type: vk.DescriptorCombinedImageSampler, Count: 1, Stages: vk.ShaderStageFragment},
	}); err != nil {
		return err
	}
	if c.pipelineLayout, err = r.device.CreatePipelineLayout([]vk.DescriptorSetLayout{c.setLayout0, c.setLayout1},
		vk.ShaderStageVertex|vk.ShaderStageFragment, uint32(unsafe.Sizeof(materialPush{}))); err != nil {
		return err
	}
	if c.vertModule, err = r.device.CreateShaderModule(vrmVertSPV); err != nil {
		return err
	}
	if c.fragModule, err = r.device.CreateShaderModule(vrmFragSPV); err != nil {
		return err
	}
	cfg := vk.GraphicsPipelineConfig{
		Layout: c.pipelineLayout, RenderPass: r.renderPass,
		VertexShader: c.vertModule, FragShader: c.fragModule,
		Bindings: []vk.VertexInputBinding{{Binding: 0, Stride: vrmVertexSize, InputRate: vk.VertexInputRateVertex}},
		Attributes: []vk.VertexInputAttribute{
			{Location: 0, Binding: 0, Format: vk.FormatR32G32B32Sfloat, Offset: 0},
			{Location: 1, Binding: 0, Format: vk.FormatR32G32B32Sfloat, Offset: 12},
			{Location: 2, Binding: 0, Format: vk.FormatR32G32Sfloat, Offset: 24},
			{Location: 3, Binding: 0, Format: vk.Format(vulkan.VK_FORMAT_R16G16B16A16_UINT), Offset: 32},
			{Location: 4, Binding: 0, Format: vk.FormatR32G32B32A32Sfloat, Offset: 40},
		},
		Topology: vk.TopologyTriangleList, PolygonMode: vk.PolygonFill, CullMode: vk.CullNone,
		FrontFace: vk.FrontFaceCounterClockwise, DepthTest: true, DepthWrite: true,
		Samples: r.samples,
	}
	if c.pipelineOpaque, err = r.device.CreateGraphicsPipeline(cfg); err != nil {
		return err
	}
	cfg.Blend = true
	cfg.DepthWrite = false
	if c.pipelineBlend, err = r.device.CreateGraphicsPipeline(cfg); err != nil {
		return err
	}
	// ── Textures ──
	if c.sampler, err = r.device.CreateSampler(vk.SamplerConfig{}); err != nil {
		return err
	}
	white := []byte{255, 255, 255, 255}
	if c.white, c.whiteView, err = r.device.CreateTexture2D(r.pd, r.queue, r.pool, 1, 1, white); err != nil {
		return err
	}
	for _, tex := range data.Textures {
		img, view, terr := r.device.CreateTexture2D(r.pd, r.queue, r.pool, tex.Width, tex.Height, tex.RGBA)
		if terr != nil {
			return terr
		}
		c.images = append(c.images, img)
		c.views = append(c.views, view)
	}

	// ── Descriptor pool: frame sets + material sets ──
	pool, err := r.device.CreateDescriptorPool(uint32(framesInFlight+len(data.Materials)), map[vk.DescriptorType]uint32{
		vk.DescriptorUniformBuffer:        2 * framesInFlight,
		vk.DescriptorCombinedImageSampler: 2 * uint32(len(data.Materials)),
	})
	if err != nil {
		return err
	}
	r.charPool = pool

	// ── Frame sets: scene UBO + bone palette ──
	sceneSize := vk.DeviceSize(unsafe.Sizeof(mat4{}))
	bonesSize := vk.DeviceSize(maxJoints * unsafe.Sizeof(mat4{}))
	c.sceneUBOs = make([]vk.AllocBuffer, framesInFlight)
	c.boneUBOs = make([]vk.AllocBuffer, framesInFlight)
	c.sets0 = make([]vk.DescriptorSet, framesInFlight)
	for i := 0; i < framesInFlight; i++ {
		if c.sceneUBOs[i], err = r.device.CreateBuffer(r.pd, vk.BufferConfig{
			Size: sceneSize, Usage: vk.BufferUsageUniformBuffer,
			Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent, Map: true,
		}); err != nil {
			return err
		}
		if c.boneUBOs[i], err = r.device.CreateBuffer(r.pd, vk.BufferConfig{
			Size: bonesSize, Usage: vk.BufferUsageUniformBuffer,
			Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent, Map: true,
		}); err != nil {
			return err
		}
		if c.sets0[i], err = r.device.AllocateDescriptorSet(pool, c.setLayout0); err != nil {
			return err
		}
		r.device.UpdateBufferDescriptor(c.sets0[i], 0, vk.DescriptorUniformBuffer, c.sceneUBOs[i].Buffer, 0, sceneSize)
		r.device.UpdateBufferDescriptor(c.sets0[i], 1, vk.DescriptorUniformBuffer, c.boneUBOs[i].Buffer, 0, bonesSize)
	}

	// ── Material sets: base color + shade multiply textures ──
	c.sets1 = make([]vk.DescriptorSet, len(data.Materials))
	for i, m := range data.Materials {
		if c.sets1[i], err = r.device.AllocateDescriptorSet(pool, c.setLayout1); err != nil {
			return err
		}
		view := c.whiteView
		if m.Texture >= 0 && m.Texture < len(c.views) {
			view = c.views[m.Texture]
		}
		r.device.UpdateImageDescriptor(c.sets1[i], 0, view, c.sampler)
		shadeView := c.whiteView
		if m.ShadeTexture >= 0 && m.ShadeTexture < len(c.views) {
			shadeView = c.views[m.ShadeTexture]
		}
		r.device.UpdateImageDescriptor(c.sets1[i], 1, shadeView, c.sampler)
	}

	// ── Geometry ──
	for mi, mesh := range data.Meshes {
		var vb, ib vk.AllocBuffer
		var mapped unsafe.Pointer
		if len(mesh.MorphPositions) > 0 {
			// Morphable meshes are rewritten on the CPU every time an
			// expression changes, so their vertex memory is host-visible
			// (no staging round trip per frame).
			if vb, err = r.device.CreateBuffer(r.pd, vk.BufferConfig{
				Size:       vk.DeviceSize(len(mesh.Vertices) * int(vrmVertexSize)),
				Usage:      vk.BufferUsageVertexBuffer,
				Properties: vk.MemoryHostVisible | vk.MemoryHostCoherent,
				Map:        true,
			}); err != nil {
				return err
			}
			mapped = vb.Mapped
			vk.CopyToMapped(mapped, asBytes(mesh.Vertices))
		} else if vb, err = r.device.CreateDeviceLocalBuffer(r.pd, r.queue, r.pool, asBytes(mesh.Vertices), vk.BufferUsageVertexBuffer); err != nil {
			return err
		}
		if ib, err = r.device.CreateDeviceLocalBuffer(r.pd, r.queue, r.pool, asBytes(mesh.Indices), vk.BufferUsageIndexBuffer); err != nil {
			return err
		}
		m := data.Materials[mesh.Material]
		push := materialPush{BaseColor: m.BaseColor, Shade: [4]float32{m.Shade[0], m.Shade[1], m.Shade[2], m.Toony}}
		push.Params[0] = m.Shift
		push.Params[1] = m.AlphaCutoff
		push.Params[3] = float32(m.AlphaMode)
		if m.Texture >= 0 {
			push.Params[2] = 1
		}
		c.draws = append(c.draws, charDraw{
			vertexBuffer: vb, indexBuffer: ib, indexCount: uint32(len(mesh.Indices)),
			material: mesh.Material, push: push, mesh: mi, mapped: mapped,
		})
	}
	return nil
}

// characterCamera frames the model: the camera sits on +Z looking down -Z,
// centered on the model's bounds and far enough back to fit its height.
func (r *renderer) characterCamera() camera {
	min, max := r.charData.BoundsMin, r.charData.BoundsMax
	cx := (min[0] + max[0]) / 2
	cy := (min[1] + max[1]) / 2
	cz := (min[2] + max[2]) / 2
	modelHeight := max[1] - min[1]
	if modelHeight <= 0 {
		modelHeight = 1.5
	}
	fov := float32(math.Pi) / 3
	dist := modelHeight*0.5/float32(math.Tan(float64(fov)/2))*1.15 + (max[2]-min[2])*0.5
	return camera{
		Eye:    [3]float32{cx, cy, cz + dist},
		Center: [3]float32{cx, cy, cz},
		Up:     [3]float32{0, 1, 0},
		FovY:   fov,
		Aspect: float32(r.extent.Width) / float32(r.extent.Height),
	}
}

// gazeTarget is the head pitch/yaw that points her face at the viewer's
// camera. Positive pitch looks down and positive yaw turns toward +X; the
// camera sits at mid-body height, so the pitch is what stops her staring over
// the user's head. It uses last frame's joint matrices (one frame of lag).
func (r *renderer) gazeTarget() (pitch, yaw float32) {
	d := r.charData
	if d == nil {
		return 0, 0
	}
	node, ok := d.Humanoid["head"]
	if !ok || node < 0 || node >= len(d.Global) {
		return 0, 0
	}
	m := d.Global[node]
	if m[15] == 0 {
		return 0, 0
	}
	cam := r.characterCamera().Eye
	dz := cam[2] - m[14]
	if dz < 0.05 {
		return 0, 0
	}
	return float32(math.Atan2(float64(m[13]-cam[1]), float64(dz))),
		float32(math.Atan2(float64(cam[0]-m[12]), float64(dz)))
}

// characterViewProj is the projection used to draw the model.
func (r *renderer) characterViewProj() mat4 {
	c := r.characterCamera()
	return mul4(perspective4(c.FovY, c.Aspect, 0.01, 100), lookAt4(c.Eye, c.Center, c.Up))
}

// updateCharacter uploads the current camera and joint palette for frame fi.
func (r *renderer) updateCharacter(fi int, viewProj mat4) {
	c := r.char
	if c == nil || fi >= len(c.sets0) {
		return
	}
	vk.CopyToMapped(c.sceneUBOs[fi].Mapped, asBytes(viewProj[:]))
	joints := r.charData.JointMatrices
	bones := unsafe.Slice((*mat4)(c.boneUBOs[fi].Mapped), maxJoints)
	for i := range bones {
		bones[i] = identity4()
	}
	for i := 0; i < len(joints) && i < maxJoints; i++ {
		bones[i] = joints[i]
	}
	// Head-pat reaction: a decaying nod applied in the head joint's local
	// space (pivots at the head origin). Hair spring joints are not children of
	// the head yet, so only the head and face move; Phase 5 adds spring bones.
	if r.interact.headPatTimer > 0 && r.charData.HeadJoint >= 0 && r.charData.HeadJoint < maxJoints {
		t := 1 - r.interact.headPatTimer/headPatDuration
		angle := float32(math.Sin(float64(t*math.Pi*4))) * 0.10 * (1 - t)
		bones[r.charData.HeadJoint] = mul4(bones[r.charData.HeadJoint], rotationX4(angle))
	}
}

// recordCharacter records every primitive of the model. Blend materials are
// drawn last so they composite over the opaque body.
func (r *renderer) recordCharacter(fi int) {
	c := r.char
	cmd := r.cmds[fi]
	cmd.BindDescriptorSet(c.pipelineLayout, 0, c.sets0[fi])
	for _, blendPass := range []bool{false, true} {
		if blendPass {
			cmd.BindPipeline(c.pipelineBlend)
		} else {
			cmd.BindPipeline(c.pipelineOpaque)
		}
		for di, d := range c.draws {
			if debugPrimitive >= 0 && di != debugPrimitive {
				continue
			}
			// MASK materials belong to the opaque pass; they discard inside
			// the shader. Only BLEND needs the blended pipeline.
			if (r.charData.Materials[d.material].AlphaMode == 2) != blendPass {
				continue
			}
			if d.mapped != nil {
				// Morph targets were blended on the CPU this frame.
				vk.CopyToMapped(d.mapped, asBytes(r.charData.Meshes[d.mesh].Vertices))
			}
			cmd.BindDescriptorSet(c.pipelineLayout, 1, c.sets1[d.material])
			cmd.PushConstants(c.pipelineLayout, vk.ShaderStageVertex|vk.ShaderStageFragment, 0,
				unsafe.Pointer(&d.push), uint32(unsafe.Sizeof(d.push)))
			cmd.BindVertexBuffer(d.vertexBuffer.Buffer, 0)
			cmd.BindIndexBuffer(d.indexBuffer.Buffer, 0, vk.IndexTypeUint32)
			cmd.DrawIndexed(d.indexCount, 1, 0, 0, 0)
		}
	}
}

func (r *renderer) destroyCharacter() {
	c := r.char
	if c == nil {
		return
	}
	for _, d := range c.draws {
		r.device.DestroyBuffer(d.vertexBuffer)
		r.device.DestroyBuffer(d.indexBuffer)
	}
	for _, u := range c.sceneUBOs {
		r.device.DestroyBuffer(u)
	}
	for _, u := range c.boneUBOs {
		r.device.DestroyBuffer(u)
	}
	for _, img := range c.images {
		r.device.DestroyImage(img)
	}
	for _, v := range c.views {
		r.device.DestroyImageView(v)
	}
	if c.white.Image != 0 {
		r.device.DestroyImage(c.white)
	}
	if c.whiteView != 0 {
		r.device.DestroyImageView(c.whiteView)
	}
	if c.sampler != 0 {
		r.device.DestroySampler(c.sampler)
	}
	if c.pipelineBlend != 0 {
		r.device.DestroyPipeline(c.pipelineBlend)
	}
	if c.pipelineOpaque != 0 {
		r.device.DestroyPipeline(c.pipelineOpaque)
	}
	if c.vertModule != 0 {
		r.device.DestroyShaderModule(c.vertModule)
	}
	if c.fragModule != 0 {
		r.device.DestroyShaderModule(c.fragModule)
	}
	if r.charPool != 0 {
		r.device.DestroyDescriptorPool(r.charPool)
	}
	if c.pipelineLayout != 0 {
		r.device.DestroyPipelineLayout(c.pipelineLayout)
	}
	if c.setLayout0 != 0 {
		r.device.DestroyDescriptorSetLayout(c.setLayout0)
	}
	if c.setLayout1 != 0 {
		r.device.DestroyDescriptorSetLayout(c.setLayout1)
	}
	r.char = nil
}
