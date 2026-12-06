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

// decodeVRMExtensions dispatches on the VRM extension present at the root.
// VRMC_springBone and other extensions are left untouched in Document.Extensions.
func decodeVRMExtensions(g *gltfDoc, doc *Document) error {
	if raw, ok := g.Extensions["VRMC_vrm"]; ok {
		return parseVRM1(raw, g, doc)
	}
	if raw, ok := g.Extensions["VRM"]; ok {
		return parseVRM0(raw, g, doc)
	}
	return nil
}
