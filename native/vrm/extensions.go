package vrm

// Thumb bone names changed between VRM 0.x and VRM 1.0. The 0.x chain
// Proximal/Intermediate/Distal corresponds to 1.0 Metacarpal/Proximal/Distal.
// Some early VRM 1.0 exporters also used the old names, so the same mapping is
// applied to VRM 1.0 files that contain *ThumbIntermediate.
var thumbBoneRenames = map[string]string{
	"leftThumbProximal":      "leftThumbMetacarpal",
	"leftThumbIntermediate":  "leftThumbProximal",
	"rightThumbProximal":     "rightThumbMetacarpal",
	"rightThumbIntermediate": "rightThumbProximal",
}

// decodeVRMExtensions dispatches on the VRM extensions present at the root.
// Unknown extensions are left untouched in Document.Extensions.
func decodeVRMExtensions(g *gltfDoc, doc *Document) error {
	if raw, ok := g.Extensions["VRMC_vrm_animation"]; ok {
		if err := parseVRMAnimation(raw, g, doc); err != nil {
			return err
		}
	}
	if raw, ok := g.Extensions["VRMC_springBone"]; ok {
		if err := parseSpringBone1(raw, g, doc); err != nil {
			return err
		}
	}
	if raw, ok := g.Extensions["VRMC_vrm"]; ok {
		return parseVRM1(raw, g, doc)
	}
	if raw, ok := g.Extensions["VRM"]; ok {
		return parseVRM0(raw, g, doc)
	}
	return nil
}
