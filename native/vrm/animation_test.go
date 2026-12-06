package vrm

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assetPath(name string) string {
	return filepath.Join("..", "..", "internal", "server", "static", "assets", name)
}

// TestLoadVRMAAnimation loads a real VRMA clip: animations plus the
// VRMC_vrm_animation humanoid retargeting map.
func TestLoadVRMAAnimation(t *testing.T) {
	path := assetPath("idle_loop.vrma")
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load(%q): %v", path, err)
	}
	if len(doc.Animations) < 1 {
		t.Fatalf("animations = %d, want >= 1", len(doc.Animations))
	}
	anim := doc.Animations[0]
	if len(anim.Channels) == 0 {
		t.Fatal("animation has no channels")
	}
	if len(anim.Samplers) == 0 {
		t.Fatal("animation has no samplers")
	}
	for _, name := range []string{"hips", "head"} {
		node, ok := doc.AnimationHumanoid[name]
		if !ok {
			t.Errorf("AnimationHumanoid is missing %q", name)
			continue
		}
		if node < 0 || node >= len(doc.Nodes) {
			t.Errorf("AnimationHumanoid[%q] = %d, out of range", name, node)
		}
	}
	for si, s := range anim.Samplers {
		if len(s.Input) == 0 {
			t.Errorf("sampler %d has no keyframe times", si)
			continue
		}
		for i := 1; i < len(s.Input); i++ {
			if s.Input[i] < s.Input[i-1] {
				t.Errorf("sampler %d input is not monotonic at %d: %v > %v", si, i, s.Input[i-1], s.Input[i])
				break
			}
		}
		if len(s.Output) == 0 {
			t.Errorf("sampler %d has no output values", si)
		}
	}
	for ci, ch := range anim.Channels {
		if ch.Node < 0 || ch.Node >= len(doc.Nodes) {
			t.Errorf("channel %d node = %d, out of range", ci, ch.Node)
		}
		if ch.Sampler < 0 || ch.Sampler >= len(anim.Samplers) {
			t.Errorf("channel %d sampler = %d, out of range", ci, ch.Sampler)
		}
	}
	t.Logf("idle_loop.vrma: %d animation(s), %d channels, %d samplers, %d humanoid bones",
		len(doc.Animations), len(anim.Channels), len(anim.Samplers), len(doc.AnimationHumanoid))
}

// TestLoadMAIMorphsExpressionsSpringBones covers the VRM 1.0 extensions on the
// real avatar asset.
func TestLoadMAIMorphsExpressionsSpringBones(t *testing.T) {
	doc, err := Load(maiVRMPath())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if doc.VRM == nil {
		t.Fatal("VRM info is nil")
	}

	if len(doc.SpringBones) == 0 {
		t.Fatal("no spring bones")
	}
	total := 0
	for i, b := range doc.SpringBones {
		total += len(b.Joints)
		for ji, j := range b.Joints {
			if j.Node < 0 || j.Node >= len(doc.Nodes) {
				t.Errorf("spring bone %d joint %d node = %d, out of range", i, ji, j.Node)
			}
		}
		for _, gi := range b.ColliderGroup {
			if gi < 0 || gi >= len(doc.SpringColliderGroups) {
				t.Errorf("spring bone %d collider group %d out of range", i, gi)
			}
		}
	}
	if total != 110 {
		t.Errorf("total spring joints = %d, want 110", total)
	}
	if len(doc.SpringColliderGroups) == 0 {
		t.Fatal("no spring collider groups")
	}
	for i, grp := range doc.SpringColliderGroups {
		for ci, c := range grp.Colliders {
			if c.Node < 0 || c.Node >= len(doc.Nodes) {
				t.Errorf("collider group %d collider %d node = %d, out of range", i, ci, c.Node)
			}
			if c.Radius <= 0 {
				t.Errorf("collider group %d collider %d radius = %v", i, ci, c.Radius)
			}
		}
	}

	for _, name := range []string{"aa", "ih", "ou", "ee", "oh", "blink", "happy"} {
		if _, ok := doc.VRM.Expressions[name]; !ok {
			t.Errorf("expressions are missing %q", name)
		}
	}
	for name, e := range doc.VRM.Expressions {
		for bi, b := range e.MorphTargetBinds {
			if b.Node < 0 || b.Node >= len(doc.Nodes) {
				t.Errorf("expression %q bind %d node = %d, out of range", name, bi, b.Node)
			}
			if b.Index < 0 {
				t.Errorf("expression %q bind %d index = %d", name, bi, b.Index)
			}
		}
	}

	found := false
	for _, m := range doc.Meshes {
		for _, p := range m.Primitives {
			verts := len(p.Positions) / 3
			for ti, mt := range p.Targets {
				if verts > 0 && len(mt.Positions) == verts*3 && len(mt.Normals) == verts*3 {
					found = true
					t.Logf("morph target %d on a primitive with %d vertices", ti, verts)
				}
			}
		}
	}
	if !found {
		t.Error("no primitive has a morph target with POSITION/NORMAL of len(vertices)*3")
	}

	t.Logf("mai.vrm: %d spring bones, %d spring joints, %d collider groups, %d expressions",
		len(doc.SpringBones), total, len(doc.SpringColliderGroups), len(doc.VRM.Expressions))
}

// TestAnimationAndMorphTargetsSynthetic covers interpolation normalization,
// weights channels, mesh.weights and morph target decoding.
func TestAnimationAndMorphTargetsSynthetic(t *testing.T) {
	buf := make([]byte, 144)
	putF32 := func(off int, v float32) {
		binary.LittleEndian.PutUint32(buf[off:], math.Float32bits(v))
	}
	for i, v := range []float32{0, 1} { // input keyframe times
		putF32(i*4, v)
	}
	for i, v := range []float32{0, 0, 0, 1, 2, 3} { // translation output
		putF32(8+i*4, v)
	}
	for i, v := range []float32{0, 0, 0, 1, 1, 0, 0, 0} { // rotation output
		putF32(32+i*4, v)
	}
	for i := 0; i < 9; i++ { // morph POSITION deltas
		putF32(64+i*4, float32(i)*0.5)
	}
	for i := 0; i < 9; i++ { // morph NORMAL deltas
		putF32(100+i*4, float32(i)*0.25)
	}
	for i, v := range []float32{0.25, 0.75} { // weights output
		putF32(136+i*4, v)
	}
	uri := "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(buf)
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "buffers": [{"byteLength": 144, "uri": "` + uri + `"}],
  "bufferViews": [
    {"buffer": 0, "byteOffset": 0, "byteLength": 8},
    {"buffer": 0, "byteOffset": 8, "byteLength": 24},
    {"buffer": 0, "byteOffset": 32, "byteLength": 32},
    {"buffer": 0, "byteOffset": 64, "byteLength": 36},
    {"buffer": 0, "byteOffset": 100, "byteLength": 36},
    {"buffer": 0, "byteOffset": 136, "byteLength": 8}
  ],
  "accessors": [
    {"bufferView": 0, "componentType": 5126, "count": 2, "type": "SCALAR"},
    {"bufferView": 1, "componentType": 5126, "count": 2, "type": "VEC3"},
    {"bufferView": 2, "componentType": 5126, "count": 2, "type": "VEC4"},
    {"bufferView": 3, "componentType": 5126, "count": 3, "type": "VEC3"},
    {"bufferView": 4, "componentType": 5126, "count": 3, "type": "VEC3"},
    {"componentType": 5126, "count": 3, "type": "VEC3"},
    {"bufferView": 5, "componentType": 5126, "count": 2, "type": "SCALAR"}
  ],
  "meshes": [{"name": "m", "weights": [0.25], "primitives": [{
    "attributes": {"POSITION": 5},
    "targets": [{"POSITION": 3, "NORMAL": 4}]
  }]}],
  "nodes": [{"name": "n", "mesh": 0}],
  "animations": [{
    "name": "clip",
    "channels": [
      {"sampler": 0, "target": {"node": 0, "path": "translation"}},
      {"sampler": 1, "target": {"node": 0, "path": "rotation"}},
      {"sampler": 2, "target": {"node": 0, "path": "weights"}}
    ],
    "samplers": [
      {"input": 0, "output": 1, "interpolation": "step"},
      {"input": 0, "output": 2},
      {"input": 0, "output": 6, "interpolation": "cubicSpline"}
    ]
  }]
}`
	path := filepath.Join(t.TempDir(), "anim.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(doc.Animations) != 1 {
		t.Fatalf("animations = %d", len(doc.Animations))
	}
	anim := doc.Animations[0]
	if len(anim.Channels) != 3 || len(anim.Samplers) != 3 {
		t.Fatalf("channels/samplers = %d/%d", len(anim.Channels), len(anim.Samplers))
	}
	wantInterp := []string{"STEP", "LINEAR", "CUBICSPLINE"}
	for i, want := range wantInterp {
		if got := anim.Samplers[i].Interpolation; got != want {
			t.Errorf("sampler %d interpolation = %q, want %q", i, got, want)
		}
	}
	if got := anim.Samplers[0].Input; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("input = %v", got)
	}
	if got := anim.Samplers[0].Output; len(got) != 6 || got[3] != 1 || got[5] != 3 {
		t.Errorf("translation output = %v", got)
	}
	for i, want := range []string{"translation", "rotation", "weights"} {
		if anim.Channels[i].Path != want || anim.Channels[i].Node != 0 || anim.Channels[i].Sampler != i {
			t.Errorf("channel %d = %+v", i, anim.Channels[i])
		}
	}

	mesh := doc.Meshes[0]
	if len(mesh.Weights) != 1 || mesh.Weights[0] != 0.25 {
		t.Errorf("mesh weights = %v", mesh.Weights)
	}
	p := mesh.Primitives[0]
	if len(p.Targets) != 1 {
		t.Fatalf("targets = %d", len(p.Targets))
	}
	if got := p.Targets[0].Positions; len(got) != 9 || got[1] != 0.5 || got[8] != 4 {
		t.Errorf("target positions = %v", got)
	}
	if got := p.Targets[0].Normals; len(got) != 9 || got[1] != 0.25 || got[8] != 2 {
		t.Errorf("target normals = %v", got)
	}
}

// TestAnimationNodeOutOfRange verifies that a channel targeting a missing node
// is rejected.
func TestAnimationNodeOutOfRange(t *testing.T) {
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "nodes": [{"name": "n"}],
  "accessors": [
    {"componentType": 5126, "count": 1, "type": "SCALAR"},
    {"componentType": 5126, "count": 1, "type": "VEC3"}
  ],
  "animations": [{
    "channels": [{"sampler": 0, "target": {"node": 5, "path": "translation"}}],
    "samplers": [{"input": 0, "output": 1}]
  }]
}`
	path := filepath.Join(t.TempDir(), "bad_anim.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("Load error = %v, want an out-of-range node error", err)
	}
}

// TestVRM0ExpressionsAndSpringBones covers the 0.x preset mapping and the
// secondaryAnimation normalization on a synthetic file (the repo has no real
// VRM 0.x asset).
func TestVRM0ExpressionsAndSpringBones(t *testing.T) {
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "nodes": [{"name": "face", "mesh": 0}],
  "meshes": [{"name": "face", "primitives": [{
    "attributes": {"POSITION": 0},
    "targets": [{"POSITION": 0}]
  }]}],
  "accessors": [{"componentType": 5126, "count": 3, "type": "VEC3"}],
  "extensions": {"VRM": {
    "meta": {"title": "zero-anim"},
    "humanoid": {"humanBones": []},
    "blendShapeMaster": {"blendShapeGroups": [
      {"name": "A", "presetName": "A", "binds": [{"mesh": 0, "index": 0, "weight": 0.5}]},
      {"name": "Joy", "presetName": "Joy", "isBinary": true, "binds": [{"mesh": 0, "index": 0}]},
      {"name": "Blink_L", "presetName": "Blink_L", "binds": []},
      {"name": "custom", "presetName": "unknown", "binds": []}
    ]},
    "secondaryAnimation": {
      "boneGroups": [{
        "comment": "hair",
        "stiffiness": 2,
        "gravityPower": 0.5,
        "gravityDir": [0, 0, -1],
        "dragForce": 0.1,
        "hitRadius": 0.03,
        "bones": [0],
        "colliderGroups": [0]
      }],
      "colliderGroups": [{"node": 0, "colliders": [{"offset": [0, 0.1, 0], "radius": 0.2}]}]
    }
  }}
}`
	path := filepath.Join(t.TempDir(), "zero_anim.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if doc.VRM == nil {
		t.Fatal("VRM info is nil")
	}
	exprs := doc.VRM.Expressions
	if e, ok := exprs["aa"]; !ok || len(e.MorphTargetBinds) != 1 {
		t.Fatalf("aa = %+v, ok %v", e, ok)
	} else if b := e.MorphTargetBinds[0]; b.Node != 0 || b.Index != 0 || b.Weight != 0.5 {
		t.Errorf("aa bind = %+v", b)
	}
	if e, ok := exprs["happy"]; !ok || !e.IsBinary {
		t.Errorf("happy = %+v, ok %v", e, ok)
	} else if b := e.MorphTargetBinds[0]; b.Weight != 1 {
		t.Errorf("happy default weight = %v, want 1", b.Weight)
	}
	for _, name := range []string{"blinkLeft", "custom"} {
		if _, ok := exprs[name]; !ok {
			t.Errorf("expressions are missing %q (have %v)", name, keys(exprs))
		}
	}

	if len(doc.SpringBones) != 1 {
		t.Fatalf("spring bones = %d", len(doc.SpringBones))
	}
	sb := doc.SpringBones[0]
	if sb.Name != "hair" || len(sb.Joints) != 1 || len(sb.ColliderGroup) != 1 || sb.ColliderGroup[0] != 0 {
		t.Fatalf("spring bone = %+v", sb)
	}
	j := sb.Joints[0]
	if j.Node != 0 || j.Stiffness != 2 || j.GravityPower != 0.5 || j.DragForce != 0.1 || j.HitRadius != 0.03 {
		t.Errorf("spring joint = %+v", j)
	}
	if j.GravityDir != [3]float32{0, 0, -1} {
		t.Errorf("gravity dir = %v", j.GravityDir)
	}
	if len(doc.SpringColliderGroups) != 1 || len(doc.SpringColliderGroups[0].Colliders) != 1 {
		t.Fatalf("collider groups = %+v", doc.SpringColliderGroups)
	}
	c := doc.SpringColliderGroups[0].Colliders[0]
	if c.Node != 0 || c.Radius != 0.2 || c.Offset != [3]float32{0, 0.1, 0} || c.Tail != [3]float32{} {
		t.Errorf("collider = %+v", c)
	}
}

// TestSpringBone1CapsuleAndInlineColliders covers capsule colliders and the
// older draft form where collider groups inline collider objects.
func TestSpringBone1CapsuleAndInlineColliders(t *testing.T) {
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "nodes": [{"name": "a"}, {"name": "b"}],
  "extensions": {"VRMC_springBone": {
    "specVersion": "1.0",
    "colliders": [{"node": 0, "shape": {"capsule": {"offset": [0, 0.1, 0], "radius": 0.2, "tail": [0, 0.5, 0]}}}],
    "colliderGroups": [
      {"name": "g0", "colliders": [0]},
      {"name": "g1", "colliders": [{"node": 1, "shape": {"sphere": {"radius": 0.3}}}]}
    ],
    "springs": [{"name": "s", "joints": [{"node": 1}], "colliderGroups": [0, 1]}]
  }}
}`
	path := filepath.Join(t.TempDir(), "spring.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(doc.SpringColliderGroups) != 2 {
		t.Fatalf("collider groups = %d", len(doc.SpringColliderGroups))
	}
	c := doc.SpringColliderGroups[0].Colliders[0]
	if c.Node != 0 || c.Radius != 0.2 || c.Offset != [3]float32{0, 0.1, 0} || c.Tail != [3]float32{0, 0.5, 0} {
		t.Errorf("capsule collider = %+v", c)
	}
	if got := doc.SpringColliderGroups[1].Colliders[0]; got.Node != 1 || got.Radius != 0.3 || got.Tail != [3]float32{} {
		t.Errorf("inline sphere collider = %+v", got)
	}
	if len(doc.SpringBones) != 1 {
		t.Fatalf("spring bones = %d", len(doc.SpringBones))
	}
	j := doc.SpringBones[0].Joints[0]
	if j.Stiffness != 1 || j.DragForce != 0.4 || j.GravityDir != [3]float32{0, -1, 0} {
		t.Errorf("joint defaults = %+v", j)
	}
	if got := doc.SpringBones[0].ColliderGroup; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("collider groups = %v", got)
	}
}

func keys(m map[string]Expression) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
