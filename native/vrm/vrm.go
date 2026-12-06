// Package vrm parses VRM 0.x and VRM 1.0 avatar files.
//
// A VRM file is a glTF 2.0 binary (GLB) container with VRM extensions. Load
// decodes the glTF core (buffers, accessors, meshes, materials, textures,
// images, nodes, skins) and the VRM humanoid/material extensions into a single
// renderer-friendly Document. Humanoid bone names are normalized to the
// VRM 1.0 vocabulary for both file versions.
package vrm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

// Document is a fully decoded VRM/glTF file.
type Document struct {
	Meshes     []Mesh
	Materials  []Material
	Textures   []Texture // glTF textures (image + sampler indices)
	Images     []Image
	Nodes      []Node
	Skins      []Skin
	Animations []Animation
	Extensions map[string]json.RawMessage // root-level extensions
	VRM        *VRMInfo

	// AnimationHumanoid maps VRM humanoid bone names to node indices for the
	// animation clip (VRMC_vrm_animation, used by .vrma files). It is nil when
	// the file has no such extension.
	AnimationHumanoid map[string]int

	// SpringBones and SpringColliderGroups are normalized from
	// VRMC_springBone (VRM 1.0) or secondaryAnimation (VRM 0.x).
	SpringBones          []SpringBone
	SpringColliderGroups []SpringColliderGroup
}

// Mesh is one glTF mesh with its primitives.
type Mesh struct {
	Name       string
	Primitives []Primitive
	Weights    []float32 // glTF mesh.weights morph target defaults
}

// Primitive is one drawable primitive. Attribute slices are flat and
// interleaved per vertex: Positions/Normals are vec3, UVs is vec2, and
// Joints/Weights are vec4.
type Primitive struct {
	Positions []float32 // vec3
	Normals   []float32 // vec3
	UVs       []float32 // vec2
	Indices   []uint32
	Joints    []uint16      // JOINTS_0, vec4 per vertex
	Weights   []float32     // WEIGHTS_0, vec4 per vertex
	Material  int           // index into Materials, -1 if none
	Targets   []MorphTarget // morph targets, in glTF target order
}

// MorphTarget is one glTF morph target: per-vertex deltas for the attributes
// this package consumes. Slices are nil when the target does not define the
// attribute.
type MorphTarget struct {
	Positions []float32 // vec3 deltas per vertex
	Normals   []float32 // vec3 deltas per vertex
}

// Material is a glTF material plus MToon parameters when present.
type Material struct {
	Name             string
	BaseColorFactor  [4]float32
	BaseColorTexture int    // index into Textures, -1 if none
	AlphaMode        string // "OPAQUE", "MASK", "BLEND"
	AlphaCutoff      float32
	DoubleSided      bool
	MToon            *MToon
}

// MToon holds the subset of MToon parameters the native renderer consumes.
type MToon struct {
	ShadeColorFactor [3]float32
	// ShadeMultiplyTexture is a glTF texture index into Document.Textures,
	// -1 when the material has none.
	ShadeMultiplyTexture int
	ShadingToony         float32
	ShadingShift         float32
	RimColorFactor       [3]float32
	RimFresnelPower      float32
	OutlineWidth         float32
	OutlineColor         [3]float32
}

// Texture references an image and a sampler by index; -1 means none.
type Texture struct {
	Image   int
	Sampler int
}

// Image is a decoded glTF image. Data is the encoded file bytes (PNG/JPEG)
// exactly as stored in the container.
type Image struct {
	Name     string
	MimeType string
	Data     []byte
}

// Node is a glTF node with its local transform.
type Node struct {
	Name        string
	Translation [3]float32
	Rotation    [4]float32 // quaternion xyzw
	Scale       [3]float32
	Children    []int
	Mesh        int // -1 if none
	Skin        int // -1 if none
}

// Skin is a glTF skin. InverseBind is 16 floats per joint in column-major
// order. Skeleton is -1 when the file does not name one.
type Skin struct {
	Joints      []int     // node indices
	InverseBind []float32 // 16 floats per joint, column-major
	Skeleton    int
}

// VRMInfo is the VRM metadata shared by both spec versions.
type VRMInfo struct {
	Version       string // "0" or "1"
	Title         string
	HumanoidBones map[string]int        // VRM 1.0 bone name -> node index
	Expressions   map[string]Expression // VRM 1.0 expression name -> expression
}

// Expression is one facial expression, normalized across VRM versions.
type Expression struct {
	Name             string
	MorphTargetBinds []ExpressionBind
	IsBinary         bool
}

// ExpressionBind drives one morph target on a mesh node.
type ExpressionBind struct {
	Node   int // mesh node index
	Index  int // morph target index
	Weight float32
}

// Load reads a .vrm (GLB) file. Plain .gltf JSON files with data: or external
// buffers are accepted too.
func Load(path string) (*Document, error) {
	c, err := readContainer(path)
	if err != nil {
		return nil, err
	}
	var g gltfDoc
	if err := json.Unmarshal(c.json, &g); err != nil {
		return nil, fmt.Errorf("vrm: %s: parse glTF JSON: %w", path, err)
	}
	if v := g.Asset.Version; v != "" && !isGltf2(v) {
		return nil, fmt.Errorf("vrm: %s: unsupported glTF version %q", path, v)
	}
	buffers, err := resolveBuffers(c, &g)
	if err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}

	doc := &Document{Extensions: g.Extensions}
	if err := decodeImages(&g, buffers, c.dir, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeTextures(&g, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeMaterials(&g, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeMeshes(&g, buffers, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeNodes(&g, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeSkins(&g, buffers, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeAnimations(&g, buffers, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	if err := decodeVRMExtensions(&g, doc); err != nil {
		return nil, fmt.Errorf("vrm: %s: %w", path, err)
	}
	return doc, nil
}

func isGltf2(v string) bool {
	return len(v) >= 2 && v[0] == '2' && v[1] == '.'
}

func decodeImages(g *gltfDoc, buffers [][]byte, dir string, doc *Document) error {
	doc.Images = make([]Image, len(g.Images))
	for i, im := range g.Images {
		out := Image{Name: im.Name, MimeType: im.MimeType}
		switch {
		case im.BufferView != nil:
			vi := *im.BufferView
			if vi < 0 || vi >= len(g.BufferViews) {
				return fmt.Errorf("image %d: bufferView %d out of range", i, vi)
			}
			view := g.BufferViews[vi]
			if view.Buffer < 0 || view.Buffer >= len(buffers) {
				return fmt.Errorf("image %d: bufferView %d references buffer %d out of range", i, vi, view.Buffer)
			}
			buf := buffers[view.Buffer]
			if view.ByteOffset < 0 || view.ByteLength < 0 || view.ByteOffset > len(buf) || view.ByteLength > len(buf)-view.ByteOffset {
				return fmt.Errorf("image %d: bufferView %d outside buffer", i, vi)
			}
			out.Data = append([]byte(nil), buf[view.ByteOffset:view.ByteOffset+view.ByteLength]...)
		case im.URI != "":
			data, err := readURIBytes(im.URI, dir)
			if err != nil {
				return fmt.Errorf("image %d: %w", i, err)
			}
			out.Data = data
		default:
			return fmt.Errorf("image %d: neither bufferView nor uri", i)
		}
		if out.MimeType == "" {
			out.MimeType = sniffImageMime(out.Data)
		}
		doc.Images[i] = out
	}
	return nil
}

func sniffImageMime(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}):
		return "image/png"
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8:
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF8")):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func decodeTextures(g *gltfDoc, doc *Document) error {
	doc.Textures = make([]Texture, len(g.Textures))
	for i, t := range g.Textures {
		tex := Texture{Image: -1, Sampler: -1}
		if t.Source != nil {
			if *t.Source < 0 || *t.Source >= len(g.Images) {
				return fmt.Errorf("texture %d: source %d out of range", i, *t.Source)
			}
			tex.Image = *t.Source
		}
		if t.Sampler != nil {
			if *t.Sampler < 0 || *t.Sampler >= len(g.Samplers) {
				return fmt.Errorf("texture %d: sampler %d out of range", i, *t.Sampler)
			}
			tex.Sampler = *t.Sampler
		}
		doc.Textures[i] = tex
	}
	return nil
}

func decodeMaterials(g *gltfDoc, doc *Document) error {
	doc.Materials = make([]Material, len(g.Materials))
	for i, m := range g.Materials {
		mat := Material{
			Name:             m.Name,
			BaseColorFactor:  [4]float32{1, 1, 1, 1},
			BaseColorTexture: -1,
			AlphaMode:        "OPAQUE",
			AlphaCutoff:      0.5,
			DoubleSided:      m.DoubleSided,
		}
		if pbr := m.PBRMetallicRoughness; pbr != nil {
			if f := pbr.BaseColorFactor; len(f) == 4 {
				mat.BaseColorFactor = [4]float32{f[0], f[1], f[2], f[3]}
			} else if len(f) != 0 {
				return fmt.Errorf("material %d: baseColorFactor has %d components, want 4", i, len(f))
			}
			if bt := pbr.BaseColorTexture; bt != nil {
				if bt.Index < 0 || bt.Index >= len(g.Textures) {
					return fmt.Errorf("material %d: baseColorTexture %d out of range", i, bt.Index)
				}
				mat.BaseColorTexture = bt.Index
			}
		}
		if m.AlphaMode != "" {
			mat.AlphaMode = m.AlphaMode
		}
		if m.AlphaCutoff != nil {
			mat.AlphaCutoff = *m.AlphaCutoff
		}
		doc.Materials[i] = mat
	}
	return nil
}

func decodeMeshes(g *gltfDoc, buffers [][]byte, doc *Document) error {
	doc.Meshes = make([]Mesh, len(g.Meshes))
	for mi, m := range g.Meshes {
		mesh := Mesh{Name: m.Name, Primitives: make([]Primitive, len(m.Primitives))}
		if len(m.Weights) > 0 {
			mesh.Weights = append([]float32(nil), m.Weights...)
		}
		for pi, p := range m.Primitives {
			prim, err := decodePrimitive(g, buffers, p)
			if err != nil {
				return fmt.Errorf("mesh %d (%q) primitive %d: %w", mi, m.Name, pi, err)
			}
			mesh.Primitives[pi] = prim
		}
		doc.Meshes[mi] = mesh
	}
	return nil
}

func decodePrimitive(g *gltfDoc, buffers [][]byte, p gltfPrimitive) (Primitive, error) {
	prim := Primitive{Material: -1}
	if p.Material != nil {
		if *p.Material < 0 || *p.Material >= len(g.Materials) {
			return prim, fmt.Errorf("material %d out of range", *p.Material)
		}
		prim.Material = *p.Material
	}
	vertexCount := -1
	checkCount := func(name string, n int) error {
		if vertexCount < 0 {
			vertexCount = n
			return nil
		}
		if n != vertexCount {
			return fmt.Errorf("%s has %d vertices, expected %d", name, n, vertexCount)
		}
		return nil
	}
	readAttr := func(name string, comps int) ([]float32, error) {
		idx, ok := p.Attributes[name]
		if !ok {
			return nil, nil
		}
		a, err := newAccessor(g, buffers, idx)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		vals, err := a.floats(comps)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := checkCount(name, a.count); err != nil {
			return nil, err
		}
		return vals, nil
	}

	var err error
	if prim.Positions, err = readAttr("POSITION", 3); err != nil {
		return prim, err
	}
	if prim.Normals, err = readAttr("NORMAL", 3); err != nil {
		return prim, err
	}
	if prim.UVs, err = readAttr("TEXCOORD_0", 2); err != nil {
		return prim, err
	}
	if prim.Weights, err = readAttr("WEIGHTS_0", 4); err != nil {
		return prim, err
	}
	if idx, ok := p.Attributes["JOINTS_0"]; ok {
		a, err := newAccessor(g, buffers, idx)
		if err != nil {
			return prim, fmt.Errorf("JOINTS_0: %w", err)
		}
		if prim.Joints, err = a.joints(); err != nil {
			return prim, fmt.Errorf("JOINTS_0: %w", err)
		}
		if err := checkCount("JOINTS_0", a.count); err != nil {
			return prim, err
		}
	}
	if p.Indices != nil {
		a, err := newAccessor(g, buffers, *p.Indices)
		if err != nil {
			return prim, fmt.Errorf("indices: %w", err)
		}
		if prim.Indices, err = a.indices(); err != nil {
			return prim, fmt.Errorf("indices: %w", err)
		}
	}
	readTarget := func(ti int, target map[string]int, name string) ([]float32, error) {
		idx, ok := target[name]
		if !ok {
			return nil, nil
		}
		a, err := newAccessor(g, buffers, idx)
		if err != nil {
			return nil, fmt.Errorf("targets[%d].%s: %w", ti, name, err)
		}
		vals, err := a.floats(3)
		if err != nil {
			return nil, fmt.Errorf("targets[%d].%s: %w", ti, name, err)
		}
		if err := checkCount(fmt.Sprintf("targets[%d].%s", ti, name), a.count); err != nil {
			return nil, err
		}
		return vals, nil
	}
	for ti, target := range p.Targets {
		mt := MorphTarget{}
		var err error
		if mt.Positions, err = readTarget(ti, target, "POSITION"); err != nil {
			return prim, err
		}
		if mt.Normals, err = readTarget(ti, target, "NORMAL"); err != nil {
			return prim, err
		}
		prim.Targets = append(prim.Targets, mt)
	}
	return prim, nil
}

func decodeNodes(g *gltfDoc, doc *Document) error {
	doc.Nodes = make([]Node, len(g.Nodes))
	for i, n := range g.Nodes {
		node := Node{
			Name:        n.Name,
			Translation: [3]float32{0, 0, 0},
			Rotation:    [4]float32{0, 0, 0, 1},
			Scale:       [3]float32{1, 1, 1},
			Children:    append([]int(nil), n.Children...),
			Mesh:        -1,
			Skin:        -1,
		}
		if n.Matrix != nil {
			if len(n.Matrix) != 16 {
				return fmt.Errorf("node %d: matrix has %d elements, want 16", i, len(n.Matrix))
			}
			node.Translation, node.Rotation, node.Scale = decomposeMatrix(n.Matrix)
		}
		if n.Translation != nil {
			if len(n.Translation) != 3 {
				return fmt.Errorf("node %d: translation has %d components, want 3", i, len(n.Translation))
			}
			node.Translation = [3]float32{n.Translation[0], n.Translation[1], n.Translation[2]}
		}
		if n.Rotation != nil {
			if len(n.Rotation) != 4 {
				return fmt.Errorf("node %d: rotation has %d components, want 4", i, len(n.Rotation))
			}
			node.Rotation = [4]float32{n.Rotation[0], n.Rotation[1], n.Rotation[2], n.Rotation[3]}
		}
		if n.Scale != nil {
			if len(n.Scale) != 3 {
				return fmt.Errorf("node %d: scale has %d components, want 3", i, len(n.Scale))
			}
			node.Scale = [3]float32{n.Scale[0], n.Scale[1], n.Scale[2]}
		}
		if n.Mesh != nil {
			if *n.Mesh < 0 || *n.Mesh >= len(g.Meshes) {
				return fmt.Errorf("node %d: mesh %d out of range", i, *n.Mesh)
			}
			node.Mesh = *n.Mesh
		}
		if n.Skin != nil {
			if *n.Skin < 0 || *n.Skin >= len(g.Skins) {
				return fmt.Errorf("node %d: skin %d out of range", i, *n.Skin)
			}
			node.Skin = *n.Skin
		}
		for _, c := range node.Children {
			if c < 0 || c >= len(g.Nodes) {
				return fmt.Errorf("node %d: child %d out of range", i, c)
			}
		}
		doc.Nodes[i] = node
	}
	return nil
}

var identity4 = [16]float32{
	1, 0, 0, 0,
	0, 1, 0, 0,
	0, 0, 1, 0,
	0, 0, 0, 1,
}

func decodeSkins(g *gltfDoc, buffers [][]byte, doc *Document) error {
	doc.Skins = make([]Skin, len(g.Skins))
	for i, s := range g.Skins {
		skin := Skin{Skeleton: -1, Joints: append([]int(nil), s.Joints...)}
		for _, j := range skin.Joints {
			if j < 0 || j >= len(g.Nodes) {
				return fmt.Errorf("skin %d: joint node %d out of range", i, j)
			}
		}
		if s.Skeleton != nil {
			if *s.Skeleton < 0 || *s.Skeleton >= len(g.Nodes) {
				return fmt.Errorf("skin %d: skeleton node %d out of range", i, *s.Skeleton)
			}
			skin.Skeleton = *s.Skeleton
		}
		if s.InverseBindMatrices != nil {
			a, err := newAccessor(g, buffers, *s.InverseBindMatrices)
			if err != nil {
				return fmt.Errorf("skin %d: inverseBindMatrices: %w", i, err)
			}
			if a.compType != compFloat {
				return fmt.Errorf("skin %d: inverseBindMatrices must be FLOAT, got component type %d", i, a.compType)
			}
			if a.comps != 16 {
				return fmt.Errorf("skin %d: inverseBindMatrices must be MAT4, got %s", i, a.def.Type)
			}
			if a.count != len(skin.Joints) {
				return fmt.Errorf("skin %d: %d inverse bind matrices for %d joints", i, a.count, len(skin.Joints))
			}
			if skin.InverseBind, err = a.floats(16); err != nil {
				return fmt.Errorf("skin %d: inverseBindMatrices: %w", i, err)
			}
		} else {
			skin.InverseBind = make([]float32, 0, len(skin.Joints)*16)
			for range skin.Joints {
				skin.InverseBind = append(skin.InverseBind, identity4[:]...)
			}
		}
		doc.Skins[i] = skin
	}
	return nil
}

// decomposeMatrix splits a glTF column-major 4x4 matrix into TRS. Negative
// determinant is represented as a negative X scale.
func decomposeMatrix(m []float32) (t [3]float32, q [4]float32, s [3]float32) {
	t = [3]float32{m[12], m[13], m[14]}
	c0 := [3]float32{m[0], m[1], m[2]}
	c1 := [3]float32{m[4], m[5], m[6]}
	c2 := [3]float32{m[8], m[9], m[10]}
	sx, sy, sz := length3(c0), length3(c1), length3(c2)
	if dot3(cross3(c0, c1), c2) < 0 {
		sx = -sx
	}
	s = [3]float32{sx, sy, sz}
	r0 := scale3(c0, safeInv(sx))
	r1 := scale3(c1, safeInv(sy))
	r2 := scale3(c2, safeInv(sz))
	q = quatFromColumns(r0, r1, r2)
	return t, q, s
}

func length3(v [3]float32) float32 {
	return float32(math.Sqrt(float64(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])))
}

func dot3(a, b [3]float32) float32 {
	return a[0]*b[0] + a[1]*b[1] + a[2]*b[2]
}

func cross3(a, b [3]float32) [3]float32 {
	return [3]float32{
		a[1]*b[2] - a[2]*b[1],
		a[2]*b[0] - a[0]*b[2],
		a[0]*b[1] - a[1]*b[0],
	}
}

func scale3(v [3]float32, f float32) [3]float32 {
	return [3]float32{v[0] * f, v[1] * f, v[2] * f}
}

func safeInv(v float32) float32 {
	if v == 0 {
		return 0
	}
	return 1 / v
}

func quatFromColumns(c0, c1, c2 [3]float32) [4]float32 {
	// Row-major rotation matrix: r[row][col].
	r00, r10, r20 := c0[0], c0[1], c0[2]
	r01, r11, r21 := c1[0], c1[1], c1[2]
	r02, r12, r22 := c2[0], c2[1], c2[2]

	var x, y, z, w float32
	trace := r00 + r11 + r22
	switch {
	case trace > 0:
		s := float32(math.Sqrt(float64(trace+1))) * 2 // 4w
		w = 0.25 * s
		x = (r21 - r12) / s
		y = (r02 - r20) / s
		z = (r10 - r01) / s
	case r00 > r11 && r00 > r22:
		s := float32(math.Sqrt(float64(1+r00-r11-r22))) * 2 // 4x
		w = (r21 - r12) / s
		x = 0.25 * s
		y = (r01 + r10) / s
		z = (r02 + r20) / s
	case r11 > r22:
		s := float32(math.Sqrt(float64(1+r11-r00-r22))) * 2 // 4y
		w = (r02 - r20) / s
		x = (r01 + r10) / s
		y = 0.25 * s
		z = (r12 + r21) / s
	default:
		s := float32(math.Sqrt(float64(1+r22-r00-r11))) * 2 // 4z
		w = (r10 - r01) / s
		x = (r02 + r20) / s
		y = (r12 + r21) / s
		z = 0.25 * s
	}
	n := float32(math.Sqrt(float64(x*x + y*y + z*z + w*w)))
	if n == 0 {
		return [4]float32{0, 0, 0, 1}
	}
	return [4]float32{x / n, y / n, z / n, w / n}
}
