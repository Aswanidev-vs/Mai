package vrm

import (
	"encoding/json"
	"fmt"
	"strings"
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
	BlendShapeMaster   struct {
		BlendShapeGroups []vrm0BlendShapeGroup `json:"blendShapeGroups"`
	} `json:"blendShapeMaster"`
	SecondaryAnimation vrm0SecondaryAnimation `json:"secondaryAnimation"`
}

type vrm0BlendShapeGroup struct {
	Name       string `json:"name"`
	PresetName string `json:"presetName"`
	IsBinary   bool   `json:"isBinary"`
	Binds      []struct {
		Mesh   int      `json:"mesh"`
		Index  int      `json:"index"`
		Weight *float32 `json:"weight"`
	} `json:"binds"`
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
	if err := parseVRM0Expressions(ext.BlendShapeMaster.BlendShapeGroups, g, doc, info); err != nil {
		return err
	}
	doc.VRM = info

	for i := 0; i < len(ext.MaterialProperties) && i < len(doc.Materials); i++ {
		applyVRM0Material(&doc.Materials[i], ext.MaterialProperties[i], len(doc.Textures))
	}
	return parseVRM0Secondary(ext.SecondaryAnimation, g, doc)
}

// vrm0ExpressionRenames maps VRM 0.x blend shape presetName values (compared
// lowercased) to the VRM 1.0 expression vocabulary:
//
//	A -> aa, I -> ih, U -> ou, E -> ee, O -> oh,
//	Blink -> blink, Blink_L -> blinkLeft, Blink_R -> blinkRight,
//	Joy -> happy, Angry -> angry, Sorrow -> sad, Fun -> relaxed,
//	LookUp -> lookUp, LookDown -> lookDown,
//	LookLeft -> lookLeft, LookRight -> lookRight,
//	Neutral -> neutral.
//
// "unknown" (used by VRM 0.x for custom groups) and unrecognized preset names
// fall back to the lowercased group name / preset name, so custom expressions
// keep distinct keys.
var vrm0ExpressionRenames = map[string]string{
	"a":         "aa",
	"i":         "ih",
	"u":         "ou",
	"e":         "ee",
	"o":         "oh",
	"blink":     "blink",
	"blink_l":   "blinkLeft",
	"blink_r":   "blinkRight",
	"joy":       "happy",
	"angry":     "angry",
	"sorrow":    "sad",
	"fun":       "relaxed",
	"lookup":    "lookUp",
	"lookdown":  "lookDown",
	"lookleft":  "lookLeft",
	"lookright": "lookRight",
	"neutral":   "neutral",
}

// vrm0ExpressionName returns the normalized expression key of a 0.x group.
func vrm0ExpressionName(presetName, groupName string) string {
	key := strings.ToLower(presetName)
	if key == "" || key == "unknown" {
		return strings.ToLower(groupName)
	}
	if mapped, ok := vrm0ExpressionRenames[key]; ok {
		return mapped
	}
	return key
}

// parseVRM0Expressions maps 0.x blend shape groups onto VRM 1.0 expression
// names. A bind's mesh index is resolved to the first node that instantiates
// that mesh, because ExpressionBind.Node is a node index in VRM 1.0.
func parseVRM0Expressions(groups []vrm0BlendShapeGroup, g *gltfDoc, doc *Document, info *VRMInfo) error {
	if len(groups) == 0 {
		return nil
	}
	info.Expressions = make(map[string]Expression, len(groups))
	for gi, grp := range groups {
		name := vrm0ExpressionName(grp.PresetName, grp.Name)
		if name == "" {
			continue
		}
		expr := Expression{Name: name, IsBinary: grp.IsBinary}
		for bi, b := range grp.Binds {
			what := fmt.Sprintf("VRM: blendShapeGroup %d (%q) bind %d", gi, grp.Name, bi)
			if b.Mesh < 0 || b.Mesh >= len(g.Meshes) {
				return fmt.Errorf("%s: mesh %d out of range (%d meshes)", what, b.Mesh, len(g.Meshes))
			}
			node := -1
			for ni, n := range g.Nodes {
				if n.Mesh != nil && *n.Mesh == b.Mesh {
					node = ni
					break
				}
			}
			if node < 0 {
				return fmt.Errorf("%s: mesh %d is not referenced by any node", what, b.Mesh)
			}
			if b.Index < 0 {
				return fmt.Errorf("%s: negative morph target index %d", what, b.Index)
			}
			if n := morphTargetCount(doc.Meshes[b.Mesh]); b.Index >= n {
				return fmt.Errorf("%s: morph target index %d out of range (mesh %d has %d targets)", what, b.Index, b.Mesh, n)
			}
			w := float32(1)
			if b.Weight != nil {
				w = *b.Weight
			}
			expr.MorphTargetBinds = append(expr.MorphTargetBinds, ExpressionBind{Node: node, Index: b.Index, Weight: w})
		}
		info.Expressions[name] = expr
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
		ShadeColorFactor:     [3]float32{0.97, 0.81, 0.86},
		ShadeMultiplyTexture: -1,
		ShadingToony:         0.9,
		RimFresnelPower:      1,
	}
	if v := mp.VectorProperties["_ShadeColor"]; len(v) >= 3 {
		m.ShadeColorFactor = [3]float32{v[0], v[1], v[2]}
	}
	if idx, ok := mp.TextureProperties["_ShadeTexture"]; ok && idx >= 0 && idx < textureCount {
		m.ShadeMultiplyTexture = idx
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
