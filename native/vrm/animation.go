package vrm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Animation is one glTF animation. It is used by both VRM avatars and VRMA
// animation clips.
type Animation struct {
	Name     string
	Channels []AnimationChannel
	Samplers []AnimationSampler
}

// AnimationChannel targets one node property with a sampler.
type AnimationChannel struct {
	Node    int    // target node index
	Path    string // "translation" | "rotation" | "scale" | "weights"
	Sampler int
}

// AnimationSampler holds decoded keyframes. Input is one time per keyframe.
// Output is flat: len(Input)*components per key for LINEAR/STEP (3 for
// translation/scale, 4 for rotation, the morph count for weights), or three
// times that for CUBICSPLINE (in-tangent, value, out-tangent).
type AnimationSampler struct {
	Input         []float32 // keyframe times in seconds
	Output        []float32 // values, len(Input)*components per key (3, 4, or morph count)
	Interpolation string    // "LINEAR" (default), "STEP", "CUBICSPLINE"
}

// glTF animation JSON.

type gltfAnimation struct {
	Name     string                 `json:"name"`
	Channels []gltfAnimationChannel `json:"channels"`
	Samplers []gltfAnimationSampler `json:"samplers"`
}

type gltfAnimationChannel struct {
	Sampler int `json:"sampler"`
	Target  struct {
		Node *int   `json:"node"`
		Path string `json:"path"`
	} `json:"target"`
}

type gltfAnimationSampler struct {
	Input         int    `json:"input"`
	Output        int    `json:"output"`
	Interpolation string `json:"interpolation"`
}

// decodeAnimations decodes glTF animations. Channels whose target has no node
// are ignored, as the glTF spec requires.
func decodeAnimations(g *gltfDoc, buffers [][]byte, doc *Document) error {
	if len(g.Animations) == 0 {
		return nil
	}
	doc.Animations = make([]Animation, 0, len(g.Animations))
	for ai, a := range g.Animations {
		anim := Animation{Name: a.Name}
		outComps := make([]int, len(a.Samplers))
		for si, s := range a.Samplers {
			in, err := newAccessor(g, buffers, s.Input)
			if err != nil {
				return fmt.Errorf("animation %d (%q) sampler %d: input: %w", ai, a.Name, si, err)
			}
			if in.comps != 1 || in.compType != compFloat {
				return fmt.Errorf("animation %d (%q) sampler %d: input must be a FLOAT SCALAR accessor, got %s/%d",
					ai, a.Name, si, in.def.Type, in.compType)
			}
			times, err := in.floats(1)
			if err != nil {
				return fmt.Errorf("animation %d (%q) sampler %d: input: %w", ai, a.Name, si, err)
			}
			out, err := newAccessor(g, buffers, s.Output)
			if err != nil {
				return fmt.Errorf("animation %d (%q) sampler %d: output: %w", ai, a.Name, si, err)
			}
			values, err := out.floats(out.comps)
			if err != nil {
				return fmt.Errorf("animation %d (%q) sampler %d: output: %w", ai, a.Name, si, err)
			}
			interp := strings.ToUpper(s.Interpolation)
			if interp == "" {
				interp = "LINEAR"
			}
			switch interp {
			case "LINEAR", "STEP", "CUBICSPLINE":
			default:
				return fmt.Errorf("animation %d (%q) sampler %d: unsupported interpolation %q", ai, a.Name, si, s.Interpolation)
			}
			outComps[si] = out.comps
			anim.Samplers = append(anim.Samplers, AnimationSampler{
				Input:         times,
				Output:        values,
				Interpolation: interp,
			})
		}
		for ci, ch := range a.Channels {
			if ch.Sampler < 0 || ch.Sampler >= len(a.Samplers) {
				return fmt.Errorf("animation %d (%q) channel %d: sampler %d out of range (%d samplers)",
					ai, a.Name, ci, ch.Sampler, len(a.Samplers))
			}
			if ch.Target.Node == nil {
				continue
			}
			node := *ch.Target.Node
			if node < 0 || node >= len(g.Nodes) {
				return fmt.Errorf("animation %d (%q) channel %d: target node %d out of range (%d nodes)",
					ai, a.Name, ci, node, len(g.Nodes))
			}
			path := ch.Target.Path
			switch path {
			case "translation", "scale":
				if outComps[ch.Sampler] != 3 {
					return fmt.Errorf("animation %d (%q) channel %d: %q output must have 3 components, got %d",
						ai, a.Name, ci, path, outComps[ch.Sampler])
				}
			case "rotation":
				if outComps[ch.Sampler] != 4 {
					return fmt.Errorf("animation %d (%q) channel %d: %q output must have 4 components, got %d",
						ai, a.Name, ci, path, outComps[ch.Sampler])
				}
			case "weights":
				if outComps[ch.Sampler] != 1 {
					return fmt.Errorf("animation %d (%q) channel %d: %q output must be SCALAR, got %d components",
						ai, a.Name, ci, path, outComps[ch.Sampler])
				}
			default:
				return fmt.Errorf("animation %d (%q) channel %d: unsupported target path %q", ai, a.Name, ci, path)
			}
			anim.Channels = append(anim.Channels, AnimationChannel{
				Node:    node,
				Path:    path,
				Sampler: ch.Sampler,
			})
		}
		doc.Animations = append(doc.Animations, anim)
	}
	return nil
}

// VRMC_vrm_animation: humanoid mapping of a VRMA clip.

type vrmAnimationExtension struct {
	SpecVersion string `json:"specVersion"`
	Humanoid    struct {
		HumanBones map[string]struct {
			Node int `json:"node"`
		} `json:"humanBones"`
	} `json:"humanoid"`
}

func parseVRMAnimation(raw json.RawMessage, g *gltfDoc, doc *Document) error {
	var ext vrmAnimationExtension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return fmt.Errorf("parse VRMC_vrm_animation: %w", err)
	}
	if len(ext.Humanoid.HumanBones) == 0 {
		return nil
	}
	doc.AnimationHumanoid = make(map[string]int, len(ext.Humanoid.HumanBones))
	for name, bone := range ext.Humanoid.HumanBones {
		if err := checkNodeIndex(g, bone.Node, fmt.Sprintf("VRMC_vrm_animation: humanoid bone %q", name)); err != nil {
			return err
		}
		doc.AnimationHumanoid[name] = bone.Node
	}
	return nil
}

// checkNodeIndex validates a node index with a message naming its source.
func checkNodeIndex(g *gltfDoc, node int, what string) error {
	if node < 0 || node >= len(g.Nodes) {
		return fmt.Errorf("%s references node %d out of range (%d nodes)", what, node, len(g.Nodes))
	}
	return nil
}
