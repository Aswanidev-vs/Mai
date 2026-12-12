# Native Companion Renderer - Technical Design

Replacing Mai's WebView2/Three.js desktop character with a native Go + Vulkan
renderer on Windows. This document covers the audit of the existing system,
the binding and presentation decisions, and the design for each subsystem the
request lists. It is paired with the Phase 1 prototype in this directory
(`main.go`, `renderer.go`, `offscreen.go`, `win32_windows.go`,
`third_party/`).

Status legend: **verified** (run on this machine), **prototype** (code exists
and works in the prototype), **planned** (design only, not implemented yet).

---

## 0. Existing system audit

Full inventory was produced from the repository at `E:\Mai`.

### The current overlay

- `transparent/main.go` (1141 lines, `package main`) hosts **WebView2** in a
  layered Win32 popup: `WS_POPUP | WS_VISIBLE`, extended
  `WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_LAYERED`, plus
  `WS_EX_TRANSPARENT` only when click-through is enabled.
- Transparency is a WebView2 hack: it calls
  `ICoreWebView2Controller2::put_DefaultBackgroundColor` through a hand-built
  vtable to make the composition surface transparent, on top of a layered
  window with `LWA_ALPHA`.
- `make companion-virtual` builds `transparent.exe` and starts
  `mai.exe --companion` (server on port 8080) first.
- Go controls the window only (drag, walk, perch, click-through, quit) over a
  JSON bridge (`window.hostCall` / `window.virtual.onHostEvent`).
- The avatar itself is `transparent/web/js/virtual.js` (1921 lines) using
  Three.js `0.185.1` + `@pixiv/three-vrm 3.5.5` +
  `@pixiv/three-vrm-animation 3.3.3`.

### What the WebView2 renderer already does

- Loads `/assets/mai.vrm` (VRM 1.0, 174 nodes, 3 meshes, 55 humanoid bones,
  14 preset expressions, 8 materials, 13 textures, 110 spring joints,
  28 colliders) plus `idle_loop.vrma` and five directional walk clips.
- Expression blending (`EMOTION_MAP`), blink state machine, status poses,
  viseme-based lip sync bound to `AudioPlayer.getVisemeState()`, spring bones,
  VRMA animation layers (`AnimationLayer`), a procedural walk rig
  (`ProceduralRig`), gaze/look-at.
- Receives semantic events over the companion WebSocket: `chat.response`,
  `tts.chunk` (binary PCM), `emotion.detected`, `emotion.mai`,
  `status.changed`, `companion.phase`, `companion.prosody`,
  `companion.presence`, `companion.action`, `companion.dance`,
  `companion.automation`.

### Communication surfaces to preserve

| Direction | Channel | Payloads |
|---|---|---|
| Go -> renderer | WebSocket (companion hub) | phase, emotion, prosody, TTS PCM, actions, dance, automation |
| Renderer -> Go | WebView2 IPC | moveBy, beginDrag, endDrag, perch, foreground rect, click-through, walk, quit |
| Go server | HTTP | `/assets/*` (VRM/VRMA), `/vrpack/*`, `/vrma/*`, `/ws`, `/api/*` |

The native renderer replaces only the WebView2 host and the Three.js
renderer. The Go AI/ASR/TTS core, the event bus, the hub, presence and the
protocol types stay.

### What must be migrated

1. Window host: layered WebView2 window -> native Vulkan window.
2. Rendering: Three.js/WebGL -> Vulkan pipeline.
3. VRM loading/animation/expressions/spring bones -> Go implementation.
4. Interaction: HTML pointer events -> native per-pixel hit testing and
   Win32 mouse capture.
5. Window tracking: `perchOnForeground` / `getForegroundRect` -> native
   `EnumWindows` / `SetWinEventHook` tracking.

### What can be reused

- `internal/events` bus and `pkg/interfaces` contracts.
- `internal/server` hub, protocol types (`protocol.go`), binary TTS frame
  format, presence snapshot.
- `transparent/main_test.go` ideas (`clampToBounds`), the Win32 bindings in
  `transparent/main.go` (`SetProcessDpiAwarenessContext`, virtual-screen
  bounds, taskbar/foreground rects).
- The VRM/VRMA assets as-is.
- The JS viseme schedule algorithm in `internal/server/static/js/utils.js` as
  the reference for the Go port.

Nothing of the existing renderer is deleted until the native path passes the
same acceptance tests (`Don't delete the existing renderer before the
replacement is functional`).

---

## 1. Vulkan binding selection

Candidates investigated:

| Binding | Model | Windows | Maintenance | Verdict |
|---|---|---|---|---|
| `github.com/christerso/vulkan-go` | purego, no cgo, loader via `vkGetInstanceProcAddr` | Loader only opens `libvulkan.so` (Unix); Windows needs a local patch | Active (Vulkan 1.4 generated bindings) | **Chosen**, vendored with a one-function Windows loader patch |
| `github.com/goki/vulkan` (v1.0.8) | cgo over the Vulkan C headers | Requires a Vulkan SDK / headers and a C toolchain for Windows | Low activity | Rejected: this machine has no Vulkan SDK, and cgo slows builds |
| `github.com/vulkan-go/vulkan` | cgo | Needs headers + a Vulkan loader import library | Stale (2022) | Rejected for the same reasons |

Decision: **`christerso/vulkan-go`**, because it is pure Go (no cgo, no
Vulkan SDK), generated from the Vulkan 1.4 XML registry, and its only Windows
gap is the loader open call. The binding is vendored into
`native/third_party/` (Apache-2.0, license kept) and exactly one function,
`Load()`, is patched to use `syscall.LoadLibrary("vulkan-1.dll")` +
`GetProcAddress`. Later phases added three small additive patches for
multisampling: `DeviceInfo.ColorSampleCounts`/`DepthSampleCounts`,
`CreateImage2DMipsSamples`, and `GraphicsPipelineConfig.Samples`. Everything
else is untouched generated code.

Verified: `go run . -info` enumerates both GPUs on this machine
(AMD Radeon iGPU, NVIDIA GTX 1650) through the patched binding.

Renderer thread model: the render loop runs on a goroutine locked with
`runtime.LockOSThread()`; all Vulkan objects are owned by `renderer` and only
touched from that thread. The window message loop and the render loop share
the same thread in the prototype (Win32 messages are polled each frame), so no
cross-thread Vulkan access exists by construction. Input events are recorded
by the window procedure into plain fields that the render loop reads.

---

## 2. Native Windows presentation strategy

Requirements: per-pixel transparency, click-through on transparent pixels,
always-on-top, no focus stealing, and no full-frame CPU readback.

Approaches to prototype (ordered by expected simplicity):

**A. Direct Vulkan presentation to the HWND** (`VK_KHR_win32_surface`).
Verified in the prototype: swapchain, acquire and present all return
`VK_SUCCESS`, and the clear color is visible on the AMD iGPU. Transparency is
*not* possible this way - `VkSwapchainCreateInfoKHR` only offers
`CompositeAlphaOpaque` through the current helper, and DWM composites the
window opaquely. This is the baseline for "Vulkan draws into a real window".

**B. Offscreen Vulkan render + Win32 presentation** (`WS_EX_LAYERED` +
`UpdateLayeredWindow`). Vulkan renders into a device image, the frame is
copied to a DIB section (one CPU copy - acceptable at overlay sizes, and the
only copy), and `UpdateLayeredWindow` gives per-pixel alpha and hit testing
for free (the window is click-through on transparent pixels automatically).
This is the most reliable transparency path on Windows and the fallback if C
fails. **Implemented in the prototype (`-overlay`).**

**C. Vulkan + DirectComposition.** Render offscreen, share the image with
D3D11 through `VK_KHR_external_memory_win32` +
`VK_KHR_win32_keyed_mutex`, wrap it as a DXGI surface, and hand it to
DirectComposition (or `DCompositionCreateSurfaceHandle`). True GPU-only
composition with per-pixel alpha, but needs a D3D11 interop layer and careful
fence sharing.

**D. D3D11 presentation bridge.** Not needed unless C cannot obtain the
Vulkan image handle; would mean rendering Vulkan offscreen and presenting
through a D3D11 swapchain.

Decision: keep A as the verified windowing baseline for development, and
implement B first for the transparent overlay (simplest reliable per-pixel
alpha + hit testing). Prototype C only if B's copy shows up in profiling.
`WS_EX_TRANSPARENT` is never left permanently on the window; click-through is
decided per pointer position (see section 6).

Phase 2 results (verified on this machine):

- `-overlay` creates a `WS_POPUP` window with
  `WS_EX_LAYERED | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_TOPMOST`, no
  `WS_EX_TRANSPARENT`.
- The Vulkan frame (alpha-0 clear, opaque cube) is premultiplied into a
  top-down 32-bit DIB and presented with `UpdateLayeredWindow(ULW_ALPHA)`.
- Alpha distribution of a presented frame: 59724 transparent, 0 partial,
  30276 opaque pixels (300x300).
- `WindowFromPoint` over a transparent pixel returns the underlying
  application window; over the character it returns the overlay HWND. This is
  the OS's own per-pixel hit test, so clicks pass through where nothing is
  drawn.
- `PrintWindow(PW_RENDERFULLCONTENT)` of the overlay returns the cube's face
  colors at the center, proving the layered content is present.
- Limitation of this automation session: ordinary screen captures
  (`CopyFromScreen`) do not include the layered window's GPU-composited
  content, so the overlay was verified through `WindowFromPoint` and
  `PrintWindow` rather than a photograph of the desktop. A human-visible
  click test on a real desktop remains the final acceptance check.

Hybrid-GPU finding (verified on this machine): the AMD iGPU presents to the
window correctly, while the NVIDIA GTX 1650's windowed presentation returns
`VK_SUCCESS` but never reaches the display, although its offscreen rendering
is correct (`-offscreen` uses the NVIDIA GPU). Device selection therefore
needs a user-configurable GPU index, and the overlay should default to the
GPU that drives the display. This is a driver/display-topology behavior, not a
renderer bug.

Shader toolchain: GLSL compiled to SPIR-V with `glslangValidator -V`
(MSYS2 `mingw-w64-ucrt-x86_64-glslang`) and embedded with `go:embed`. The
Windows `dxc.exe` on this machine has no SPIR-V codegen, so it is not used.

---

## 3. VRM parsing strategy

glTF 2.0 is JSON plus one binary buffer, so a full third-party parser is not
required. Options investigated:

- **`qmuntal/gltf`** - the established Go glTF library; it preserves unknown
  extensions, but Context7 has no documentation entry for it and it has not
  been verified against VRM's extension set here.
- **Custom thin parser over `encoding/json`** - VRM needs raw access to
  `VRMC_vrm`, `VRMC_springBone`, `VRMC_materials_mtoon` and to accessor data
  anyway; the glTF core is a small struct set (`nodes`, `meshes`,
  `accessors`, `bufferViews`, `materials`, `textures`, `skins`).

Decision: start with a custom parser (no new dependency, full access to
extensions), structured as `internal/vrm`-style packages under `native/`
(`gltf.go` for the container, `vrm0.go` / `vrm1.go` for the extensions). If the
core parsing grows beyond ~500 lines, reconsider `qmuntal/gltf`.

VRM 0.x and 1.0 differ mainly in extension names and coordinate conventions
(0.x is `VRM`, right-handed with a -Z forward flip; 1.0 is `VRMC_vrm` and
`VRMC_springBone`). Both are normalized into one internal representation:
`Model { meshes, materials, textures, nodes, humanoid map, expressions,
springJoints, lookAt }`.

Asset compatibility document (required deliverable, kept next to the code)
will track each feature as implemented / partial / unsupported.

---

## 4. MToon implementation

MToon is a toon BRDF with a small, fixed feature set; the plan is a dedicated
GLSL fragment shader:

- Base color texture * base color factor; shade color factor * shade
  multiply texture on the shadow side. `shadingToony` sets the ramp width the
  way three-vrm does: `linearstep(-f, f, N.L + shift)` with `f = 1 - toony`.
- Matcap (`matcapFactor * matcapTexture`) added after shading.
- Rim lighting: `rimFactor * pow(1 - saturate(N.V), rimFresnelPower) * smoothstep(...)`.
- Emission, outline (inverted hull pass with `outlineWidthMode` world/screen),
  alpha cutoff/transparent blending.
- `MToon` parameters map 1:1 from `VRMC_materials_mtoon` (1.0) and
  `VRM.materialProperties` (0.x).

The prototype's pipeline is opaque with depth testing; MToon needs an
alpha-blended pipeline variant and a second outline pipeline. Compatibility
target first: `mai.vrm`'s 8 materials (all MToon), then general cases.

---

## 5. Skeletal animation

- Parse `skins[].joints`, `inverseBindMatrices`, and mesh `JOINTS_0` /
  `WEIGHTS_0` attributes into 4-influence skinning.
- Keep a bone hierarchy mirroring the glTF node tree, mapped to VRM humanoid
  bones by name from the extension.
- Skinning on the GPU: bone matrices go into a per-frame storage buffer
  (mat4 palette); the vertex shader does the 4-weight blend. This avoids CPU
  vertex transforms entirely.
- CPU-side animation: sample VRMA clips (they are glTF animations keyed by
  humanoid node names) with linear interpolation, evaluate the mixer each
  frame, then compose layered animations (idle loop + one-shot actions +
  procedural offsets).
- Spring bones run on the CPU (per-joint Verlet/spring integration with the
  collider spheres from `VRMC_springBone`) - typically 110 joints for
  `mai.vrm`, cheap enough at 60 Hz.
- Lip sync drives expression blend-shape weights (mouth vowels) from the
  existing `AudioPlayer`-style timeline; the Go port reuses the viseme
  schedule algorithm.

---

## 6. Character hit testing

The window is not the hit target - the character is:

1. Build interaction capsules for head, face, hair, torso, arms, hands, legs,
   feet from the humanoid bone positions after skinning (capsule per bone
   segment, radius from the mesh bounds).
2. On mouse move, ray-cast the pointer ray against the capsules (and against
   the actual mesh triangles for fine picking) in the renderer's world space.
3. The hit result drives:
   - `WM_NCHITTEST`: return `HTCLIENT` when the ray hits the character,
     `HTTRANSPARENT` when it does not (passes the click to the window below).
   - Cursor changes and interaction dispatch (head pat, grab, hand poke).
4. Capsule positions are updated from the same skeleton state used to render,
   so hitboxes cannot drift from visible geometry.

Because `WM_NCHITTEST` runs in the window procedure (UI thread), the hit result
must be computed from the last rendered skeleton snapshot, guarded by a small
mutex or an atomic snapshot pointer. NCHITTEST must return fast - ray vs.
capsules is microseconds; triangle-precise picking is only done on click, not
on hover.

Alternative for the layered path (B): `UpdateLayeredWindow` already gives
per-pixel alpha hit testing for free - a transparent pixel passes through
without any code. Then capsule testing is only needed for *semantic*
interactions (head vs. body), not for pass-through.

---

## 7. Mouse input architecture

- `WM_NCHITTEST` decides per position whether the window accepts the event.
- On press over the character: `SetCapture(hwnd)` and record the grab point;
  dragging moves the character (or window) with `SetWindowPos` while captured.
- `WM_MOUSEMOVE` continues to arrive outside the window bounds while captured.
- Release: `ReleaseCapture()` on `WM_LBUTTONUP`; handle
  `WM_CAPTURECHANGED` to release state if capture is lost (e.g., alt-tab).
- `WS_EX_NOACTIVATE` keeps Mai from stealing focus; she never activates on
  click. Right-click opens the companion menu (a separate small popup).
- Double-click reactions are classified from consecutive clicks within
  `GetDoubleClickTime()`.

The existing overlay already implements host-side dragging with capture
(`transparent/main.go` `beginDrag`/`dragMove`/`endDrag`), which informs this.

Phase 4 results (verified on this machine):

- Capsule hitboxes are built from the humanoid skeleton (`buildHitboxes`):
  head (shared by face/hair), torso chain, arms, hands, legs, feet, radii as
  fractions of model height.
- `WM_NCHITTEST` returns `HTCLIENT` on the character and `HTTRANSPARENT`
  elsewhere; the layered window also passes alpha-0 pixels through natively.
- Overlapping capsules at the neck resolve by part priority, so a click near
  the head is a head pat rather than a chest click.
- Press on the body starts a drag (`SetCapture`), cursor moves reposition the
  window even outside its original bounds, release ends it, and
  `WM_CAPTURECHANGED` ends a drag that lost capture.
- Head clicks start a decaying nod applied to the head joint; double clicks
  and right-click (companion menu) are classified.
- Events (`head_patted`, `double_click`, `drag_started`, `drag_released`,
  `menu`) are queued for the Go core on a bounded channel.
- `go test` covers ray/capsule, end-sphere, misses, priority and the
  project/ray round trip; `-selftest` drives synthetic Win32 messages and
  asserts 11 state transitions in both the opaque and the layered window.
- Not yet possible without a human: confirming the reactions look right on
  screen; facial expressions and gaze are Phase 5.

---

## 8. Desktop physics

A pure Go simulation independent of rendering, stepped at a fixed 60 Hz:

- State: position, velocity, grounded flag, current surface reference.
- Forces: gravity (`980 px/s^2` scaled by DPI), walk impulse, jump impulse.
- Surfaces: horizontal segments (window top edges, taskbar top) with owner
  window handles; the character lands when its feet cross a segment while
  falling. The taskbar floor comes from `SPI_GETWORKAREA`.
- Collision: AABB against surface segments and screen bounds; horizontal
  blocking against window sides.
- States: idle, walk, run, jump, fall, land, sit, stand, grabbed (dragged by
  the mouse). Each state maps to an animation clip; transitions are
  crossfaded. `sit` currently shares the idle clip (no sit VRMA asset).
- When a supporting window moves, the surface moves with it and the character
  follows (anchored to the owner window's handle, not the raw screen rect).
- When a supporting window disappears/minimizes, the surface vanishes and the
  character falls.

Tuning (implemented): gravity 3200 px/s^2, jump 870 px/s, terminal fall speed
1200 px/s, horizontal air drag 0.94 per 60 Hz frame, a 0.15 restitution
rebound on hard landings and a 1400 px/s cap on the velocity she is thrown
with. The constants are the shapes of a common 2D-pet reference set scaled to
her 720 px height: a jump clears ~120 px in ~0.55 s and a long fall
accelerates with weight instead of reading as a dropped sprite. While the
pointer carries her, the body anchor follows the window, so she is dropped
where the user lets go.

### Gaze and locomotion clips

The camera sits at mid-body height, which made her stare over the viewer's
head. `gazeTarget` computes the pitch/yaw from the head joint to the camera,
and `trackGaze` eases it with the reference look-at's clamp (~35 degrees) before
the pose is applied. The gaze is distributed like a real look-at: the eye bones
take up to the VRM range (~12 degrees yaw, 10 pitch), the neck 35% and the head
65% of the remainder. Blink is a state machine (random 2.5-6 s intervals,
asymmetric close/open, partial and double blinks) instead of a fixed pulse, and
it keeps running while she smiles. Walking is horizontal, so `locomotionClip` plays the
left/right profile VRMA for the direction of travel (`-walk-left`,
`-walk-right`) and falls back to `-walk`; playing the front walk while the
window slides sideways is what read as skating. Hard landings trigger a
startled face and a short nod.

### Autonomous behavior

`behavior.go` is a deterministic state machine (`idle -> walk -> rest`) that
drives the same body the user does:

- idle: glances around for a moment, then chooses a destination;
- walk: walks toward a random x on the desktop, or (about half the time) under
  a reachable window top - a ledge 20..105 px above her feet - and jumps onto
  it. Landing on a window top is the existing surface collision, so she then
  rides the window if it moves;
- rest: stands still for 3-6 s; physics sits her down after 2.5 s, which plays
  the sit state.

User input (arrow keys, space, dragging) or speaking suspends the autopilot
for a few seconds, so she never fights the user. It is enabled with
`-autopilot` (default) when `-physics` is on.

### Carried reactions

Pointer deltas while dragging feed `companionState.onCarried`: she opens with
a surprised expression, a fast swing raises a dizzy value that wobbles the
head (roll/yaw circle), and a lift is more startling than a sideways swing.
After the drop the expression turns relaxed and the wobble decays over ~1.5 s.

The renderer reads an immutable snapshot of the physics state each frame
(atomic pointer or channel), so physics and rendering never share mutable
state.

---

## 9. Application-window tracking

Implemented in `windows_tracker.go` (Phase 7):

- `EnumWindows` + `GetWindowTextW` + `IsWindowVisible` enumerate the initial
  window list; the companion's own HWND is excluded.
- `DwmGetWindowAttribute(DWMWA_EXTENDED_FRAME_BOUNDS)` gives the visible frame
  (no invisible resize border), falling back to `GetWindowRect`.
- `DwmGetWindowAttribute(DWMWA_CLOAKED)` skips windows on other virtual
  desktops and suspended UWP apps; `GetWindowPlacement` skips minimized ones.
- `SetWinEventHook(EVENT_SYSTEM_FOREGROUND | EVENT_SYSTEM_MINIMIZESTART/END |
  EVENT_OBJECT_CREATE/DESTROY/SHOW/HIDE/LOCATIONCHANGE, WINEVENT_OUTOFCONTEXT |
  WINEVENT_SKIPOWNPROCESS)` marks the list dirty when windows appear, move,
  minimize or vanish. The callback only sets a flag; it never calls back into
  the renderer.
- Because hook events can be dropped when the queue overflows, the list is
  also re-enumerated at least once a second (`fallbackRefresh`), so a window
  can never stay invisible to the physics for good.
- `surfaces()` exposes every tracked window's top edge as a physics platform
  `{Left, Right, Top, Owner=HWND}`; the physics matches surfaces by owner so
  the character follows a window that moves (verified: see §12, Phase 7).

The hook is out-of-context, so no DLL injection is involved. The callback runs
on the render thread while it dispatches messages, which keeps the window list
single-threaded.

The desktop floor is the primary monitor's work area bottom
(`SystemParametersInfo(SPI_GETWORKAREA)`), so she stands on the taskbar rather
than sinking behind it.

Known limits: only top-level windows with a non-empty title and at least
50x20 px are platforms; windows without a title (some games, custom chrome)
are skipped. Multi-monitor work areas use the primary monitor's taskbar.
The sit state uses the idle clip because the asset set has no sit VRMA.

---

## 10. Go core integration

Implemented in `bridge.go`, `core_protocol.go`, `companion.go`, `lipsync.go`
and `renderer_api.go` (Phase 8). The native renderer is another client of the
existing companion hub — the same socket the browser overlay uses — so the Go
AI/ASR/TTS core, event bus, presence and protocol types are unchanged.

Go -> renderer (received and applied):

- `status.changed` and `companion.presence` (reconnect snapshot: phase,
  emotion, intensity).
- `companion.phase` (`listening`, `thinking`, `speaking`, `interrupted`,
  `idle`, `wake`): selects the head status pose, speaking state and mouth.
- `emotion.mai` and `emotion.detected`: crossfade the expression map mirrored
  from the overlay's `EMOTION_MAP`; after 4 s without speech she relaxes to
  neutral, and speaking suspends that reset.
- `companion.prosody` (pause ratio, pitch variance) is received; the current
  text scheduler ignores it because the PCM envelope already carries measured
  loudness, but it is kept for head-beat tuning.
- `chat.response` with `done:false` marks the exact moment a sentence's audio
  starts; text is mapped to VRM mouth shapes with the browser's vowel and
  punctuation rules. The core also publishes the whole reply once with
  `done:true` before streaming (the legacy transcript path); that is a
  completion marker, not a sentence start, so the renderer ignores it for
  lip-sync (an empty `done:true` closes the mouth).
- Binary TTS frames (tag `0x54`, same 14-byte header) carry the PCM while the
  sentence plays, so they usually arrive *after* its `chat.response`. The first
  chunk corrects the text-estimated duration to the measured
  `duration_seconds`, and each chunk's 40 ms RMS windows are appended to the
  active sentence. Loudness is indexed by playback time (`elapsed / 40 ms`),
  not by the number of windows received so far, so the mouth tracks the voice
  as the buffer fills. PCM that arrives while no sentence is playing is still
  collected into a pending envelope and bound to the next `chat.response`,
  which keeps prefetch-style publishers and the synthetic hub tests working.
- `companion.action` / `companion.dance`: physical actions (`actions.go`).
  `jump`/`wave`/`clap` play the repo-root `vrma/Jump.vrma`,
  `Goodbye.vrma` and `Clapping.vrma` clips (52 channels, ~3.93 s each,
  discovered relative to the working directory or executable, or supplied
  with `-jump`/`-wave`/`-clap`; absent clips degrade gracefully — jump
  falls back to a procedural hop, wave/clap keep the expression reaction).
  `spin` (root yaw 360° eased over 0.8 s), `bow` (spine+chest+head fold over
  1.2 s) and `backflip` (jump clip compressed onto a ~1 s arc plus a root
  pitch flip, landing upright) are procedural. `walk`/`run` set a persistent
  locomotion intent (arrow keys always preempt it); `stop` fades the current
  action out. One action plays at a time over the base clip with a 0.25 s
  smoothstep blend in/out (snapshot blend, never a pop); requests queue
  (single slot, latest wins) behind locomotion and drop while the physics
  body is airborne unless jump-family. `dance` loops only a clip supplied
  with `-dance`: the bundled `VRMA_MotionPack` clips are poses (show body,
  greeting, peace, shoot, spin, model pose, squat — probed 7.3–11.8 s), not
  dances, so none is mislabelled as one. Autopilot ambient gestures
  (`behavior.go`, on arrival, 18% roll, 12 s renderer cooldown) and emotion
  reflexes (strong surprise → small hop, excitement → clap; 6 s cooldown,
  never while speaking) feed the same queue.
- Richer expressions (`companion.go`): `mai.vrm` presets are only happy,
  angry, sad, relaxed, surprised, aa/ih/ou/ee/oh, blink/blinkLeft/blinkRight
  and neutral — no blush/think/lookUp — so `shy` (happy 0.3 + down/aside
  gaze aversion + head tilt), `shock` (surprised 0.9 + aa 0.35 spike,
  1.4 s hold), `flabbergasted` (surprised 0.8 + aa 0.5 + head recoil/spine
  lean-back), `thinking` (look-up gaze under the existing down-aversion),
  and pose/gaze/lean enrichments for excited/touched/tease/skeptical/
  stressed/frustrated are built from those presets plus head, gaze and
  spine offsets. Intensity scales weights and offsets alike; pose/gaze/lean
  crossfade and decay to neutral with the weights. Lip sync remains the
  last writer for mouth shapes while a sentence plays.
- `companion.automation` is not consumed yet: desktop automation gestures are
  choreography the native character does not implement (Phase 9 scope).

Renderer -> Go: one new client method, `companion.interaction` with
`{kind, part}`. `internal/server/handler.go` publishes it as a
`companion.interaction` bus event so the core can acknowledge head pats,
double clicks and drags. The renderer sends `head_patted`, `double_click`,
`drag_started`, `drag_released` and `menu`.

Transport details: `-ws ws://127.0.0.1:8080/ws -token ...` (token as the query
parameter the hub already accepts). The client reconnects with bounded
exponential backoff (1 s doubling to 30 s, reset after a successful dial) and
never blocks the render thread: notifications go through a bounded channel
drained every frame, interactions through a bounded outbound queue.

`native/renderer_api.go` defines the small `Renderer` interface
(`SetEmotion`, `SetPhase`, `SetLipSync`, `PlayAction`) that `companionState`
implements, so an in-process core can drive the character later without JSON.

---

## 11. Performance targets

GTX 1650 4 GB, Ryzen 5 5600H, 16 GB RAM:

- 60 FPS with `mai.vrm` (54k triangles, 8 materials) and depth-tested
  rendering; measure before optimizing.
- No per-frame CPU readbacks except the single copy in presentation path B.
- One command buffer per frame in flight (2 frames), one fence wait per frame.
- Idle throttling: when no animation, physics or input is active, render at
  10 FPS or skip frames (overlay apps must not burn a core at idle).
- Spring bones and skinning only run when the character is visible.
- Measure with the prototype's frame timing before claiming any win.

Current state: the per-frame present copy avoids per-pixel multiplies for the
two dominant cases (alpha 0 and 255) and handles a whole pixel per iteration;
on a synthetic 520x720 frame (15% character coverage, 2k edge pixels) it runs
in 0.56 ms instead of 2.51 ms (-77%). MSAA is enabled by default (`-msaa 4`,
clamped to the device's color/depth sample limits): the render pass resolves
in-subpass into the readback/swapchain image, so there is still exactly one
readback and no `vkCmdResolveImage`. At 4x a presented overlay frame gains
1763 partial-alpha edge pixels (0 at 1x), which is the anti-aliased outline.

---

## 12. Implementation order and current status

| Phase | Scope | Status |
|---|---|---|
| 0 | Audit + this design document | done |
| 1 | Native Vulkan prototype: Win32 window, swapchain, depth-tested 3D cube, offscreen PNG readback | **verified** |
| 2 | Native Windows overlay: per-pixel transparency + pass-through | **verified** (layered ULW path; see §2) |
| 3 | Basic VRM: load `mai.vrm`, draw with MToon subset | **verified** (skinned rest pose; see VRM_COMPAT.md) |
| 4 | Interaction: head hit testing, grab/drag, capture | **verified** (synthetic-input self-test; see §7) |
| 5 | Animation: expressions, skeletal animation, VRMA | partial: VRMA skeletal playback, animated hitboxes, expressions/morph targets, blink, spring bones, head-pat reaction, audio-driven lip sync, eye/neck/head gaze toward the viewer, natural randomised blink, a true two-clip crossfade and fixed-step spring bones verified; MToon matcap/rim/outline remain |
| 6 | Desktop physics | **verified** (unit tests + synthetic key input; window-edge surfaces are Phase 7) |
| 7 | Window awareness (sit on edges) | **verified**: lands on another app window's top edge (feet exactly on the DWM top), follows it when moved, falls to the taskbar top when it closes; tracker unit tests + fallback refresh. Sit uses the idle clip (no sit asset) |
| 8 | Go integration (WS + Renderer interface) | **verified against a protocol-faithful fake hub and the live Go core**: connect + presence/status/phase/emotion/prosody/chat/binary TTS all applied, mouth shapes observed (`aa`, `ih/1.00`), the thinking head pose observed, reconnect test, and `companion.interaction` reaches the hub. In the live run the PCM streams *after* `chat.response`, so the first chunk corrects the text duration and its RMS windows feed the playing sentence; a legacy whole-reply `done:true` is ignored for lip-sync. See §10 |
| 9 | Migration: remove WebView2 renderer after acceptance tests | **verified / done**: full live acceptance against `mai.exe --companion` (real LLM + streaming TTS): a 5.76 s measured envelope drove eight visemes with varying openness, head pats and torso drag reached the hub, no write/eviction errors, and the 16/16 synthetic-input selftest passed. `transparent/` (WebView2 host + page) was deleted, the `/virtual/` route and `go-webview2` dependency removed, and `make companion-native` is now the desktop path; `make stop` stops the renderer before the server. Known gap: `companion.automation` walk directives are not consumed by the native renderer (README) |

## 13. Prototype commands

```sh
cd native
go run . -info                 # enumerate Vulkan devices
go run .                       # window with the spinning cube
go run . -overlay -w 320 -h 480 # transparent click-through layered overlay
go run . -overlay -physics -windows -vrm ... -vrma ... # desktop pet on window edges
go run . -overlay -physics -windows -vrm ... -vrma ... -ws ws://127.0.0.1:8080/ws # driven by the Go core
go run . -offscreen 640x480 -out frame.png   # headless render + PNG readback
go run . -validate -hidden -frames 3        # validation layer, no window
go run . -gpu 0                # force the GPU that drives the display
go run . -msaa 8               # raise the MSAA sample count (1 disables)
go test .                      # physics, tracker, interaction, animation, bridge, lip-sync tests
```

From the repository root, `make companion-native` builds this module, starts the
companion server and launches the renderer against
`ws://127.0.0.1:8080/ws`. The WebView2 overlay was retired after the live
acceptance run; `make companion` now serves only the browser UI.

Shaders: `glslangValidator -V shaders/cube.vert -o shaders/cube_vs.spv` (and
the fragment shader); the SPIR-V is committed and embedded, so no shader
compiler is needed to build.
