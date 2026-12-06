package vrm

import (
	"encoding/json"
	"fmt"
)

// SpringJoint is one simulated joint in a spring bone chain.
type SpringJoint struct {
	Node         int
	HitRadius    float32
	Stiffness    float32
	GravityPower float32
	DragForce    float32
	GravityDir   [3]float32
}

// SpringCollider is a sphere or capsule collider attached to a node.
type SpringCollider struct {
	Node   int
	Radius float32
	Offset [3]float32
	Tail   [3]float32 // non-zero only for capsule colliders
}

// SpringBone is one spring bone chain. ColliderGroup holds indices into
// Document.SpringColliderGroups.
type SpringBone struct {
	Name          string
	Joints        []SpringJoint
	ColliderGroup []int // collider group indices this bone reacts to
}

// SpringColliderGroup is a named set of colliders.
type SpringColliderGroup struct {
	Name      string
	Colliders []SpringCollider
}

// VRMC_springBone (VRM 1.0).

type springBone1Extension struct {
	SpecVersion    string            `json:"specVersion"`
	Colliders      []json.RawMessage `json:"colliders"`
	ColliderGroups []struct {
		Name      string            `json:"name"`
		Colliders []json.RawMessage `json:"colliders"`
	} `json:"colliderGroups"`
	Springs []struct {
		Name   string `json:"name"`
		Joints []struct {
			Node         int       `json:"node"`
			HitRadius    *float32  `json:"hitRadius"`
			Stiffness    *float32  `json:"stiffness"`
			GravityPower *float32  `json:"gravityPower"`
			DragForce    *float32  `json:"dragForce"`
			GravityDir   []float32 `json:"gravityDir"`
		} `json:"joints"`
		ColliderGroups []int `json:"colliderGroups"`
	} `json:"springs"`
}

type springCollider1 struct {
	Node  int `json:"node"`
	Shape struct {
		Sphere *struct {
			Offset []float32 `json:"offset"`
			Radius float32   `json:"radius"`
		} `json:"sphere"`
		Capsule *struct {
			Offset []float32 `json:"offset"`
			Radius float32   `json:"radius"`
			Tail   []float32 `json:"tail"`
		} `json:"capsule"`
	} `json:"shape"`
}

// Spring parameter defaults from the VRM 1.0 schema.
const (
	defaultSpringStiffness = 1
	defaultSpringDragForce = 0.4
)

func defaultGravityDir() [3]float32 { return [3]float32{0, -1, 0} }

func vec3OrZero(v []float32, what string) ([3]float32, error) {
	switch len(v) {
	case 0:
		return [3]float32{}, nil
	case 3:
		return [3]float32{v[0], v[1], v[2]}, nil
	}
	return [3]float32{}, fmt.Errorf("%s has %d components, want 3", what, len(v))
}

func parseSpringCollider1(raw json.RawMessage) (SpringCollider, error) {
	var c springCollider1
	if err := json.Unmarshal(raw, &c); err != nil {
		return SpringCollider{}, fmt.Errorf("parse collider: %w", err)
	}
	out := SpringCollider{Node: c.Node}
	var err error
	switch {
	case c.Shape.Sphere != nil:
		out.Radius = c.Shape.Sphere.Radius
		if out.Offset, err = vec3OrZero(c.Shape.Sphere.Offset, "sphere.offset"); err != nil {
			return SpringCollider{}, err
		}
	case c.Shape.Capsule != nil:
		out.Radius = c.Shape.Capsule.Radius
		if out.Offset, err = vec3OrZero(c.Shape.Capsule.Offset, "capsule.offset"); err != nil {
			return SpringCollider{}, err
		}
		if out.Tail, err = vec3OrZero(c.Shape.Capsule.Tail, "capsule.tail"); err != nil {
			return SpringCollider{}, err
		}
	default:
		return SpringCollider{}, fmt.Errorf("shape must define sphere or capsule")
	}
	return out, nil
}

func parseSpringBone1(raw json.RawMessage, g *gltfDoc, doc *Document) error {
	var ext springBone1Extension
	if err := json.Unmarshal(raw, &ext); err != nil {
		return fmt.Errorf("parse VRMC_springBone: %w", err)
	}

	// Spec 1.0 keeps colliders in a root array; collider groups reference them
	// by index. Earlier drafts inlined collider objects in the groups, which is
	// also accepted here.
	colliders := make([]SpringCollider, 0, len(ext.Colliders))
	for i, raw := range ext.Colliders {
		sc, err := parseSpringCollider1(raw)
		if err != nil {
			return fmt.Errorf("VRMC_springBone: collider %d: %w", i, err)
		}
		if err := checkNodeIndex(g, sc.Node, fmt.Sprintf("VRMC_springBone: collider %d", i)); err != nil {
			return err
		}
		colliders = append(colliders, sc)
	}
	for gi, grp := range ext.ColliderGroups {
		sg := SpringColliderGroup{Name: grp.Name}
		for ci, raw := range grp.Colliders {
			var idx int
			if err := json.Unmarshal(raw, &idx); err == nil {
				if idx < 0 || idx >= len(colliders) {
					return fmt.Errorf("VRMC_springBone: colliderGroup %d (%q) collider %d: index %d out of range (%d colliders)",
						gi, grp.Name, ci, idx, len(colliders))
				}
				sg.Colliders = append(sg.Colliders, colliders[idx])
				continue
			}
			sc, err := parseSpringCollider1(raw)
			if err != nil {
				return fmt.Errorf("VRMC_springBone: colliderGroup %d (%q) collider %d: %w", gi, grp.Name, ci, err)
			}
			if err := checkNodeIndex(g, sc.Node, fmt.Sprintf("VRMC_springBone: colliderGroup %d (%q) collider %d", gi, grp.Name, ci)); err != nil {
				return err
			}
			sg.Colliders = append(sg.Colliders, sc)
		}
		doc.SpringColliderGroups = append(doc.SpringColliderGroups, sg)
	}

	for si, sp := range ext.Springs {
		sb := SpringBone{Name: sp.Name}
		for ji, j := range sp.Joints {
			if err := checkNodeIndex(g, j.Node, fmt.Sprintf("VRMC_springBone: spring %d (%q) joint %d", si, sp.Name, ji)); err != nil {
				return err
			}
			sj := SpringJoint{
				Node:       j.Node,
				Stiffness:  defaultSpringStiffness,
				DragForce:  defaultSpringDragForce,
				GravityDir: defaultGravityDir(),
			}
			if j.HitRadius != nil {
				sj.HitRadius = *j.HitRadius
			}
			if j.Stiffness != nil {
				sj.Stiffness = *j.Stiffness
			}
			if j.GravityPower != nil {
				sj.GravityPower = *j.GravityPower
			}
			if j.DragForce != nil {
				sj.DragForce = *j.DragForce
			}
			if j.GravityDir != nil {
				v, err := vec3OrZero(j.GravityDir, "gravityDir")
				if err != nil {
					return fmt.Errorf("VRMC_springBone: spring %d (%q) joint %d: %w", si, sp.Name, ji, err)
				}
				sj.GravityDir = v
			}
			sb.Joints = append(sb.Joints, sj)
		}
		for ci, gi := range sp.ColliderGroups {
			if gi < 0 || gi >= len(ext.ColliderGroups) {
				return fmt.Errorf("VRMC_springBone: spring %d (%q) colliderGroups[%d] = %d out of range (%d groups)",
					si, sp.Name, ci, gi, len(ext.ColliderGroups))
			}
			sb.ColliderGroup = append(sb.ColliderGroup, gi)
		}
		doc.SpringBones = append(doc.SpringBones, sb)
	}
	return nil
}

// VRM 0.x secondaryAnimation normalization.

type vrm0SecondaryAnimation struct {
	BoneGroups []struct {
		Comment        string    `json:"comment"`
		Stiffiness     *float32  `json:"stiffiness"` // sic, VRM 0.x field name
		GravityPower   *float32  `json:"gravityPower"`
		GravityDir     []float32 `json:"gravityDir"`
		DragForce      *float32  `json:"dragForce"`
		HitRadius      *float32  `json:"hitRadius"`
		Bones          []int     `json:"bones"`
		ColliderGroups []int     `json:"colliderGroups"`
	} `json:"boneGroups"`
	ColliderGroups []struct {
		Node      int `json:"node"`
		Colliders []struct {
			Offset []float32 `json:"offset"`
			Radius float32   `json:"radius"`
		} `json:"colliders"`
	} `json:"colliderGroups"`
}

// parseVRM0Secondary normalizes the VRM 0.x secondaryAnimation extension into
// the same SpringBone/SpringColliderGroup types as VRM 1.0. VRM 0.x only has
// sphere colliders and attaches the physics parameters to the whole bone group
// rather than to each joint. Missing parameters use the UniVRM defaults
// (stiffness 1, drag 0.4, gravity direction (0,-1,0), hit radius 0.02).
func parseVRM0Secondary(sec vrm0SecondaryAnimation, g *gltfDoc, doc *Document) error {
	groupBase := len(doc.SpringColliderGroups)
	for gi, grp := range sec.ColliderGroups {
		if err := checkNodeIndex(g, grp.Node, fmt.Sprintf("VRM: secondaryAnimation colliderGroup %d", gi)); err != nil {
			return err
		}
		sg := SpringColliderGroup{}
		for ci, c := range grp.Colliders {
			off, err := vec3OrZero(c.Offset, "offset")
			if err != nil {
				return fmt.Errorf("VRM: secondaryAnimation colliderGroup %d collider %d: %w", gi, ci, err)
			}
			sg.Colliders = append(sg.Colliders, SpringCollider{
				Node:   grp.Node,
				Radius: c.Radius,
				Offset: off,
			})
		}
		doc.SpringColliderGroups = append(doc.SpringColliderGroups, sg)
	}
	for bi, bg := range sec.BoneGroups {
		joint := SpringJoint{
			Stiffness:  1,
			DragForce:  0.4,
			HitRadius:  0.02,
			GravityDir: defaultGravityDir(),
		}
		if bg.Stiffiness != nil {
			joint.Stiffness = *bg.Stiffiness
		}
		if bg.GravityPower != nil {
			joint.GravityPower = *bg.GravityPower
		}
		if bg.DragForce != nil {
			joint.DragForce = *bg.DragForce
		}
		if bg.HitRadius != nil {
			joint.HitRadius = *bg.HitRadius
		}
		if bg.GravityDir != nil {
			v, err := vec3OrZero(bg.GravityDir, "gravityDir")
			if err != nil {
				return fmt.Errorf("VRM: secondaryAnimation boneGroup %d: %w", bi, err)
			}
			joint.GravityDir = v
		}
		sb := SpringBone{Name: bg.Comment}
		for ji, node := range bg.Bones {
			if err := checkNodeIndex(g, node, fmt.Sprintf("VRM: secondaryAnimation boneGroup %d (%q) bone %d", bi, bg.Comment, ji)); err != nil {
				return err
			}
			j := joint
			j.Node = node
			sb.Joints = append(sb.Joints, j)
		}
		for ci, gi := range bg.ColliderGroups {
			if gi < 0 || gi >= len(sec.ColliderGroups) {
				return fmt.Errorf("VRM: secondaryAnimation boneGroup %d (%q) colliderGroups[%d] = %d out of range (%d groups)",
					bi, bg.Comment, ci, gi, len(sec.ColliderGroups))
			}
			sb.ColliderGroup = append(sb.ColliderGroup, groupBase+gi)
		}
		doc.SpringBones = append(doc.SpringBones, sb)
	}
	return nil
}
