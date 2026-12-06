package vrm

import (
	"encoding/json"
	"fmt"
	"sort"
)

// VRM 1.0 (VRMC_vrm) extension subset.

type vrm1Extension struct {
	SpecVersion string `json:"specVersion"`
	Meta        struct {
		Name string `json:"name"`
	} `json:"meta"`
	Humanoid struct {
		HumanBones map[string]struct {
			Node int `json:"node"`
		} `json:"humanBones"`
	} `json:"humanoid"`
	Expressions struct {
		Preset map[string]vrm1Expression `json:"preset"`
		Custom map[string]vrm1Expression `json:"custom"`
	} `json:"expressions"`
}

type vrm1Expression struct {
	MorphTargetBinds []struct {
		Node   int      `json:"node"`
		Index  int      `json:"index"`
		Weight *float32 `json:"weight"`
	} `json:"morphTargetBinds"`
	IsBinary bool `json:"isBinary"`
}

func parseVRM1(raw json.RawMessage, g *gltfDoc, doc *Document) error {
	var ext vrm1Extension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return fmt.Errorf("parse VRMC_vrm: %w", err)
	}
	info := &VRMInfo{
		Version:       "1",
		Title:         ext.Meta.Name,
		HumanoidBones: make(map[string]int, len(ext.Humanoid.HumanBones)),
	}
	// Files exported with the pre-release thumb names are normalized the same
	// way three-vrm does it.
	legacyThumbs := false
	for name := range ext.Humanoid.HumanBones {
		if name == "leftThumbIntermediate" || name == "rightThumbIntermediate" {
			legacyThumbs = true
			break
		}
	}
	for name, bone := range ext.Humanoid.HumanBones {
		if bone.Node < 0 || bone.Node >= len(g.Nodes) {
			return fmt.Errorf("VRMC_vrm: humanoid bone %q references node %d out of range", name, bone.Node)
		}
		normalized := name
		if legacyThumbs {
			if mapped, ok := thumbBoneRenames[name]; ok {
				normalized = mapped
			}
		}
		info.HumanoidBones[normalized] = bone.Node
	}
	if err := parseVRM1Expressions(ext.Expressions.Preset, ext.Expressions.Custom, g, doc, info); err != nil {
		return err
	}
	doc.VRM = info

	for i := range doc.Materials {
		if i >= len(g.Materials) {
			break
		}
		raw, ok := g.Materials[i].Extensions["VRMC_materials_mtoon"]
		if !ok {
			continue
		}
		mtoon, err := parseMToon1(raw)
		if err != nil {
			return fmt.Errorf("material %d: %w", i, err)
		}
		doc.Materials[i].MToon = mtoon
	}
	return nil
}

// morphTargetCount is the largest morph target list of any primitive in m.
func morphTargetCount(m Mesh) int {
	n := 0
	for _, p := range m.Primitives {
		if len(p.Targets) > n {
			n = len(p.Targets)
		}
	}
	return n
}

// parseVRM1Expressions decodes VRMC_vrm preset and custom expressions. A
// custom expression with the same name as a preset overrides it.
func parseVRM1Expressions(preset, custom map[string]vrm1Expression, g *gltfDoc, doc *Document, info *VRMInfo) error {
	if len(preset)+len(custom) == 0 {
		return nil
	}
	info.Expressions = make(map[string]Expression, len(preset)+len(custom))
	add := func(name string, e vrm1Expression) error {
		expr := Expression{Name: name, IsBinary: e.IsBinary}
		for bi, b := range e.MorphTargetBinds {
			what := fmt.Sprintf("VRMC_vrm: expression %q morphTargetBinds[%d]", name, bi)
			if err := checkNodeIndex(g, b.Node, what); err != nil {
				return err
			}
			if b.Index < 0 {
				return fmt.Errorf("%s: negative morph target index %d", what, b.Index)
			}
			if mesh := doc.Nodes[b.Node].Mesh; mesh >= 0 {
				if n := morphTargetCount(doc.Meshes[mesh]); b.Index >= n {
					return fmt.Errorf("%s: morph target index %d out of range (mesh %d has %d targets)", what, b.Index, mesh, n)
				}
			}
			w := float32(1)
			if b.Weight != nil {
				w = *b.Weight
			}
			expr.MorphTargetBinds = append(expr.MorphTargetBinds, ExpressionBind{Node: b.Node, Index: b.Index, Weight: w})
		}
		info.Expressions[name] = expr
		return nil
	}
	for _, name := range sortedExpressionNames(preset) {
		if err := add(name, preset[name]); err != nil {
			return err
		}
	}
	for _, name := range sortedExpressionNames(custom) {
		if err := add(name, custom[name]); err != nil {
			return err
		}
	}
	return nil
}

func sortedExpressionNames(m map[string]vrm1Expression) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// textureRef is a glTF textureInfo reference (index only; UV transforms are
// not applied yet).
type textureRef struct {
	Index int `json:"index"`
}

// MToon 1.0 extension subset. Defaults follow the VRMC_materials_mtoon schema.
type mtoon1Extension struct {
	ShadeColorFactor                []float32   `json:"shadeColorFactor"`
	ShadeMultiplyTexture            *textureRef `json:"shadeMultiplyTexture"`
	ShadingToonyFactor              *float32    `json:"shadingToonyFactor"`
	ShadingShiftFactor              *float32    `json:"shadingShiftFactor"`
	ParametricRimColorFactor        []float32   `json:"parametricRimColorFactor"`
	ParametricRimFresnelPowerFactor *float32    `json:"parametricRimFresnelPowerFactor"`
	OutlineWidthFactor              *float32    `json:"outlineWidthFactor"`
	OutlineColorFactor              []float32   `json:"outlineColorFactor"`
}

func parseMToon1(raw json.RawMessage) (*MToon, error) {
	var ext mtoon1Extension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return nil, fmt.Errorf("parse VRMC_materials_mtoon: %w", err)
	}
	m := &MToon{
		ShadeColorFactor:     [3]float32{1, 1, 1},
		ShadeMultiplyTexture: -1,
		ShadingToony:         0.9,
		ShadingShift:         0,
		RimColorFactor:       [3]float32{0, 0, 0},
		RimFresnelPower:      5,
		OutlineWidth:         0,
		OutlineColor:         [3]float32{0, 0, 0},
	}
	if v := ext.ShadeColorFactor; len(v) == 3 {
		m.ShadeColorFactor = [3]float32{v[0], v[1], v[2]}
	} else if len(v) != 0 {
		return nil, fmt.Errorf("shadeColorFactor has %d components, want 3", len(v))
	}
	if ext.ShadeMultiplyTexture != nil {
		m.ShadeMultiplyTexture = ext.ShadeMultiplyTexture.Index
	}
	if v := ext.ParametricRimColorFactor; len(v) == 3 {
		m.RimColorFactor = [3]float32{v[0], v[1], v[2]}
	} else if len(v) != 0 {
		return nil, fmt.Errorf("parametricRimColorFactor has %d components, want 3", len(v))
	}
	if v := ext.OutlineColorFactor; len(v) == 3 {
		m.OutlineColor = [3]float32{v[0], v[1], v[2]}
	} else if len(v) != 0 {
		return nil, fmt.Errorf("outlineColorFactor has %d components, want 3", len(v))
	}
	if ext.ShadingToonyFactor != nil {
		m.ShadingToony = *ext.ShadingToonyFactor
	}
	if ext.ShadingShiftFactor != nil {
		m.ShadingShift = *ext.ShadingShiftFactor
	}
	if ext.ParametricRimFresnelPowerFactor != nil {
		m.RimFresnelPower = *ext.ParametricRimFresnelPowerFactor
	}
	if ext.OutlineWidthFactor != nil {
		m.OutlineWidth = *ext.OutlineWidthFactor
	}
	return m, nil
}
