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

// maiVRMPath points at the real VRM 1.0 asset shipped with the project.
func maiVRMPath() string {
	return filepath.Join("..", "..", "internal", "server", "static", "assets", "mai.vrm")
}

func TestLoadMAI(t *testing.T) {
	path := maiVRMPath()
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load(%q): %v", path, err)
	}

	if got, want := len(doc.Meshes), 3; got != want {
		t.Errorf("meshes = %d, want %d", got, want)
	}
	if got, want := len(doc.Materials), 8; got != want {
		t.Errorf("materials = %d, want %d", got, want)
	}
	if got, want := len(doc.Images), 13; got != want {
		t.Errorf("images = %d, want %d", got, want)
	}
	if got, want := len(doc.Textures), 13; got != want {
		t.Errorf("textures = %d, want %d", got, want)
	}
	for i, img := range doc.Images {
		if len(img.Data) == 0 {
			t.Errorf("image %d has no data", i)
		}
		if !strings.HasPrefix(img.MimeType, "image/") {
			t.Errorf("image %d MimeType = %q", i, img.MimeType)
		}
	}
	for i, mat := range doc.Materials {
		if mat.MToon == nil {
			t.Errorf("material %d (%q) has no MToon data", i, mat.Name)
		}
	}

	if doc.VRM == nil {
		t.Fatal("VRM info is nil")
	}
	if doc.VRM.Version != "1" {
		t.Errorf("VRM version = %q, want \"1\"", doc.VRM.Version)
	}
	if doc.VRM.Title != "mai" {
		t.Errorf("VRM title = %q, want \"mai\"", doc.VRM.Title)
	}
	// The full VRM 1.0 humanoid vocabulary has 55 bones including the optional
	// "jaw"; mai.vrm defines 54 bones (no jaw). The task brief said 55, but the
	// file itself has 54 entries in humanoid.humanBones.
	if got, want := len(doc.VRM.HumanoidBones), 54; got != want {
		t.Errorf("humanoid bones = %d, want %d", got, want)
	}
	for _, bone := range []string{"hips", "head", "leftUpperArm", "rightUpperLeg"} {
		node, ok := doc.VRM.HumanoidBones[bone]
		if !ok {
			t.Errorf("humanoid is missing %q", bone)
			continue
		}
		if node < 0 || node >= len(doc.Nodes) {
			t.Errorf("humanoid bone %q maps to node %d, out of range", bone, node)
		}
	}

	if len(doc.Skins) == 0 {
		t.Fatal("no skins")
	}
	for i, skin := range doc.Skins {
		if len(skin.Joints) == 0 {
			t.Errorf("skin %d has no joints", i)
		}
		if got, want := len(skin.InverseBind), 16*len(skin.Joints); got != want {
			t.Errorf("skin %d inverse bind floats = %d, want %d", i, got, want)
		}
	}

	if len(doc.Meshes[0].Primitives) == 0 {
		t.Fatal("first mesh has no primitives")
	}
	p := doc.Meshes[0].Primitives[0]
	if len(p.Positions) == 0 || len(p.Positions)%3 != 0 {
		t.Fatalf("first primitive positions length = %d", len(p.Positions))
	}
	vertices := len(p.Positions) / 3
	if got := len(p.Normals); got != len(p.Positions) {
		t.Errorf("normals floats = %d, want %d", got, len(p.Positions))
	}
	if got := len(p.UVs); got != vertices*2 {
		t.Errorf("uv floats = %d, want %d", got, vertices*2)
	}
	if got := len(p.Joints); got != vertices*4 {
		t.Errorf("joints = %d, want %d", got, vertices*4)
	}
	if got := len(p.Weights); got != vertices*4 {
		t.Errorf("weights = %d, want %d", got, vertices*4)
	}
	if len(p.Indices) == 0 {
		t.Fatal("first primitive has no indices")
	}
	for i, idx := range p.Indices {
		if int(idx) >= vertices {
			t.Fatalf("index %d = %d, vertex count %d", i, idx, vertices)
		}
	}
	if p.Material < 0 || p.Material >= len(doc.Materials) {
		t.Errorf("first primitive material = %d", p.Material)
	}
	t.Logf("parsed: %d meshes, %d materials, %d textures, %d images, %d nodes, %d skins, %d humanoid bones",
		len(doc.Meshes), len(doc.Materials), len(doc.Textures), len(doc.Images),
		len(doc.Nodes), len(doc.Skins), len(doc.VRM.HumanoidBones))
}

// TestLoadPlainGLTFNormalizedWeights exercises the plain .gltf path, data:
// buffers, normalized integer weights, ubyte joints and ushort indices, none
// of which mai.vrm covers.
func TestLoadPlainGLTFNormalizedWeights(t *testing.T) {
	buf := make([]byte, 66)
	putF32 := func(off int, v float32) {
		binary.LittleEndian.PutUint32(buf[off:], math.Float32bits(v))
	}
	positions := [9]float32{0, 0, 0, 1, 0, 0, 0, 1, 0}
	for i, v := range positions {
		putF32(i*4, v)
	}
	copy(buf[36:], []byte{
		255, 0, 0, 0,
		128, 127, 0, 0,
		0, 0, 255, 0,
	})
	copy(buf[48:], []byte{
		0, 1, 0, 0,
		1, 2, 0, 0,
		2, 0, 0, 0,
	})
	binary.LittleEndian.PutUint16(buf[60:], 0)
	binary.LittleEndian.PutUint16(buf[62:], 1)
	binary.LittleEndian.PutUint16(buf[64:], 2)

	uri := "data:application/octet-stream;base64," + base64.StdEncoding.EncodeToString(buf)
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "buffers": [{"byteLength": 66, "uri": "` + uri + `"}],
  "bufferViews": [
    {"buffer": 0, "byteOffset": 0, "byteLength": 36},
    {"buffer": 0, "byteOffset": 36, "byteLength": 12},
    {"buffer": 0, "byteOffset": 48, "byteLength": 12},
    {"buffer": 0, "byteOffset": 60, "byteLength": 6}
  ],
  "accessors": [
    {"bufferView": 0, "componentType": 5126, "count": 3, "type": "VEC3"},
    {"bufferView": 1, "componentType": 5121, "normalized": true, "count": 3, "type": "VEC4"},
    {"bufferView": 2, "componentType": 5121, "count": 3, "type": "VEC4"},
    {"bufferView": 3, "componentType": 5123, "count": 3, "type": "SCALAR"}
  ],
  "meshes": [{"name": "tri", "primitives": [{
    "attributes": {"POSITION": 0, "WEIGHTS_0": 1, "JOINTS_0": 2},
    "indices": 3
  }]}],
  "nodes": [{"name": "tri", "mesh": 0}]
}`
	path := filepath.Join(t.TempDir(), "model.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p := doc.Meshes[0].Primitives[0]
	if len(p.Positions) != 9 || p.Positions[3] != 1 {
		t.Fatalf("positions = %v", p.Positions)
	}
	if len(p.Weights) != 12 {
		t.Fatalf("weights = %v", p.Weights)
	}
	if p.Weights[0] != 1 {
		t.Errorf("weights[0] = %v, want 1", p.Weights[0])
	}
	if got, want := p.Weights[4], float32(128.0/255.0); math.Abs(float64(got-want)) > 1e-6 {
		t.Errorf("weights[4] = %v, want %v", got, want)
	}
	if got, want := p.Weights[5], float32(127.0/255.0); math.Abs(float64(got-want)) > 1e-6 {
		t.Errorf("weights[5] = %v, want %v", got, want)
	}
	if len(p.Joints) != 12 || p.Joints[1] != 1 || p.Joints[5] != 2 || p.Joints[8] != 2 {
		t.Errorf("joints = %v", p.Joints)
	}
	if len(p.Indices) != 3 || p.Indices[0] != 0 || p.Indices[2] != 2 {
		t.Errorf("indices = %v", p.Indices)
	}
}

// TestLoadVRM0Extension is a synthetic 0.x file: the repo has no real VRM 0.x
// asset, so this covers the extension mapping without one.
func TestLoadVRM0Extension(t *testing.T) {
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "nodes": [{"name": "a"}, {"name": "b"}, {"name": "c"}, {"name": "d"}],
  "materials": [{"name": "m"}],
  "textures": [{"source": 0}, {"source": 0}, {"source": 0}],
  "images": [{"uri": "data:image/png;base64,iVBORw0KGgo="}],
  "extensions": {"VRM": {
    "meta": {"title": "zero"},
    "humanoid": {"humanBones": [
      {"bone": "hips", "node": 0},
      {"bone": "leftThumbProximal", "node": 1},
      {"bone": "leftThumbIntermediate", "node": 2},
      {"bone": "leftThumbDistal", "node": 3}
    ]},
    "materialProperties": [{
      "name": "m",
      "shader": "VRM/MToon",
      "floatProperties": {"_ShadeShift": 0.25, "_ShadeToony": 0.75, "_RimFresnelPower": 3.5, "_OutlineWidth": 4},
      "vectorProperties": {
        "_Color": [0.2, 0.3, 0.4, 1],
        "_ShadeColor": [0.1, 0.2, 0.3, 1],
        "_RimColor": [0.4, 0.5, 0.6, 1],
        "_OutlineColor": [0.7, 0.8, 0.9, 1]
      },
      "textureProperties": {"_MainTex": 2, "_ShadeTexture": 1}
    }]
  }}
}`
	path := filepath.Join(t.TempDir(), "zero.gltf")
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
	if doc.VRM.Version != "0" || doc.VRM.Title != "zero" {
		t.Errorf("VRM = %+v", doc.VRM)
	}
	wantBones := map[string]int{
		"hips":                0,
		"leftThumbMetacarpal": 1,
		"leftThumbProximal":   2,
		"leftThumbDistal":     3,
	}
	for name, node := range wantBones {
		if got := doc.VRM.HumanoidBones[name]; got != node {
			t.Errorf("bone %q = %d, want %d", name, got, node)
		}
	}
	mat := doc.Materials[0]
	if mat.BaseColorTexture != 2 {
		t.Errorf("base color texture = %d, want direct index 2 (no x3 scaling)", mat.BaseColorTexture)
	}
	if mat.BaseColorFactor != [4]float32{0.2, 0.3, 0.4, 1} {
		t.Errorf("base color = %v", mat.BaseColorFactor)
	}
	if mat.MToon == nil {
		t.Fatal("MToon is nil")
	}
	if mat.MToon.ShadeColorFactor != [3]float32{0.1, 0.2, 0.3} {
		t.Errorf("shade color = %v", mat.MToon.ShadeColorFactor)
	}
	// VRM 0.x _ShadeTexture is a plain glTF texture index, like _MainTex.
	if mat.MToon.ShadeMultiplyTexture != 1 {
		t.Errorf("shade multiply texture = %d, want 1", mat.MToon.ShadeMultiplyTexture)
	}
	if mat.MToon.ShadingShift != 0.25 || mat.MToon.ShadingToony != 0.75 {
		t.Errorf("shading shift/toony = %v/%v", mat.MToon.ShadingShift, mat.MToon.ShadingToony)
	}
	if mat.MToon.RimFresnelPower != 3.5 {
		t.Errorf("rim fresnel = %v", mat.MToon.RimFresnelPower)
	}
	if got, want := mat.MToon.OutlineWidth, float32(0.04); math.Abs(float64(got-want)) > 1e-6 {
		t.Errorf("outline width = %v, want %v", got, want)
	}
}

func TestSparseAccessorRejected(t *testing.T) {
	gltfJSON := `{
  "asset": {"version": "2.0"},
  "accessors": [{"componentType": 5126, "count": 3, "type": "VEC3",
    "sparse": {"count": 1, "indices": {"componentType": 5123}, "values": {}}}],
  "meshes": [{"primitives": [{"attributes": {"POSITION": 0}}]}]
}`
	path := filepath.Join(t.TempDir(), "sparse.gltf")
	if err := os.WriteFile(path, []byte(gltfJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "sparse") {
		t.Fatalf("Load error = %v, want a sparse accessor error", err)
	}
}

func TestLoadMalformedGLB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.vrm")
	// "glTF" magic plus version, but the 12-byte header is truncated.
	data := []byte{'g', 'l', 'T', 'F', 2, 0, 0, 0}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load succeeded on a truncated GLB")
	}
}
