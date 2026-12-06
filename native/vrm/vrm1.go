package vrm

import (
	"encoding/json"
	"fmt"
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

// MToon 1.0 extension subset. Defaults follow the VRMC_materials_mtoon schema.
type mtoon1Extension struct {
	ShadeColorFactor                []float32 `json:"shadeColorFactor"`
	ShadingToonyFactor              *float32  `json:"shadingToonyFactor"`
	ShadingShiftFactor              *float32  `json:"shadingShiftFactor"`
	ParametricRimColorFactor        []float32 `json:"parametricRimColorFactor"`
	ParametricRimFresnelPowerFactor *float32  `json:"parametricRimFresnelPowerFactor"`
	OutlineWidthFactor              *float32  `json:"outlineWidthFactor"`
	OutlineColorFactor              []float32 `json:"outlineColorFactor"`
}

func parseMToon1(raw json.RawMessage) (*MToon, error) {
	var ext mtoon1Extension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return nil, fmt.Errorf("parse VRMC_materials_mtoon: %w", err)
	}
	m := &MToon{
		ShadeColorFactor: [3]float32{1, 1, 1},
		ShadingToony:     0.9,
		ShadingShift:     0,
		RimColorFactor:   [3]float32{0, 0, 0},
		RimFresnelPower:  5,
		OutlineWidth:     0,
		OutlineColor:     [3]float32{0, 0, 0},
	}
	if v := ext.ShadeColorFactor; len(v) == 3 {
		m.ShadeColorFactor = [3]float32{v[0], v[1], v[2]}
	} else if len(v) != 0 {
		return nil, fmt.Errorf("shadeColorFactor has %d components, want 3", len(v))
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
