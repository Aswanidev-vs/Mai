# VRM Compatibility

What the native renderer currently understands of VRM 0.x and VRM 1.0,
against `mai.vrm` (VRM 1.0, VRoid Studio) as the reference asset.

Status: **yes** = implemented and rendered, **partial** = implemented with
documented limits, **no** = parsed but not used, **unparsed** = not read.

## Container and glTF core

| Feature | Status | Notes |
|---|---|---|
| GLB container (JSON + BIN chunks) | yes | length/version validated; truncated input is an error |
| Plain `.gltf` with `data:` or external buffers | yes | |
| Buffers / bufferViews / byteStride | yes | |
| Accessors, all component types, normalized | yes | |
| Sparse accessors | no | rejected with a clear error |
| Nodes (TRS or matrix) | yes | matrix decomposed to TRS |
| Meshes / primitives (indexed) | yes | indices converted to uint32 |
| Skins (joints, inverse bind matrices) | yes | multiple skins deduplicated into one palette |
| Materials / textures / images | yes | images returned as raw PNG/JPEG bytes |
| Morph targets | parsed | not yet bound to the GPU |
| Animations (glTF) | yes | VRMA retargeted onto humanoid bones (LINEAR only) || Cameras, lights | unparsed | not needed for the companion |

## VRM extensions

| Feature | Status | Notes |
|---|---|---|
| `VRMC_vrm` meta name/title | yes | |
| `VRMC_vrm` humanoid bones | yes | normalized to VRM 1.0 names |
| `VRM` (0.x) meta title | yes | |
| `VRM` (0.x) humanoid bones | yes | thumb bones remapped to 1.0 names |
| `VRMC_springBone` | parsed | simulation not implemented yet |
| `VRM` (0.x) spring bones | parsed | simulation not implemented yet |
| Expressions (`VRMC_vrm.expressions`, 0.x `blendShapeMaster`) | yes | morph-target binds blended on the CPU; material color expressions not handled |
| Facial morph targets | yes | host-visible vertex buffer, face mesh only in mai.vrm |
| Blink | yes | procedural blink drives the `blink` expression |
| Look-at / gaze | no | parsed bone data not used yet |
| Lip sync | partial | `aa/ih/ou/ee/oh` expressions are driveable; audio analysis is Phase 8 |
| Look-at | unparsed | |
| First-person data | unparsed | |

## Rendering

| Feature | Status | Notes |
|---|---|---|
| Skeletal skinning (4 influences, GPU) | yes | joint palette in a uniform buffer, 256-joint cap |
| Rest pose from the node hierarchy | yes | jointMatrix = global(joint) x inverseBind |
| Base color texture + factor | yes | one sampler (linear, repeat) for all textures |
| MToon shade color + toony ramp | partial | `shadeColorFactor`, `shadingToonyFactor`, `shadingShiftFactor` |
| MToon alpha mask / blend | yes | per glTF `alphaMode` + `alphaCutoff` |
| MToon matcap | no | |
| MToon rim lighting | no | parsed, not shaded |
| MToon emission | no | |
| MToon outline (inverted hull) | no | parsed width/color, no pass |
| `KHR_texture_transform` | no | |
| `KHR_materials_unlit` | no | treated as lit |
| Texture mipmaps / anisotropy | no | single mip level |
| Spring bones | yes | Verlet tail simulation with sphere/capsule colliders |
| VRMA animation | yes | idle clip playback (LINEAR keyframes) |
| Expressions / blink | yes | CPU morph blend, procedural blink |
| Look-at / gaze | no | |

## Coordinate conventions

- Models are rendered as-is (glTF Y-up, right-handed). VRM 0.x's Unity-style
  orientation is not converted; only 1.0 has been tested (no 0.x asset in the
  repository).
- The projection flips Y for Vulkan's NDC, so the character appears upright.

## Known limits

- One sampler for every texture (glTF per-texture samplers are parsed but not
  applied).
- One joint palette of at most 256 joints shared by all skins.
- No frustum culling, no LOD; all primitives are drawn every frame.
