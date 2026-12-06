# Mai Native Companion — Facial & Body Animation Review

Analysis-only deliverable. No repository files were modified.

Scope: `native/*.go` (companion, lipsync, animation, vrm_character, character, spring, physics, renderer, interact), `native/vrm/vrm1.go`, `native/DESIGN.md`, `native/VRM_COMPAT.md`, plus the actual assets `mai.vrm`, `idle_loop.vrma` and the five walk VARMAs. The browser overlay (`internal/server/static/js/character.js`) is used as the intended-fidelity reference because the native port replaces it.

## 0. Measured asset facts (these drive every recommendation)

| Fact | Value |
|---|---|
| `mai.vrm` | VRM 1.0, 3 skins, 3 meshes, 8 MToon materials, 13 textures, 54 humanoid bones |
| Expression presets | 14: `aa angry blink blinkLeft blinkRight ee happy ih neutral oh ou relaxed sad surprised` |
| Missing presets | `lookUp/lookDown/lookLeft/lookRight`, `blush`, `think`, `jawOpen`, brow/cheek/tongue presets |
| Eye bones | `leftEye` node 19, `rightEye` node 20, children of `head` (18), present in all 3 skins |
| Look-at extension | Present in the file (`type: bone`, `offsetFromHeadBone [0,0.06,0]`, range map 8–12° horiz, 10° vert), **never parsed** (`vrm/vrm.go` has no LookAt field; `vrm1.go` ignores it) |
| Face mesh | node 139 / mesh 0: 4 primitives × 57 morph targets (228 bind slots); presets bind unique targets 0–5, 13–15, 39–43 |
| Spring bones | 32 chains, 110 joints, 12 collider groups |
| `idle_loop.vrma` | 10.375 s, 250 keys, 28 channels (hips translation + body/arm/leg rotations), loop seam = 0 |
| Walk VARMAs | 4.2 s, 127 keys each; all five are **distinct** clips (different checksums), seam 0.0143 on `leftUpperLeg` |

## 1. Expression fidelity

### 1.1 Composition model: layered last-write with per-target additive blending

There is no explicit priority system; priority is call order.

- `companionState.apply` (`companion.go:619-664`) runs during `poseCharacter` after the skeletal clips and before `updateJointMatrices`.
- Emotions are written first for every name any emotion can drive (`companion.go:624-626`). `emotionBlend.set` zeroes all targets before applying the new spec (`companion.go:118-125`), so emotions are mutually exclusive at the target level (multi-expression emotions such as `excited = surprised 0.6 + happy 0.3 + aa 0.12` coexist internally).
- Mouth vowels are written next. For the five vowels, the value is `max(emotionWeight, lipOpen)` for the active viseme and the emotion weight otherwise (`companion.go:629-635`). So lip sync is a **max**, not an add.
- `blink` is written last, in `poseCharacter` (`animation.go:173-186`), after springs. It overwrites any other blink source every frame.

At the morph-target level `blendMorphs` (`character.go:203-249`) sums all expression sources for a target and clamps to 1. That is VRM-spec correct and is genuinely additive, but in `mai.vrm` every preset binds a unique target, so cross-preset addition never happens except for the mouth region where `aa` from an emotion and `aa` from lip sync are merged by the max above. `ExprWeights` is never cleared, so any expression not written this frame keeps its previous value; today every driven name is written each frame, but it is a fragile implicit contract.

**Verdict:** correct for this asset, but there is no layer/priority abstraction to build micro-expressions, blink variants or gaze onto. A small `expressionMixer` (base emotion, lip layer, blink layer, micro layer) with per-layer weights and one final clamp would make the next features testable.

### 1.2 Blink

Current (`animation.go:173-186`):

- Fixed 3.4 s period, fixed 0.15 s duration, symmetric sine pulse. No randomness, no partial blinks, no double blinks.
- Suppressed completely when `happy > 0.6`. Since `happy` sits at 0.7 at full intensity, a happy character simply stops blinking for as long as the emotion lasts (which, while speaking, can be minutes). That reads as a dead-eyed stare far more strongly than it avoids a squint conflict.
- Uses only `blink`; `blinkLeft`/`blinkRight` are never used.
- The `double_click` reaction named `"blink"` (`companion.go:582-584`) does not blink at all: it applies a 0.08 rad head roll (`companion.go:651-652`). Misleading and weaker than intended.

The browser reference (`character.js:6-14, 1409-1502`) has random 2.5–6 s intervals, 80 ms close / 120–250 ms open, 25% partial, 18% double, and skips only when eyes are already closed or happy is very high. The native port is a regression.

### 1.3 Emotions

`emotionBlend` (`companion.go:93-159`) is a constant-rate linear ramp toward the target, a 4 s hold, then a linear 0.8 s return to zero.

Why it does not feel human:

- **Uniform timing.** Every emotion has the same hold and release regardless of kind; surprise, sadness and anger have very different natural durations. Onset uses the spec `blend` (0.15–0.7 s) but the curve is linear, so there is no ease-in/out.
- **Speaking freezes decay.** The hold timer only ticks when `!speaking && named` (`companion.go:136`). A long reply keeps a single expression frozen on the face for the whole turn.
- **No micro-life.** Nothing flickers, drifts or decays subtly; between events the face is static.
- **No coupling to head/gaze/blink.** The emotion changes only morph weights. Humans change eyes, brows, head tilt and gaze together.
- **Missing semantics.** The native map honestly drops presets this VRM lacks, but `skeptical` collapses to `surprised 0.2`, `shy` to `happy 0.25`, `stressed` to `angry 0.5`. The browser's `think`/`lookUp`/`blush` intent can be partially restored with head tilt + gaze instead of morphs.
- **Rest face.** When no emotion is active all weights are zero; there is no relaxed baseline. A VRM rest face is often slightly blank.

### 1.4 Lip sync

Strengths: text viseme schedule, measured 40 ms RMS envelope indexed by playback time (`lipsync.go:394-412`), asymmetric attack/release smoothing (30/60 ms, `lipsync.go:413-419`), live envelope correction when PCM arrives after `chat.response`, and tests for all of it.

Weaknesses:

- **No coarticulation.** Exactly one viseme is active per frame; the shape snaps at segment boundaries (`lipsync.go:394-429`). Only openness is smoothed, never the shape. A 40–60 ms raised-cosine crossfade between adjacent vowel weights is cheap and would be the single biggest mouth-quality gain.
- **Text heuristics, not phonemes.** Every vowel letter becomes a full vowel segment, consonants become weighted pauses, digraphs/diphthongs/silent letters are wrong. The envelope hides amplitude errors but not shape errors.
- **No consonant closure.** `m/b/p` cannot close the lips: the VRM exposes only vowel presets plus the unnamed 57 targets. This is an asset ceiling, not a code bug.
- **Start energy 0.72** (`lipsync.go:314`) opens the mouth at 72% before any envelope is known; it decays but adds a small false opening at every sentence start.
- **No audio clock.** The renderer advances `elapsed` by frame dt. If the core's audio playback is buffered by even 100 ms, the mouth leads. There is no timestamp in the TTS frame to correct it.
- **Live chunks clamp to the last window** (`lipsync.go:405-407`): if PCM lags, a loud last window holds the mouth open until more arrives.

### 1.5 Gaze and the missing `look*` presets

`lookUp/lookDown/lookLeft/lookRight` are absent from `mai.vrm`, so the browser-style expression-based gaze would be a no-op even in the web overlay. What matters:

- Gaze is still fully achievable because the VRM has `leftEye`/`rightEye` humanoid bones in the skin and a proper bone-based `lookAt` extension with tuned ranges.
- The native code currently rotates nothing for the eyes. `blink` moves only the lids. Between head beats the eyeballs are frozen.
- `VRM_COMPAT.md:38,62` already records "Look-at / gaze: no".

## 2. Head and eye behaviour

The head is driven only by `statusPoses` (`companion.go:78-91`), smoothed exponentially at 6/s (`companion.go:271-278`), plus the nod/beat/blink-roll reactions (`companion.go:645-657`) and the carry wobble (`companion.go:639-644`). Everything is applied to the `head` node only.

What that costs:

- **No eye contact.** The eyes stay fixed while the head turns ±7–9°. At normal screen distance the eyes are the dominant cue for where she is attending; without them she looks "through" the user. This is the largest presence gap in the whole codebase, larger than any morph tuning.
- **No look-at.** Nothing turns toward the cursor, the user or a spoken sentence.
- **No neck/chest participation.** A human head turn is distributed (browser: head full + neck 0.4). Rotating only the head looks owl-like.
- **No spring/overshoot.** The exponential ease is monotonic; it never settles with a tiny overshoot or lag, so it reads mechanical.
- **No conversational beats.** Speaking only sets a constant 0.04 pitch. The received `prosody` (pause ratio, pitch variance) is stored (`companion.go:338-346`) and **never read anywhere**. It is a free, already-wired signal.
- **No micro-motion.** Between events the head is perfectly still.

Cheap, correct gaze (grounded in what exists):

1. Add `eyeNodes` (from `Humanoid["leftEye"/"rightEye"]`) and reuse `head`.
2. Target: `GetCursorPos` (already bound, `win32_windows.go:361`) → `screenToClient` → camera ray (`camera.rayFor`, used by hit-testing) → intersect a horizontal plane at head height. If the cursor is outside the window, target the camera position (the user's face). This is ~30 lines and no GPU work.
3. Convert the target direction into head-local space using the inverse of `d.Global[head]` rotation. For each eye apply `q = quatFromTo(+Z, dirHead)`, clamped to the VRM range map (8–12° horizontal, 10° vertical), then `Local[eye] = q * Local[eye]`. Because the eye is a child of head, a rotation expressed in head space composes on the left directly.
4. Let the remainder drive neck/head: e.g. 20% neck, 10% head, clamped ±10°, on top of the status pose.
5. Replace smooth pursuit for everything with a fixation/saccade state machine (CPT intervals from the browser, 0.8–4.4 s), a fast 40–60 ms eye slew toward each new fixation, micro-drift sin, and blink-triggered recentering. Mouse tracking should use smooth pursuit only while the cursor moves slowly.
6. Emotion motifs: thinking → up-left; shy/uncertain → down-side aversion for 1.5 s with an 8 s cooldown; skeptical → side-eye; sad → down; surprised → wide direct.

Verification: pure-Go unit tests for target→angles (monotonic, clamped, continuous), a `-verbose` gaze line, and offscreen renders with a forced target at screen corners.

## 3. Motion fluidity

### 3.1 VRMA playback

- Sampling is correct: binary search + slerp for rotations, lerp for translation (`animation.go:42-78`). All shipped clips are LINEAR, so the STEP/CUBICSPLINE skip costs nothing today.
- Retargeting is rotation-copy plus hips-scaled translation (`animation.go:242-311`), reasonable for VRM→VRM.
- The idle loop is seamless (measured seam 0). The walk loop has a small ~0.014 quaternion seam on `leftUpperLeg`; a 2-frame ease at the wrap would remove it.
- Only `clips[0]` of each file is loaded; no time-scale, no per-layer weight, `playbackState.weight` is unused.

### 3.2 Crossfade (0.25 s)

`setLocomotion` (`interact_windows.go:183-193`) snapshots the current `Local` slice, then `poseCharacter` blends that **frozen** snapshot toward the new clip (`animation.go:151-155`).

Problems:

- The old clip does not advance during the fade; a mid-stride walk freezes for a quarter second.
- The new clip starts at `time = 0`; returning to idle always restarts the idle at frame 0, a visible pose reset even under the fade.
- `prevPose` includes last frame's head/spring/action offsets. Then `companion.apply` adds the current head offset again on top of the partially blended old head offset → head over-rotation at the start of every transition.
- A second transition during the fade overwrites `prevPose` with a half-blended pose → a hop.
- The 0.25 duration is duplicated as a literal in two places.

A real two-clip mixer (both playback states advancing, one weight ramping with smoothstep) is a small change and removes all of these.

### 3.3 Locomotion states

`Body.AnimationState` (`physics.go:245-265`) produces `carried, jump, fall, sit, run, walk, land, idle`, but `poseCharacter` only branches on `walk`/`run` vs idle (`animation.go:122-129`). Therefore:

- Jump, fall, land and sit all play the idle loop. No air pose, no anticipation, no landing squash, no fold-legged sit.
- Running plays the walk clip at the same speed (220 px/s body vs 90 px/s walk), guaranteeing heavy foot sliding.
- The walk clip's playback rate is never tied to horizontal speed.
- `Facing` is never used by animation. Only one `walkClip` is loaded even though five distinct directional clips ship; left/right movement uses the same front-facing clip. This is the clearest unused-asset win.

### 3.4 Spring bones

`updateSprings` (`spring.go:100-178`) is a per-frame Verlet tail sim. It works and is well tested, but:

- The inertia term `(cur - prev) * (1 - drag)` is per frame, and the gravity term is `g * dt²`. Both are frame-rate dependent: at 144 Hz the hair is stiffer and sags less than at 60 Hz; at 30 Hz it is floppier. A fixed 60/120 Hz accumulator with substeps fixes it.
- No external acceleration: because the window moves and the skeleton does not, jumping, falling and dragging produce **zero** hair/skirt inertia. The head pose does feed the springs (applied before posing), but desktop motion does not.
- The head-pat nod is applied to the bone palette **after** the spring pass (`character.go:537-541`), so eyes and hair do not follow that nod. Worse, a head pat triggers both the companion `nod` reaction (`companion.go:577-581`) and the palette-level nod (`interact_windows.go:76-82`) → two overlapping nods with different curves.
- Collider push-out only moves the tail; acceptable for hair, but no per-joint stiffness variation.

## 4. Prioritised optimisation list

Impact/effort relative to this codebase and these assets. "Verify" lists what the repo already supports (unit tests, `-verbose`, `-offscreen`, `-selftest`).

### High impact, low/medium effort

**H1. Eye gaze + neck/head assist (highest presence win).**
Where: `companion.go` (`update`, new `gaze` state, apply), `vrm_character.go`/`character.go` (expose eye node indices, optionally parse the VRM `lookAt` range map from `doc.Extensions["VRMC_vrm"]`).
How: cursor→plane target, head-local direction, clamped eye rotation, saccade/fixation, micro-drift, emotion motifs.
Verify: unit tests for angle mapping/clamping; `-verbose` gaze log; offscreen renders with forced corner targets.

**H2. Natural blink state machine.**
Where: replace `animation.go:173-186` with a `blinkState` in `companion.go` updated from `update`.
How: seeded RNG; 2.5–6 s interval, 80 ms close, 120–250 ms open, 25% partial, 18% double, `blinkLeft/Right` winks; scale by `1-0.8*happy` instead of zeroing; force a blink on emotion change to mask the morph transition; skip when `surprised` is high.
Verify: deterministic unit tests with a fixed seed; frame-by-frame weight assertions.

**H3. Spring-damper head with neck distribution and micro-motion.**
Where: `companion.go:271-278` (replace the exponential step).
How: critically/under-damped 2nd order (browser uses stiffness 120, damping 16, mass 1), split 60% head / 40% neck, plus slow drift and breath-coupled pitch.
Verify: unit test for settle time and bounded overshoot; visually via offscreen frames after a phase change.

**H4. Emotion envelope + micro-expressions + gaze motifs.**
Where: `companion.go` (`emotionBlend`, `emotionSpecs`).
How: per-emotion attack/hold/release and ease curves; exponential release; do not freeze decay forever while speaking; add a micro-expression layer (3–8 s timer, 0.5–1.5 s sine envelope, 0.03–0.1 amplitude on available presets); spontaneous smile; map `think/shy/skeptical/stressed` to head+gaze when the morph does not exist.
Verify: unit tests for per-emotion timing and that micro never exceeds a cap or fights an active emotion.

**H5. Directional walk clips + playback rate from speed.**
Where: `main.go` (load all five clips), `animation.go:122-129`, `interact_windows.go:183-193`.
How: pick `walk-front/profile/three-quarter` by `Facing` with hysteresis; scale clip time by `bodySpeed / bakedStrideSpeed` (estimate stride speed from foot world travel per cycle, or calibrate one constant per clip); run uses the same clip at a higher rate or a run variant if ever authored.
Verify: instrument foot world X vs window velocity and assert near-zero slip over a cycle; physics test for direction changes.

**H6. Procedural jump/fall/land/sit poses + landing squash.**
Where: `animation.go:118-167`, `physics.go` (record impact velocity before zeroing it).
How: additive local rotations for knees/arms/hips by state; on landing a damped hip dip + knee bend scaled by impact speed over ~0.3 s; simple seated leg fold for `sit`.
Verify: physics test exposes impact speed; offscreen captures at fixed states; frame logs.

**H7. True crossfade mixer.**
Where: `animation.go:118-167`, `interact_windows.go:183-214`.
How: keep two `playbackState`s advancing, ramp a weight with smoothstep over a per-transition duration (0.2 s walk/idle, 0.1 s direction changes), blend per node, then apply companion overlays. Preserve idle phase on return.
Verify: unit test that a 50% blend equals the midpoint of both clips at their live times; existing selftest assertion (`selftest_windows.go:171`) still passes.

### Medium impact

**M1. Lip-sync coarticulation.** `lipsync.go:385-430`: crossfade the two adjacent segments over 40–60 ms; normalise the pair so the total is ≤ 1. Effort: small. Verify: schedule test that both shapes are nonzero mid-boundary and sum ≤ 1.

**M2. Prosody-driven head/eyebrow beats.** `companion.go:214-217,338-346`: pitch variance scales nod amplitude and head lift; pause ratio triggers a blink + breath + gaze re-fixation. Effort: small (data already arrives). Verify: unit test with synthetic prosody.

**M3. Spring fixed timestep + external acceleration.** `spring.go:100-178`: accumulator at 120 Hz, max 4 substeps; add window/body acceleration transformed into model space while carried/jumping. Effort: small–medium. Verify: compare tail angle after equal real time at 30/60/144 Hz; carry test asserts tail deflection opposite to drag acceleration.

**M4. Carry body language.** `companion.go:543-571` + `apply`: leg dangle from `swing`, arms slightly out, eye jitter while dizzy; the head wobble already exists. Effort: medium (needs leg/arm nodes). Verify: offscreen captures at swing 0/0.5/1.

**M5. Fix the double nod and post-spring head reaction.** Move the head-pat nod into the companion pose (pre-spring) or drop the companion `nod` for head pats; remove the palette-level nod in `character.go:537-541`. Effort: small. Verify: count head oscillation peaks in a frame trace; hair follows the nod in a render.

**M6. Morph update cost.** `character.go:203-249,565-568`: maintain `current = base + Σ w·delta` and apply only the delta of changed weights; add a dirty flag so `recordCharacter` only uploads changed meshes. Effort: medium. Verify: frame-time before/after with `-verbose`, identical offscreen pixels.

**M7. Idle "alive" layer.** New small state machine in `companion.go`: glance, head nod, weight shift (hips translation), deep breath, shoulder shrug, on 10–25 s timers, suspended while speaking/transitioning. Effort: medium. Verify: deterministic seeded test + offscreen frames.

### Low impact / asset-limited

**L1. Walk loop seam ease.** `animation.go:217-231`: blend the first/last 2 frames of the wrap. Effort: tiny. Verify: seam metric test.

**L2. Wink and asymmetric blink.** Use `blinkLeft/blinkRight` on `tease`, `skeptical` or double-click; rename the current "blink" head-roll reaction. Effort: tiny.

**L3. Speaking mouth polish.** Start energy from the first envelope window instead of 0.72 (`lipsync.go:314`); interpolate between envelope windows; fade the mouth out over 100 ms on sentence end. Effort: small.

**L4. MToon rim/outline/matcap.** Shader `vrm.frag` and `characterMaterial`: rim is already parsed; outline needs a second pass; matcap is unparsed. This is rendering, not animation, and larger effort; it improves facial readability but not motion.

**L5. Sit pose.** Procedural fold is possible (H6); a real sit VRMA would be better but does not exist.

## 5. Honest limitations

- **Asset:** no `look*`, `blush`, `think`, jaw/brow/tongue/cheek presets; only 14 named expressions out of 57 unnamed face morph targets. Consonant closure and brow acting are not representable without guessing unnamed targets.
- **Asset:** no sit, jump, fall, land, carry or action VRMA. Only idle and five walk directions exist. Procedural posing is the only route.
- **Renderer:** no matcap, rim, emission or outline; no `KHR_texture_transform`; one sampler for all textures; single 256-joint palette. These cap how "alive" the shading looks, not the animation itself.
- **No audio clock** reaches the renderer, so perfect lip-sync alignment is not provable from this side.
- Eye gaze via bones is fully possible; eye gaze via expressions is not. That distinction is the key one.
- Verification of "does it look right" still needs a human; the repo can only assert math, timing and deterministic state.

## 6. Bottom line

The pipeline is technically solid (correct slerp, spec-correct morph summing, measured lip envelope, real spring physics, loop-clean idle). What is missing is the layer that makes a character feel present: **eyes that look, eyelids that blink like a person, a head that settles with weight, and an emotion that moves instead of parking**. The browser overlay already implements most of that logic; the native port regressed it to fixed blink and no gaze. H1–H4 are small, testable changes with the largest perceptual payoff, and all of them are achievable with the current `mai.vrm` because the eye bones, 14 presets and spring chains are already there.
