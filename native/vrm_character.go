//go:build windows

// Adapter from the parsed VRM document (native/vrm) to renderer-ready data:
// interleaved skinned vertices, MToon material parameters, decoded textures
// and the rest-pose joint palette.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"

	"github.com/user/mai/native/vrm"
)

// loadCharacter parses a VRM file and converts it for the renderer.
func loadCharacter(path string) (*characterData, error) {
	doc, err := vrm.Load(path)
	if err != nil {
		return nil, err
	}
	data := &characterData{HeadJoint: -1}

	// Textures: decode every embedded image once to RGBA8.
	for i, img := range doc.Images {
		tex, err := decodeTexture(img.Data)
		if err != nil {
			return nil, fmt.Errorf("image %d (%s): %w", i, img.Name, err)
		}
		data.Textures = append(data.Textures, tex)
	}

	// Materials: glTF base color plus the MToon parameters that the shader
	// subset understands.
	for _, m := range doc.Materials {
		cm := characterMaterial{
			BaseColor:    m.BaseColorFactor,
			Shade:        [3]float32{0.6, 0.6, 0.65},
			Toony:        0.9,
			AlphaCutoff:  m.AlphaCutoff,
			Texture:      -1,
			ShadeTexture: -1,
		}
		switch m.AlphaMode {
		case "MASK":
			cm.AlphaMode = 1
		case "BLEND":
			cm.AlphaMode = 2
		}
		if m.BaseColorTexture >= 0 && m.BaseColorTexture < len(doc.Textures) {
			cm.Texture = doc.Textures[m.BaseColorTexture].Image
		}
		if m.MToon != nil {
			cm.Shade = m.MToon.ShadeColorFactor
			cm.Toony = m.MToon.ShadingToony
			cm.Shift = m.MToon.ShadingShift
			if idx := m.MToon.ShadeMultiplyTexture; idx >= 0 && idx < len(doc.Textures) {
				cm.ShadeTexture = doc.Textures[idx].Image
			}
		}
		if m.AlphaMode == "MASK" && cm.AlphaCutoff == 0 {
			cm.AlphaCutoff = 0.5
		}
		data.Materials = append(data.Materials, cm)
	}

	// Skeleton hierarchy for per-frame posing. Local starts at the rest pose;
	// animation and spring bones will mutate it before updateJointMatrices.
	data.Nodes = make([]characterNode, len(doc.Nodes))
	data.Parents = make([]int32, len(doc.Nodes))
	data.Local = make([]nodeTRS, len(doc.Nodes))
	data.Global = make([]mat4, len(doc.Nodes))
	for i := range data.Parents {
		data.Parents[i] = -1
	}
	for i, n := range doc.Nodes {
		data.Nodes[i].Children = n.Children
		data.Nodes[i].Rest = nodeTRS{Translation: n.Translation, Rotation: n.Rotation, Scale: n.Scale}
		data.Local[i] = data.Nodes[i].Rest
		for _, child := range n.Children {
			if child >= 0 && child < len(data.Parents) {
				data.Parents[child] = int32(i)
			}
		}
	}
	if doc.VRM != nil {
		data.Humanoid = doc.VRM.HumanoidBones
	}

	// Joint palette. Each skin has its own joint list, but they usually share
	// the same skeleton; dedupe by node so the palette fits the shader's
	// fixed array. Per-skin joint orders are kept as index maps so mesh
	// vertices can be rebased into the shared palette.
	paletteIndex := map[int]int{}
	skinMaps := make([][]uint16, len(doc.Skins))
	for s, skin := range doc.Skins {
		skinMaps[s] = make([]uint16, len(skin.Joints))
		for j, node := range skin.Joints {
			idx, ok := paletteIndex[node]
			if !ok {
				idx = len(data.PaletteNodes)
				paletteIndex[node] = idx
				var ib mat4
				if len(skin.InverseBind) >= (j+1)*16 {
					copy(ib[:], skin.InverseBind[j*16:(j+1)*16])
				} else {
					ib = identity4()
				}
				data.PaletteNodes = append(data.PaletteNodes, node)
				data.InverseBind = append(data.InverseBind, ib)
				data.JointMatrices = append(data.JointMatrices, identity4())
			}
			skinMaps[s][j] = uint16(idx)
		}
	}
	if len(data.PaletteNodes) > maxJoints {
		return nil, fmt.Errorf("model needs %d joints, shader palette holds %d", len(data.PaletteNodes), maxJoints)
	}
	data.updateJointMatrices()

	// Geometry: interleave the attributes the skinned shader consumes. A mesh
	// is skinned by the skin of the node that references it.
	nodeMeshIndex := map[int]int{} // VRM mesh node -> first character mesh built for it
	for nodeIdx, node := range doc.Nodes {
		if node.Mesh < 0 || node.Mesh >= len(doc.Meshes) {
			continue
		}
		var skinMap []uint16
		if node.Skin >= 0 && node.Skin < len(skinMaps) {
			skinMap = skinMaps[node.Skin]
		}
		for _, prim := range doc.Meshes[node.Mesh].Primitives {
			vertCount := len(prim.Positions) / 3
			if vertCount == 0 {
				continue
			}
			verts := make([]characterVertex, vertCount)
			for i := 0; i < vertCount; i++ {
				verts[i].Pos = [3]float32{prim.Positions[i*3], prim.Positions[i*3+1], prim.Positions[i*3+2]}
				if len(prim.Normals) >= vertCount*3 {
					verts[i].Normal = [3]float32{prim.Normals[i*3], prim.Normals[i*3+1], prim.Normals[i*3+2]}
				}
				if len(prim.UVs) >= vertCount*2 {
					verts[i].UV = [2]float32{prim.UVs[i*2], prim.UVs[i*2+1]}
				}
				if len(prim.Joints) >= vertCount*4 {
					for k := 0; k < 4; k++ {
						local := prim.Joints[i*4+k]
						if int(local) < len(skinMap) {
							verts[i].Joints[k] = skinMap[local]
						}
					}
				}
				if len(prim.Weights) >= vertCount*4 {
					verts[i].Weights = [4]float32{prim.Weights[i*4], prim.Weights[i*4+1], prim.Weights[i*4+2], prim.Weights[i*4+3]}
				} else {
					verts[i].Weights = [4]float32{1, 0, 0, 0}
				}
			}
			material := prim.Material
			if material < 0 || material >= len(data.Materials) {
				// No material: a neutral opaque default.
				data.Materials = append(data.Materials, characterMaterial{
					BaseColor: [4]float32{0.8, 0.8, 0.8, 1}, Shade: [3]float32{0.5, 0.5, 0.5},
					Toony: 0.9, Texture: -1,
				})
				material = len(data.Materials) - 1
			}
			mesh := characterMesh{
				Vertices: verts, Indices: prim.Indices, Material: material, Node: nodeIdx,
			}
			// Morph targets are kept as deltas over the base vertices.
			for _, target := range prim.Targets {
				if len(target.Positions) < vertCount*3 {
					continue
				}
				mesh.MorphPositions = append(mesh.MorphPositions, target.Positions)
				mesh.MorphNormals = append(mesh.MorphNormals, target.Normals)
				mesh.MorphWeights = append(mesh.MorphWeights, 0)
			}
			if len(mesh.MorphPositions) > 0 {
				mesh.BaseVertices = make([]characterVertex, vertCount)
				copy(mesh.BaseVertices, verts)
			}
			if _, seen := nodeMeshIndex[nodeIdx]; !seen {
				nodeMeshIndex[nodeIdx] = len(data.Meshes)
			}
			data.Meshes = append(data.Meshes, mesh)
		}
	}

	// Expressions: resolve each morph-target bind to a character mesh and
	// attach it to that target as a blend source.
	data.ExprWeights = map[string]float32{}
	if doc.VRM != nil {
		data.Expressions = map[string]expressionDef{}
		for name, expr := range doc.VRM.Expressions {
			def := expressionDef{}
			for _, bind := range expr.MorphTargetBinds {
				first, ok := nodeMeshIndex[bind.Node]
				if !ok {
					continue
				}
				// A bind applies to every primitive of the node, like three-vrm.
				for mi := first; mi < len(data.Meshes) && data.Meshes[mi].Node == bind.Node; mi++ {
					mesh := &data.Meshes[mi]
					if bind.Index < 0 || bind.Index >= len(mesh.MorphPositions) {
						continue
					}
					mesh.MorphSources = appendTargetSource(mesh.MorphSources, bind.Index,
						morphSource{Expression: name, Weight: bind.Weight})
					def.Binds = append(def.Binds, expressionBind{Mesh: mi, Target: bind.Index, Weight: bind.Weight})
				}
			}
			if len(def.Binds) > 0 {
				data.Expressions[name] = def
			}
		}
	}

	data.BoundsMin, data.BoundsMax = skinnedBounds(data)
	height := data.BoundsMax[1] - data.BoundsMin[1]
	if height <= 0 {
		height = 1.5
	}
	data.HitboxDefs = buildHitboxes(doc, height)
	data.updateHitboxes()

	// Spring bones: colliders and chains are attached to the rest skeleton.
	var springBones []springBoneDef
	for _, sb := range doc.SpringBones {
		def := springBoneDef{Name: sb.Name, ColliderGroups: sb.ColliderGroup}
		for _, j := range sb.Joints {
			def.Joints = append(def.Joints, springJointDef{
				Node: j.Node, Stiffness: j.Stiffness, GravityPower: j.GravityPower,
				DragForce: j.DragForce, HitRadius: j.HitRadius, GravityDir: j.GravityDir,
			})
		}
		if len(def.Joints) > 0 {
			springBones = append(springBones, def)
		}
	}
	var colliderGroups [][]springCollider
	for _, g := range doc.SpringColliderGroups {
		var cols []springCollider
		for _, c := range g.Colliders {
			cols = append(cols, springCollider{Node: c.Node, Radius: c.Radius, Offset: c.Offset, Tail: c.Tail})
		}
		colliderGroups = append(colliderGroups, cols)
	}
	data.initSprings(springBones, colliderGroups)
	if doc.VRM != nil {
		if head, ok := doc.VRM.HumanoidBones["head"]; ok {
			// Palette index of the head joint, for procedural head reactions.
			if idx, ok := paletteIndex[head]; ok {
				data.HeadJoint = idx
			}
		}
	}
	if debugCharacter {
		totalVerts, totalIdx := 0, 0
		for _, m := range data.Meshes {
			totalVerts += len(m.Vertices)
			totalIdx += len(m.Indices)
		}
		fmt.Printf("[VRM] %d draws, %d vertices, %d indices, %d materials, %d textures, %d joints\n",
			len(data.Meshes), totalVerts, totalIdx, len(data.Materials), len(data.Textures), len(data.JointMatrices))
		fmt.Printf("[VRM] bounds min=%v max=%v\n", data.BoundsMin, data.BoundsMax)
		morphable := 0
		for _, m := range data.Meshes {
			if len(m.MorphPositions) > 0 {
				morphable++
			}
		}
		fmt.Printf("[VRM] expressions=%d morphable meshes=%d", len(data.Expressions), morphable)
		if aa, ok := data.Expressions["aa"]; ok {
			fmt.Printf(", aa binds=%d first=%+v", len(aa.Binds), aa.Binds[0])
		}
		fmt.Println()
		for i, m := range data.Materials {
			fmt.Printf("[VRM] mat %d: base=%v shade=%v toony=%.2f shift=%.2f cutoff=%.2f mode=%d tex=%d\n",
				i, m.BaseColor, m.Shade, m.Toony, m.Shift, m.AlphaCutoff, m.AlphaMode, m.Texture)
		}
		for i, tex := range data.Textures {
			var sum, alphaSum uint64
			for p := 0; p+3 < len(tex.RGBA); p += 4 {
				sum += uint64(tex.RGBA[p]) + uint64(tex.RGBA[p+1]) + uint64(tex.RGBA[p+2])
				alphaSum += uint64(tex.RGBA[p+3])
			}
			n := uint64(len(tex.RGBA) / 4)
			fmt.Printf("[VRM] tex %d: %dx%d avgRGB=%.1f avgA=%.1f\n", i, tex.Width, tex.Height,
				float64(sum)/float64(3*n), float64(alphaSum)/float64(n))
		}
		for i, mesh := range data.Meshes {
			m := data.Materials[mesh.Material]
			passed, sampled := 0, 0
			var uMin, uMax, vMin, vMax float32 = 1, 0, 1, 0
			if m.Texture >= 0 {
				tex := data.Textures[m.Texture]
				for k := 0; k < len(mesh.Vertices) && k < 2000; k++ {
					v := mesh.Vertices[k]
					if v.UV[0] < uMin {
						uMin = v.UV[0]
					}
					if v.UV[0] > uMax {
						uMax = v.UV[0]
					}
					if v.UV[1] < vMin {
						vMin = v.UV[1]
					}
					if v.UV[1] > vMax {
						vMax = v.UV[1]
					}
					tx := int(v.UV[0] * float32(tex.Width))
					ty := int(v.UV[1] * float32(tex.Height))
					if tx < 0 || ty < 0 || tx >= int(tex.Width) || ty >= int(tex.Height) {
						continue
					}
					a := tex.RGBA[(ty*int(tex.Width)+tx)*4+3]
					sampled++
					if float32(a)/255 >= m.AlphaCutoff {
						passed++
					}
				}
			}
			fmt.Printf("[VRM] mesh %d: mat %d mode %d, alpha>=cutoff %d/%d, uv u=[%.2f,%.2f] v=[%.2f,%.2f]\n",
				i, mesh.Material, m.AlphaMode, passed, sampled, uMin, uMax, vMin, vMax)
		}
	}
	return data, nil
}

// decodeTexture converts an embedded PNG/JPEG to RGBA8, top-down.
func decodeTexture(raw []byte) (characterTexture, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return characterTexture{}, err
	}
	b := img.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	return characterTexture{Width: uint32(b.Dx()), Height: uint32(b.Dy()), RGBA: rgba.Pix}, nil
}

// buildHitboxes derives interaction capsule definitions from the humanoid
// bones. Radii are fractions of the model height so they scale with the avatar.
// The capsules themselves are rebuilt from the posed skeleton every frame by
// characterData.updateHitboxes.
func buildHitboxes(doc *vrm.Document, height float32) []hitboxDef {
	if doc.VRM == nil || len(doc.VRM.HumanoidBones) == 0 {
		return nil
	}
	has := func(name string) bool {
		_, ok := doc.VRM.HumanoidBones[name]
		return ok
	}
	var out []hitboxDef
	seg := func(a, b string, part bodyPart, radius float32) {
		if !has(a) || !has(b) {
			return
		}
		out = append(out, hitboxDef{Part: part, BoneA: a, BoneB: b, Radius: radius * height})
	}

	// Head/face/hair intentionally share one capsule: a pat anywhere on the
	// head is a head pat.
	seg("neck", "head", partHead, 0.085)
	seg("hips", "spine", partTorso, 0.095)
	seg("spine", "chest", partTorso, 0.095)
	seg("chest", "neck", partTorso, 0.09)
	for _, side := range []string{"left", "right"} {
		seg(side+"UpperArm", side+"LowerArm", partArm, 0.035)
		seg(side+"LowerArm", side+"Hand", partHand, 0.03)
		seg(side+"UpperLeg", side+"LowerLeg", partLeg, 0.05)
		seg(side+"LowerLeg", side+"Foot", partFoot, 0.045)
	}
	return out
}

// hipsHeight is the rest-pose world height of the hips, used to scale
// retargeted animation translations between skeletons.
func (d *characterData) hipsHeight() float32 {
	if n, ok := d.Humanoid["hips"]; ok && n >= 0 && n < len(d.Global) {
		return d.Global[n][13]
	}
	return 0
}

func quaternion4(q [4]float32) mat4 {
	x, y, z, w := q[0], q[1], q[2], q[3]
	m := identity4()
	m[0] = 1 - 2*(y*y+z*z)
	m[1] = 2 * (x*y + z*w)
	m[2] = 2 * (x*z - y*w)
	m[4] = 2 * (x*y - z*w)
	m[5] = 1 - 2*(x*x+z*z)
	m[6] = 2 * (y*z + x*w)
	m[8] = 2 * (x*z + y*w)
	m[9] = 2 * (y*z - x*w)
	m[10] = 1 - 2*(x*x+y*y)
	return m
}

func scale4(x, y, z float32) mat4 {
	m := identity4()
	m[0], m[5], m[10] = x, y, z
	return m
}

// skinnedBounds computes the world-space AABB of the rest-pose skinned model.
func skinnedBounds(data *characterData) ([3]float32, [3]float32) {
	min := [3]float32{math.MaxFloat32, math.MaxFloat32, math.MaxFloat32}
	max := [3]float32{-math.MaxFloat32, -math.MaxFloat32, -math.MaxFloat32}
	for _, mesh := range data.Meshes {
		for _, v := range mesh.Vertices {
			var skinned [4]float32
			for k := 0; k < 4; k++ {
				j := int(v.Joints[k])
				w := v.Weights[k]
				if w == 0 || j >= len(data.JointMatrices) {
					continue
				}
				jm := data.JointMatrices[j]
				skinned[0] += (jm[0]*v.Pos[0] + jm[4]*v.Pos[1] + jm[8]*v.Pos[2] + jm[12]) * w
				skinned[1] += (jm[1]*v.Pos[0] + jm[5]*v.Pos[1] + jm[9]*v.Pos[2] + jm[13]) * w
				skinned[2] += (jm[2]*v.Pos[0] + jm[6]*v.Pos[1] + jm[10]*v.Pos[2] + jm[14]) * w
			}
			for c := 0; c < 3; c++ {
				if skinned[c] < min[c] {
					min[c] = skinned[c]
				}
				if skinned[c] > max[c] {
					max[c] = skinned[c]
				}
			}
		}
	}
	if min[0] > max[0] {
		return [3]float32{-1, 0, -1}, [3]float32{1, 2, 1}
	}
	return min, max
}
