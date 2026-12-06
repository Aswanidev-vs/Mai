package vrm

import (
	"encoding/json"
	"fmt"
)

// VRM 0.x (legacy "VRM" root extension) subset.

type vrm0Extension struct {
	Meta struct {
		Title string `json:"title"`
	} `json:"meta"`
	Humanoid struct {
		HumanBones []vrm0Bone `json:"humanBones"`
	} `json:"humanoid"`
	MaterialProperties []vrm0Material `json:"materialProperties"`
}

type vrm0Bone struct {
	Bone string `json:"bone"`
	Node int    `json:"node"`
}

type vrm0Material struct {
	Name              string               `json:"name"`
	Shader            string               `json:"shader"`
	FloatProperties   map[string]float32   `json:"floatProperties"`
	VectorProperties  map[string][]float32 `json:"vectorProperties"`
	TextureProperties map[string]int       `json:"textureProperties"`
	KeywordMap        map[string]bool      `json:"keywordMap"`
}

func parseVRM0(raw json.RawMessage, g *gltfDoc, doc *Document) error {
	var ext vrm0Extension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return fmt.Errorf("parse VRM: %w", err)
	}
	info := &VRMInfo{
		Version:       "0",
		Title:         ext.Meta.Title,
		HumanoidBones: make(map[string]int, len(ext.Humanoid.HumanBones)),
	}
	for _, bone := range ext.Humanoid.HumanBones {
		if bone.Bone == "" {
			continue
		}
		if bone.Node < 0 || bone.Node >= len(g.Nodes) {
			return fmt.Errorf("VRM: humanoid bone %q references node %d out of range", bone.Bone, bone.Node)
		}
		name := bone.Bone
		if mapped, ok := thumbBoneRenames[name]; ok {
			name = mapped
		}
		if _, dup := info.HumanoidBones[name]; dup {
			// three-vrm ignores duplicated bone entries; keep the first.
			continue
		}
		info.HumanoidBones[name] = bone.Node
	}
	doc.VRM = info

	for i := 0; i < len(ext.MaterialProperties) && i < len(doc.Materials); i++ {
		applyVRM0Material(&doc.Materials[i], ext.MaterialProperties[i], len(doc.Textures))
	}
	return nil
}

// applyVRM0Material maps VRM 0.x MToon material properties onto a glTF
// material.
//
// Texture indices: VRM 0.x materialProperties.textureProperties values are
// plain glTF texture indices. The 0.x material schema declares them as
// integers without any scale factor, and three-vrm's VRM 0.x compatibility
// loader passes _MainTex/_ShadeTexture/_RimTexture/... directly to the glTF
// texture array. The frequently repeated claim that they are multiplied by 3
// could not be verified anywhere and is NOT applied here. TODO: revisit if a
// real 0.x asset ever shows an index that only makes sense after division.
//
// Color values are stored as-is (no linear/sRGB conversion). Outline width is
// scaled by 0.01 like three-vrm's v0 compatibility layer, to match the
// meters-based VRM 1.0 outlineWidthFactor.
func applyVRM0Material(mat *Material, mp vrm0Material, textureCount int) {
	if v := mp.VectorProperties["_Color"]; len(v) >= 4 {
		mat.BaseColorFactor = [4]float32{v[0], v[1], v[2], v[3]}
	}
	if idx, ok := mp.TextureProperties["_MainTex"]; ok && idx >= 0 && idx < textureCount {
		mat.BaseColorTexture = idx
	}
	if mp.Shader != "" && mp.Shader != "VRM/MToon" {
		return
	}
	m := &MToon{
		ShadeColorFactor: [3]float32{0.97, 0.81, 0.86},
		ShadingToony:     0.9,
		RimFresnelPower:  1,
	}
	if v := mp.VectorProperties["_ShadeColor"]; len(v) >= 3 {
		m.ShadeColorFactor = [3]float32{v[0], v[1], v[2]}
	}
	if f, ok := mp.FloatProperties["_ShadeShift"]; ok {
		m.ShadingShift = f
	}
	if f, ok := mp.FloatProperties["_ShadeToony"]; ok {
		m.ShadingToony = f
	}
	if v := mp.VectorProperties["_RimColor"]; len(v) >= 3 {
		m.RimColorFactor = [3]float32{v[0], v[1], v[2]}
	}
	if f, ok := mp.FloatProperties["_RimFresnelPower"]; ok {
		m.RimFresnelPower = f
	}
	if f, ok := mp.FloatProperties["_OutlineWidth"]; ok {
		m.OutlineWidth = 0.01 * f
	}
	if v := mp.VectorProperties["_OutlineColor"]; len(v) >= 3 {
		m.OutlineColor = [3]float32{v[0], v[1], v[2]}
	}
	mat.MToon = m
}
