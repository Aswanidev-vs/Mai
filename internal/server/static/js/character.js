import * as THREE from 'three';
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js';
import { VRMLoaderPlugin, VRMUtils } from '@pixiv/three-vrm';
import { VRMAnimationLoaderPlugin, createVRMAnimationClip } from '@pixiv/three-vrm-animation';

const CAMERA_FOV = 30;
const BLINK_CLOSE_DURATION = 0.08;  // 80ms closing (slightly slower for natural feel)
const BLINK_OPEN_MIN = 0.12;         // 120ms minimum opening (faster opening)
const BLINK_OPEN_MAX = 0.25;         // 250ms maximum opening
const BLINK_DELAY_MIN = 2.5;         // 2.5s minimum between blinks (more frequent)
const BLINK_DELAY_MAX = 6.0;         // 6s maximum between blinks
const DOUBLE_BLINK_CHANCE = 0.18;    // Slightly less frequent double blinks
const BLINK_SKIP_THRESHOLD = 0.15;
const PARTIAL_BLINK_CHANCE = 0.25;    // 25% chance of partial blink (more natural)
// Advanced lip sync constants (from Airi)
// Mouth openness comes from the PCM RMS envelope (attack ~30 ms so the lips
// open with the sound, release ~120 ms so they don't flutter between
// syllables); the viseme schedule only chooses WHICH vowel shape is shown.
const LIP_ENVELOPE_ATTACK_MS = 30;
const LIP_ENVELOPE_RELEASE_MS = 120;
const LIP_CAP = 0.7;
const LIP_SILENCE_VOL = 0.04;
const LIP_IDLE_MS = 160;
const LIP_RELEASE_DURATION_MS = 200; // Smooth crossfade when speech ends (Airi: RELEASE_DURATION_MS)
// Emotion decay-to-neutral timing lives in EMOTION_MAP holdSec (utils.js),
// advanced by frame dt in _updateExpressions — no wall-clock reset timer.

// Spring-damper head physics, critically damped (ζ = 1): the head follows
// the eyes as fast as possible without overshoot/oscillation. Eyes lead via
// the fast fixation target in _updateGaze; the head lags ~0.5 s behind.
const HEAD_SPRING_STIFFNESS = 55;
const HEAD_SPRING_MASS = 1;
const HEAD_SPRING_DAMPING = 2 * Math.sqrt(HEAD_SPRING_STIFFNESS * HEAD_SPRING_MASS);
const HEAD_SNAP_THRESHOLD = 0.002;  // Snap to target when close enough

// ── Gaze Avoidance (Embarrassment/Uncertainty) ──
const GAZE_AVOID_DURATION = 1.5;      // How long she looks away (seconds)
const GAZE_AVOID_COOLDOWN = 8.0;      // Min time between avoidance episodes
const GAZE_AVOID_CHANCE = 1.0;        // 100% trigger when uncertainty detected
const GAZE_AVOID_SIDE_BIAS = 0.6;     // Tend to look down+side (not straight down)

// CPT-distributed eye saccade intervals (Airi: EYE_SACCADE_INT_STEP=400, EYE_SACCADE_INT_P)
const SACCADE_STEP = 400;
const SACCADE_CPT = [
    [0.075, 800],   // 7.5% chance → 800ms
    [0.110, 0],     // 11% → 1200ms
    [0.125, 0],     // 12.5% → 1600ms
    [0.140, 0],     // 14% → 2000ms
    [0.125, 0],     // 12.5% → 2400ms
    [0.050, 0],     // 5% → 2800ms
    [0.040, 0],     // 4% → 3200ms
    [0.030, 0],     // 3% → 3600ms
    [0.020, 0],     // 2% → 4000ms
    [1.000, 0],     // rest → 4400ms
];
// Build cumulative probability table
for (let i = 1; i < SACCADE_CPT.length; i++) {
    SACCADE_CPT[i][0] += SACCADE_CPT[i - 1][0];
    SACCADE_CPT[i][1] = SACCADE_CPT[i - 1][1] + SACCADE_STEP;
}

// "Alive" tuning (Airi-inspired)
const REST_IDLE_SECONDS = 25;       // time before she slips into a calmer "rest" state
const WANDER_CHANCE = 0.30;         // chance a gaze shift is a longer "look around the room"
const IDLE_BEHAVIOR_MIN = 15;       // seconds between occasional idle behaviors
const IDLE_BEHAVIOR_MAX = 40;
const BREATH_BASE_RATE = 0.75;      // Base breathing rate (slower = more relaxed)
const BREATH_VARIANCE = 0.15;       // Random variance in breathing
const SPONTANEOUS_SMILE_CHANCE = 0.15; // 15% chance to smile during idle check

// ── Procedural idle layer (additive, applied after the mixer each frame) ──
// Small rotation offsets multiplied onto the normalized bone quaternions the
// clip produced, so VRMA/motion3 poses still read. Bones the mixer does not
// drive (arms/shoulders/hands — their VRMA tracks are stripped at load) are
// first restored to the base quaternion captured from those stripped tracks.
// Amplitudes are radians / metres and stay deliberately tiny: this is the
// difference between "standing still" and "standing".
const IDLE_LOCOMOTION_SCALE = 0.15; // procedural amplitude while dancing / a motion3 clip plays
const IDLE_REST_SCALE = 0.75;       // calmer, but not frozen, in rest mode
// Breathing: ~12–16 breaths/min, irregular rate + amplitude, occasional pause.
const BREATH_RATE_MIN_BPM = 12;
const BREATH_RATE_MAX_BPM = 16;
const BREATH_SPINE_PITCH_MAX = 0.018;   // spine pitch at full inhale
const BREATH_CHEST_PITCH_MAX = 0.013;   // chest pitch (adds to spine)
const BREATH_SHOULDER_RISE_MAX = 0.009; // clavicle lift on inhale
const BREATH_PAUSE_CHANCE = 0.08;       // per breath cycle: hold still one cycle
const BREATH_PAUSE_AMP = 0.12;          // amplitude multiplier during a pause cycle
const BREATH_AMP_MOD_MIN = 0.45;        // slow noise modulation of depth
const BREATH_AMP_MOD_MAX = 1.25;
// Weight shift: hips translate ±1–2 cm every 8–15 s, spine counter-rotates.
const WEIGHT_SHIFT_X_MAX = 0.016;
const WEIGHT_SHIFT_MIN_S = 8;
const WEIGHT_SHIFT_MAX_S = 15;
const WEIGHT_HIPS_YAW_MAX = 0.016;
const WEIGHT_HIPS_ROLL_MAX = 0.008;
const WEIGHT_SPINE_COUNTER_YAW_MAX = 0.012;
const WEIGHT_CHEST_YAW_MAX = 0.006;
const WEIGHT_DAMP_LAMBDA = 0.4;         // slow (seconds) shift, never a step
// Arm life: relaxation + per-arm lagged sway read from the current pose.
const ARM_RELAX_PITCH = 0.05;           // gentle forward settle of the upper arm
const ARM_RELAX_DROP_Z = 0.045;         // slight inward drop (mirrored per side)
const ARM_SWAY_PITCH_MAX = 0.032;
const ARM_SWAY_ROLL_MAX = 0.024;
const FOREARM_SWAY_MAX = 0.02;          // secondary, follows the upper arm lagged
const HAND_SWAY_MAX = 0.012;
const SHOULDER_SWAY_MAX = 0.006;
// Palm orientation, elbow bend and finger curl, measured from the model's
// own rest geometry at load (_measureHands): palms turn from forward-facing
// to facing the thighs, elbows keep a relaxed bend, fingers curl slightly.
// Without these the hands read as stiff mannequin paddles.
const PALM_TWIST_FRAC = 0.85;           // fraction of measured palm-inward angle applied
const PALM_TWIST_MAX = 2.2;             // rad cap on palm twist (base-pose palm often faces up-forward diagonal)
const ELBOW_BEND_L = 0.20;              // relaxed elbow bend, left
const ELBOW_BEND_R = 0.27;              // right bends a touch more (breaks mirror symmetry)
const FINGER_CURL_PROX = 0.17;
const FINGER_CURL_MID = 0.21;
const FINGER_CURL_DIST = 0.17;
const THUMB_CURL = 0.13;
// Arm sway springs: lightly damped so the forearm lags the upper arm.
const ARM_SPRING_STIFFNESS = 9;
const ARM_SPRING_DAMPING = 2 * Math.sqrt(ARM_SPRING_STIFFNESS); // near-critical
const FOREARM_SPRING_STIFFNESS = 6;
const FOREARM_SPRING_DAMPING = 2 * Math.sqrt(FOREARM_SPRING_STIFFNESS);
// Posture events through the existing idleBehavior timer
// (IDLE_BEHAVIOR_MIN/MAX above now span 15–40 s; each event eases over 1–2 s).
const POSTURE_SHOULDER_ROLL_MAX = 0.03; // shoulder z during a roll event
const POSTURE_STRETCH_PITCH_MAX = 0.02; // spine/chest lengthening (pitch up)
const POSTURE_HEAD_TILT_MAX = 0.055;    // head roll during a tilt event
// Head gaze: eyes lead (fast fixation), head follows critically damped.
const HEAD_GAZE_YAW_GAIN = 0.22;        // fixation x offset (m) → head yaw (rad)
const HEAD_GAZE_PITCH_GAIN = 0.16;
const HEAD_GAZE_YAW_MAX = 0.2;
const HEAD_GAZE_PITCH_MAX = 0.12;
const GAZE_AVERT_CHANCE = 0.85;         // chance an expired aversion timer fires on the next saccade
const GAZE_AVERT_MIN_S = 6;             // min seconds between aversions
const GAZE_AVERT_MAX_S = 14;

// EMOTION_MAP / ACTION_DEFS and their pure helpers (resolveEmotionName,
// buildEmotionTargets, spinAngleAt, locomotionPoseAt, cooldowns, …) live in
// utils.js (loaded before this module) so they are unit-testable without
// three.js. They only ever name presets mai.vrm actually has
// (happy/angry/sad/relaxed/surprised/aa/ih/ou/ee/oh/blink*/neutral);
// everything else (shy gaze, think look-up, shock recoil) is bones.

const VOWEL_MAP = { A: 'aa', E: 'ee', I: 'ih', O: 'oh', U: 'ou' };

const clamp = (val, min, max) => Math.min(Math.max(val, min), max);
const lerp = (a, b, t) => a + (b - a) * t;

// Crypto-secure random for Codacy compliance. Falls back to Math.random if crypto unavailable.
const secureRand = () => {
    const a = new Uint32Array(1);
    try { crypto.getRandomValues(a); return a[0] / 0x100000000; }
    catch (e) { return 0.5; }
};

// Reused every frame: allocating Raycaster/Plane/Vector3 inside _updateGaze
// shows up as periodic GC hitches even when the mean frame time looks fine.
const _gazePointer = new THREE.Vector2();
const _gazeRaycaster = new THREE.Raycaster();
const _gazePlane = new THREE.Plane(new THREE.Vector3(0, 0, -1), 0);
const _gazeHit = new THREE.Vector3();

// Reused by the procedural idle layer every frame — no per-frame allocation.
const _idleEuler = new THREE.Euler();
const _idleQuat = new THREE.Quaternion();

// Frame budget: cap both the pixel ratio and total drawing-buffer pixels. A 4K
// panel at DPR 2 is 33 megapixels and no avatar needs that.
const QUALITY_LEVELS = {
    low: { dpr: 1, maxPixels: 1200000 },
    medium: { dpr: 1.5, maxPixels: 2500000 },
    high: { dpr: 2, maxPixels: 4000000 },
};

class CharacterRenderer {
    constructor(containerId) {
        this.container = document.getElementById(containerId);
        this.vrm = null;
        this.vrmGroup = null;
        this.scene = null;
        this.camera = null;
        this.renderer = null;
        this.clock = new THREE.Clock();
        this.loaded = false;
        this.mixer = null;
        this._wasHidden = false;
        this.quality = (typeof localStorage !== 'undefined' && localStorage.getItem('mai-quality')) || 'medium';
        if (!QUALITY_LEVELS[this.quality]) this.quality = 'medium';
        this.reducedMotion = typeof matchMedia === 'function'
            && matchMedia('(prefers-reduced-motion: reduce)').matches;
        this.frameSamples = [];
        this._lastPerfAt = 0;
        this.debugHud = null;
        this.debugHudVisible = false;
        window.addEventListener('keydown', (e) => {
            if (e.key === 'F3') {
                e.preventDefault();
                this.debugHudVisible = !this.debugHudVisible;
            }
        });

        // Motion3 clips are fetched on first use, not before the first render.
        this.motionClips = new Array(MOTION_FILES.length).fill(null);
        this._motionLoading = new Map();

        // Base positions and rotations for drift-free offsets
        this.hipsBaseX = null;
        this.hipsBaseY = null;
        this.hipsBaseZ = null;

        // Lip sync
        this.smoothedVowels = { aa: 0, ee: 0, ih: 0, oh: 0, ou: 0 };
        this.analyser = null;
        this.audioPlayer = null;
        this.timeData = null;
        this.speaking = false;

        // Dance mode (procedural bone animation on the VRM humanoid)
        this.dancing = false;
        this.danceTime = 0;
        this.danceDuration = 8;
        this.danceHipsBaseY = null;

        // Viseme schedule (word-accurate lip sync)
        this.visemeSchedule = null;
        this.visemeDuration = 0;
        this.prosody = null;

        // Blink state (initialized lazily in _updateBlink)
        this._blinkState = null;

        // Gaze / "alive" gaze controller
        this.fixationTarget = new THREE.Vector3(0, 1.3, 0);
        this.defaultLookAt = new THREE.Vector3(0, 1.3, 0);
        this.eyeHeight = 1.3;
        this.gazePoint = new THREE.Vector3(0, 1.3, 0);   // current gaze destination
        this.nextGazeShift = this._cptSaccadeInterval();   // CPT-distributed intervals
        this.gazeTimer = 0;
        this.gazeWander = 0;                               // 0..1 how far she's looking away

        // Spring-damper head physics (Airi-style)
        this.headSpring = {
            targetPitch: 0, targetYaw: 0, targetRoll: 0,
            velPitch: 0, velYaw: 0, velRoll: 0,
            posPitch: 0, posYaw: 0, posRoll: 0,
        };

        // Lip sync release state (smooth crossfade when speech ends)
        this.lipSyncRelease = { remainingMs: 0, lastForcedValue: 0 };

        // Mouse tracking for eye/head follow
        this.mouseX = 0;
        this.mouseY = 0;
        this._onMouseMove = (e) => {
            // Three.js expects normalized coordinates relative to its own
            // viewport. The character canvas starts below the app header, so
            // using window dimensions here shifts the gaze vertically.
            const rect = this.renderer?.domElement?.getBoundingClientRect();
            if (rect && rect.width > 0 && rect.height > 0) {
                this.mouseX = ((e.clientX - rect.left) / rect.width) * 2 - 1;
                this.mouseY = -((e.clientY - rect.top) / rect.height) * 2 + 1;
            } else {
                this.mouseX = (e.clientX / window.innerWidth) * 2 - 1;
                this.mouseY = -(e.clientY / window.innerHeight) * 2 + 1;
            }
            this.userPresent = true;
            this.lastInteraction = performance.now();
        };
        window.addEventListener('mousemove', this._onMouseMove);

        // Expression
        this.currentExpressionValues = new Map();
        this.targetExpressionValues = new Map();
        this.isTransitioning = false;
        this.transitionProgress = 0;
        this.currentEmotion = null;
        // Frame-driven emotion state (replaces the old setTimeout decay):
        // targets blend in, hold, then decay back to neutral in _updateExpressions.
        this._emotionTargets = new Map();
        this._emotionStarts = new Map();
        this._emotionTouched = new Set();
        this._emotionIntensity = 0.5;
        this._emotionAge = 0;
        this._emotionHoldSec = 4;
        this._emotionDecaying = false;
        this._emotionWeight = 0;       // posture/gaze weight, damped 0..1
        this._emotionPosture = null;
        this._emotionLean = 0;
        this._emotionGaze = null;
        this._availableExpressions = null; // Set built at model load
        this._pendingEmotion = null;       // setEmotion called before load

        // ── Physical actions (companion.action / emotion micro-actions) ──
        this._actionTime = 0;              // injected clock, advanced by dt
        this._actionCooldowns = createActionCooldowns();
        this._currentAction = null;        // one at a time, never overlapping
        this._idleAction = null;           // the looping idle mixer action
        this._actionDrivenNodes = new Set(); // node names the active clip drives
        this._vrmaLoader = null;
        this._vrmaClipCache = new Map();   // url+flags -> Promise<clip|null>
        this._rootBase = null;             // {x,y,z,rx,ry,rz} of vrmGroup
        this._armSettle = null;            // {from:{bone:quat}, t, dur}
        this._locoPose = { leftLegPitch: 0, rightLegPitch: 0, leftKneePitch: 0, rightKneePitch: 0, leftFootPitch: 0, rightFootPitch: 0, leftArmPitch: 0, rightArmPitch: 0, bob: 0 };
        this._gazeBiased = new THREE.Vector3();
        this.agentStatus = 'idle';   // idle | thinking | speaking | listening
        this.phase = 'idle';          // backend-driven turn phase

        // Enhanced micro-expressions (Airi-style)
        this.microExpressionTimer = 0;
        this.nextMicroExpression = 2 + secureRand() * 4; // More frequent (2-6s)
        this.microExpressionTargets = {};
        this.microExpressionCurrent = {};
        this.microExpressionActive = false;
        this.microExpressionDuration = 0;
        this.microExpressionProgress = 0;

        // Spontaneous smiling system
        this.spontaneousSmileTimer = 0;
        this.nextSmileTime = 8 + secureRand() * 12; // 8-20 seconds between potential smiles
        this.spontaneousSmileActive = false;
        this.spontaneousSmileDuration = 0;
        this.spontaneousSmileProgress = 0;
        this.spontaneousSmileIntensity = 0;

        // Posture / life state
        this.breathScale = 1;          // multiplied into breathing amplitude
        this.restMode = false;
        this.lastInteraction = performance.now();
        this.userTyping = false;
        this.userPresent = false;
        this.userSpeaking = false;
        this.postureHead = { pitch: 0, yaw: 0, roll: 0 };  // smoothed emotion/life offsets
        this.idleBehaviorTimer = this._rand(IDLE_BEHAVIOR_MIN, IDLE_BEHAVIOR_MAX);
        this.idleBehavior = null;      // { type, t, dur }
        this.idleBehaviorT = 0;
        this._pendingWeightKick = false; // set by the weightShift idle behavior

        // Procedural idle state (advanced by dt in _updateIdle, never by
        // absolute elapsed-time formulas, so pauses/hidden tabs can't jump).
        this._idleBones = null;        // cached normalized nodes, built once
        this._idleDriven = null;       // Set of node names the mixer drives
        this._idleBaseQuats = null;    // base quats for non-driven bones
        this._hipsBasePos = null;      // captured hips position (non-driven)
        this._breathPhase = secureRand() * Math.PI * 2;
        this._breathCycle = 0;
        this._breathPauseLeft = 0;     // cycles (fractional) of breath pause left
        this._weightX = 0;
        this._weightTargetX = 0;
        this._weightTimer = this._rand(WEIGHT_SHIFT_MIN_S, WEIGHT_SHIFT_MAX_S);
        this._noiseT = secureRand() * 100; // own clock for proceduralNoise seeds
        this._armSpringL = { pitch: { pos: 0, vel: 0 }, roll: { pos: 0, vel: 0 } };
        this._armSpringR = { pitch: { pos: 0, vel: 0 }, roll: { pos: 0, vel: 0 } };
        this._foreSpringL = { pitch: { pos: 0, vel: 0 }, roll: { pos: 0, vel: 0 } };
        this._foreSpringR = { pitch: { pos: 0, vel: 0 }, roll: { pos: 0, vel: 0 } };
        this._gazeAvertTimer = this._rand(GAZE_AVERT_MIN_S, GAZE_AVERT_MAX_S);
        // Last vowel weights actually written, for a per-vowel release fade.
        this._lipWeights = { aa: 0, ee: 0, ih: 0, oh: 0, ou: 0 };
        this._lipEnv = 0;
        this._lipSilentSec = 0;
        this._springScratch = { pos: 0, vel: 0 };

        // Enhanced user responsiveness
        this.lastUserInteractionTime = performance.now();

        // Camera control system
        this.cameraDistance = 1.0; // Multiplier for base distance
        this.cameraOffsetX = 0;
        this.cameraOffsetY = 0;
        this.cameraOffsetZ = 0;
        this.baseCameraPosition = new THREE.Vector3();
        this.baseLookAt = new THREE.Vector3();

        // ── Gaze Avoidance State (Embarrassment/Uncertainty) ──
        this.gazeAvoidActive = false;
        this.gazeAvoidTimer = 0;
        this.gazeAvoidDuration = 0;
        this.gazeAvoidCooldown = 0;
        this.gazeAvoidTarget = new THREE.Vector3();

        // ── Cloth/Ribbon Physics State ──
        this.clothBones = [];           // Array of { boneName, restPos, restRot, velocity, type }
        this.clothWindTime = 0;
        this.clothGustTimer = 0;
        this.clothGustActive = false;
        this.clothGustDirection = new THREE.Vector3();

        this._init();
        this._loadModel();
        this._animate();
    }

    _rand(a, b) { return a + secureRand() * (b - a); }

    // CPT-distributed saccade interval (Airi: randomSaccadeInterval)
    // Probability-weighted: short intervals more likely than long ones
    _cptSaccadeInterval() {
        const r = secureRand();
        for (let i = 0; i < SACCADE_CPT.length; i++) {
            if (r <= SACCADE_CPT[i][0]) {
                return (SACCADE_CPT[i][1] + secureRand() * SACCADE_STEP) / 1000; // Convert ms→s
            }
        }
        return (SACCADE_CPT[SACCADE_CPT.length - 1][1] + secureRand() * SACCADE_STEP) / 1000;
    }

    // Spring-damper physics update (semi-implicit Euler). Returns a reused
    // scratch object — callers must read pos/vel before the next call, which
    // _updateHeadSpring does. No per-frame allocation.
    _springDamper(current, target, velocity, dt) {
        const s = this._springScratch || (this._springScratch = { pos: 0, vel: 0 });
        s.pos = current;
        s.vel = velocity;
        springStep(s, target, dt, HEAD_SPRING_STIFFNESS, HEAD_SPRING_DAMPING, HEAD_SPRING_MASS);
        // Snap to target when close enough
        if (Math.abs(target - s.pos) < HEAD_SNAP_THRESHOLD && Math.abs(s.vel) < HEAD_SNAP_THRESHOLD) {
            s.pos = target;
            s.vel = 0;
        }
        return s;
    }

    // Smoothstep: 3t² - 2t³ (Airi lip sync release)
    _smoothstep(t) { return t * t * (3 - 2 * t); }

    async _init() {
        // ── Rendering backend ──
        // WebGPU is deliberately not used here: 'three' resolves to the WebGL build
        // (see the importmap in index.html), so THREE.WebGPURenderer is undefined and
        // the previous WebGPU attempt always threw. MToonMaterial is also a WebGL
        // ShaderMaterial — under WebGPU it would need MToonNodeMaterial from
        // '@pixiv/three-vrm/nodes' plus the 'three/webgpu' build.
        this.renderBackend = 'webgl';
        this.renderer = new THREE.WebGLRenderer({
            antialias: true,          // MSAA — without it every silhouette is a hard jaggied edge
            alpha: true,
            powerPreference: 'high-performance',
        });
        console.log('[VRM] Using WebGL renderer');

        this._applyQuality();
        this.renderer.setClearColor(0x000000, 0); // Transparent — PixiJS handles background
        this.renderer.outputColorSpace = THREE.SRGBColorSpace;
        this.renderer.toneMapping = THREE.LinearToneMapping;
        this.renderer.toneMappingExposure = 0.88;
        this.renderer.shadowMap.enabled = false;
        this.container.appendChild(this.renderer.domElement);
        
        // Setup camera controls after renderer is created
        this._setupCameraControls();

        // Three.js scene + camera (transparent background)
        this.scene = new THREE.Scene();
        this.camera = new THREE.PerspectiveCamera(CAMERA_FOV, 1, 0.01, 100);

        // Three-point rig. MToon needs a directional key to produce form: with only
        // ambient light the limbs and hair collapse into flat, faceted silhouettes.
        this.ambientLight = new THREE.AmbientLight(0xffe8d4, 0.30);
        this.scene.add(this.ambientLight);
        const keyLight = new THREE.DirectionalLight(0xffedda, 0.85);
        keyLight.position.set(1.1, 1.6, 1.4);
        this.keyLight = keyLight;
        this.scene.add(keyLight);
        const fillLight = new THREE.DirectionalLight(0xd6dff0, 0.22);
        fillLight.position.set(-1.2, 0.6, 0.9);
        this.scene.add(fillLight);
        const rimLight = new THREE.DirectionalLight(0xfff2e0, 0.25);
        rimLight.position.set(-0.6, 1.0, -1.6);
        this.scene.add(rimLight);

        // ── PixiJS 2D Background Layer ──
        this._initPixiBackground();

        this._resize();
        window.addEventListener('resize', () => this._resize());
        if (window.ResizeObserver && this.container) {
            new ResizeObserver(() => this._resize()).observe(this.container);
        }
        requestAnimationFrame(() => this._resize());
    }

    // ── PixiJS Cozy Background ──
    _initPixiBackground() {
        if (typeof PIXI === 'undefined') {
            console.warn('[VRM] PixiJS not loaded, using CSS background fallback');
            this.container.style.background = 'linear-gradient(180deg, #f5e6d3 0%, #e8d5c0 40%, #d4c4a8 100%)';
            return;
        }

        this.pixiApp = new PIXI.Application({
            resizeTo: this.container,
            backgroundAlpha: 0,
            antialias: true,
            resolution: Math.min(window.devicePixelRatio, 2),
            autoDensity: true,
        });
        // Insert PixiJS canvas behind the Three.js canvas
        this.container.insertBefore(this.pixiApp.view, this.container.firstChild);
        this.pixiApp.view.style.position = 'absolute';
        this.pixiApp.view.style.top = '0';
        this.pixiApp.view.style.left = '0';
        this.pixiApp.view.style.zIndex = '0';

        this._buildPixiScene();

        if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;

        this._parallax = { x: 0, y: 0 };
        this.container.addEventListener('pointermove', (e) => {
            const rect = this.container.getBoundingClientRect();
            this._parallax.x = ((e.clientX - rect.left) / rect.width - 0.5) * 2;
            this._parallax.y = ((e.clientY - rect.top) / rect.height - 0.5) * 2;
        });
        this.container.addEventListener('pointerleave', () => {
            this._parallax.x = 0;
            this._parallax.y = 0;
        });
        this.pixiApp.ticker.add(() => this._tickPixiBackground(performance.now() / 1000));
    }

    // Rebuilds the room scene for the current panel size (init + resize).
    _buildPixiScene() {
        const w = this.container.clientWidth;
        const h = this.container.clientHeight;
        if (!this.pixiApp || w === 0 || h === 0) return;

        if (this._pixiScene) {
            this._pixiScene.destroy({ children: true, texture: true, baseTexture: true });
        }
        this._pixiSceneW = w;
        this._pixiSceneH = h;
        this._pixiScene = new PIXI.Container();
        this.pixiApp.stage.addChild(this._pixiScene);

        const back = new PIXI.Container();
        const mid = new PIXI.Container();
        const front = new PIXI.Container();
        this._bgLayers = [back, mid, front];

        const tex = (canvas) => PIXI.Texture.from(canvas);
        const radialTex = (size, inner, outer) => {
            const c = document.createElement('canvas');
            c.width = size;
            c.height = size;
            const ctx = c.getContext('2d');
            const g = ctx.createRadialGradient(size / 2, size / 2, 0, size / 2, size / 2, size / 2);
            g.addColorStop(0, inner);
            g.addColorStop(1, outer);
            ctx.fillStyle = g;
            ctx.fillRect(0, 0, size, size);
            return tex(c);
        };

        // ── Back: wall, floor, window, sunlight ──
        const wallCanvas = document.createElement('canvas');
        wallCanvas.width = 1;
        wallCanvas.height = 512;
        const wallCtx = wallCanvas.getContext('2d');
        const wallGrad = wallCtx.createLinearGradient(0, 0, 0, 512);
        wallGrad.addColorStop(0, '#f5e6d8');
        wallGrad.addColorStop(0.35, '#ecd5c0');
        wallGrad.addColorStop(0.7, '#e0c4a8');
        wallGrad.addColorStop(1, '#d4b494');
        wallCtx.fillStyle = wallGrad;
        wallCtx.fillRect(0, 0, 1, 512);
        const wall = new PIXI.Sprite(tex(wallCanvas));
        wall.position.set(-16, -16);
        wall.width = w + 32;
        wall.height = h + 32;
        back.addChild(wall);

        const bloom = new PIXI.Sprite(radialTex(256, 'rgba(255,238,214,0.5)', 'rgba(255,238,214,0)'));
        bloom.anchor.set(0.5);
        bloom.position.set(w * 0.5, h * 0.5);
        bloom.width = w * 0.95;
        bloom.height = h * 0.75;
        back.addChild(bloom);

        const floorCanvas = document.createElement('canvas');
        floorCanvas.width = 1;
        floorCanvas.height = 64;
        const floorCtx = floorCanvas.getContext('2d');
        const floorGrad = floorCtx.createLinearGradient(0, 0, 0, 64);
        floorGrad.addColorStop(0, 'rgba(196,158,118,0)');
        floorGrad.addColorStop(1, 'rgba(168,128,90,0.65)');
        floorCtx.fillStyle = floorGrad;
        floorCtx.fillRect(0, 0, 1, 64);
        const floor = new PIXI.Sprite(tex(floorCanvas));
        floor.position.set(0, h * 0.74);
        floor.width = w;
        floor.height = h * 0.26;
        back.addChild(floor);

        // The chat panel is a fixed-width glass overlay on the container's
        // right edge, so compose the room inside the zone that stays visible.
        const chatRect = document.querySelector('.chat-panel')?.getBoundingClientRect();
        const contRect = this.container.getBoundingClientRect();
        const visibleW = chatRect
            ? Math.max(w * 0.3, Math.min(w, chatRect.left - contRect.left))
            : w;

        // ── Window (right side of the visible zone, behind the character) ──
        const winW = Math.min(w * 0.19, visibleW * 0.28);
        const winH = h * 0.44;
        const winX = visibleW - winW - visibleW * 0.05;
        const winY = h * 0.16;
        const frame = new PIXI.Graphics();
        frame.beginFill(0x8b7355);
        frame.drawRect(winX - 7, winY - 7, winW + 14, winH + 14);
        frame.endFill();
        back.addChild(frame);

        // Glow sits under the pane so it blooms onto the wall without
        // washing out the sky itself
        this._bgGlow = new PIXI.Sprite(radialTex(128, 'rgba(255,180,120,0.4)', 'rgba(255,180,120,0)'));
        this._bgGlow.anchor.set(0.5);
        this._bgGlow.position.set(winX + winW / 2, winY + winH / 2);
        this._bgGlow.width = winW * 1.9;
        this._bgGlow.height = winH * 1.5;
        back.addChild(this._bgGlow);

        const skyCanvas = document.createElement('canvas');
        skyCanvas.width = 128;
        skyCanvas.height = 192;
        const skyCtx = skyCanvas.getContext('2d');
        const skyGrad = skyCtx.createLinearGradient(0, 0, 0, 192);
        skyGrad.addColorStop(0, '#5c4a72');
        skyGrad.addColorStop(0.45, '#d4845a');
        skyGrad.addColorStop(0.75, '#e8a87c');
        skyGrad.addColorStop(1, '#f4d4a8');
        skyCtx.fillStyle = skyGrad;
        skyCtx.fillRect(0, 0, 128, 192);
        const sky = new PIXI.Sprite(tex(skyCanvas));
        sky.position.set(winX, winY);
        sky.width = winW;
        sky.height = winH;
        back.addChild(sky);

        const paneMask = new PIXI.Graphics();
        paneMask.beginFill(0xffffff);
        paneMask.drawRect(winX, winY, winW, winH);
        paneMask.endFill();
        back.addChild(paneMask);

        const cloudCanvas = document.createElement('canvas');
        cloudCanvas.width = 100;
        cloudCanvas.height = 50;
        const cloudCtx = cloudCanvas.getContext('2d');
        cloudCtx.fillStyle = 'rgba(255,255,255,0.92)';
        cloudCtx.beginPath();
        cloudCtx.arc(30, 30, 16, 0, Math.PI * 2);
        cloudCtx.arc(52, 24, 20, 0, Math.PI * 2);
        cloudCtx.arc(74, 32, 14, 0, Math.PI * 2);
        cloudCtx.fill();
        cloudCtx.fillRect(16, 30, 72, 16);
        const cloudTex = tex(cloudCanvas);
        this._bgClouds = [];
        for (const [scale, yFrac, vx] of [[0.62, 0.2, 0.04], [0.4, 0.52, 0.025]]) {
            const cloud = new PIXI.Sprite(cloudTex);
            cloud.width = winW * scale;
            cloud.height = winH * 0.14;
            cloud.position.set(winX - cloud.width + Math.random() * winW, winY + winH * yFrac);
            cloud.alpha = 0.9;
            cloud._vx = vx;
            cloud._cloudLeft = winX - cloud.width;
            cloud._cloudRight = winX + winW;
            cloud.mask = paneMask;
            back.addChild(cloud);
            this._bgClouds.push(cloud);
        }

        const mullions = new PIXI.Graphics();
        mullions.lineStyle(Math.max(2, w * 0.0035), 0x8b7355, 1);
        mullions.moveTo(winX + winW / 2, winY);
        mullions.lineTo(winX + winW / 2, winY + winH);
        mullions.moveTo(winX, winY + winH * 0.52);
        mullions.lineTo(winX + winW, winY + winH * 0.52);
        back.addChild(mullions);

        const sill = new PIXI.Graphics();
        sill.beginFill(0x9c8464);
        sill.drawRect(winX - 10, winY + winH + 5, winW + 20, Math.max(5, h * 0.012));
        sill.endFill();
        back.addChild(sill);

        // Sun patch where the shaft lands on the floor (shaft geometry below)
        const fL = winX / w;
        const fR = (winX + winW) / w;
        const fT = (winY + winH * 0.85) / h;
        const fShift = 0.32;
        const patch = new PIXI.Sprite(radialTex(256, 'rgba(255,235,190,0.55)', 'rgba(255,235,190,0)'));
        patch.anchor.set(0.5);
        patch.position.set(((fL + fR) / 2 - fShift / 2) * w, h * 0.9);
        patch.width = w * 0.5;
        patch.height = h * 0.16;
        back.addChild(patch);

        // God-ray shaft from the window down to the floor
        const shaftCanvas = document.createElement('canvas');
        shaftCanvas.width = 256;
        shaftCanvas.height = 256;
        const sCtx = shaftCanvas.getContext('2d');
        sCtx.beginPath();
        sCtx.moveTo(fL * 256, fT * 256);
        sCtx.lineTo(fR * 256, fT * 256);
        sCtx.lineTo(Math.max(0, fR - fShift) * 256, 256);
        sCtx.lineTo(Math.max(0, fL - fShift) * 256, 256);
        sCtx.closePath();
        const shaftGrad = sCtx.createLinearGradient(0, fT * 256, 0, 256);
        shaftGrad.addColorStop(0, 'rgba(255,242,214,0.55)');
        shaftGrad.addColorStop(1, 'rgba(255,242,214,0)');
        sCtx.fillStyle = shaftGrad;
        sCtx.fill();
        this._bgShaft = new PIXI.Sprite(tex(shaftCanvas));
        this._bgShaft.width = w;
        this._bgShaft.height = h;
        this._bgShaft.alpha = 0.5;
        back.addChild(this._bgShaft);

        // ── Mid: furniture, rug, character contact shadow ──
        const rug = new PIXI.Graphics();
        rug.beginFill(0xc9a882, 0.5);
        rug.drawEllipse(w * 0.45, h * 0.92, w * 0.35, h * 0.06);
        rug.endFill();
        mid.addChild(rug);

        const shadow = new PIXI.Sprite(radialTex(256, 'rgba(60,40,24,0.4)', 'rgba(60,40,24,0)'));
        shadow.anchor.set(0.5);
        shadow.position.set(w * 0.5, h * 0.935);
        shadow.width = w * 0.5;
        shadow.height = h * 0.13;
        mid.addChild(shadow);

        const tableX = w * 0.1;
        const tableY = h * 0.7;
        const table = new PIXI.Graphics();
        table.beginFill(0x9c7a54);
        table.drawRect(tableX, tableY, w * 0.08, h * 0.12);
        table.endFill();
        table.beginFill(0x8b6940);
        table.drawRect(tableX - w * 0.01, tableY - h * 0.01, w * 0.1, h * 0.012);
        table.endFill();
        mid.addChild(table);

        const pot = new PIXI.Graphics();
        pot.beginFill(0xc4956a);
        pot.drawRect(tableX + w * 0.02, tableY - h * 0.04, w * 0.04, h * 0.035);
        pot.endFill();
        mid.addChild(pot);

        this._bgPlant = new PIXI.Container();
        const plantX = tableX + w * 0.04;
        const plantY = tableY - h * 0.04;
        this._bgPlant.pivot.set(plantX, plantY);
        this._bgPlant.position.set(plantX, plantY);
        const leaf = new PIXI.Graphics();
        leaf.beginFill(0x6b9b6b);
        for (let i = 0; i < 5; i++) {
            const angle = (i - 2) * 0.4;
            const lx = tableX + w * 0.04 + Math.sin(angle) * w * 0.025;
            const ly = tableY - h * 0.06 + Math.cos(angle) * -h * 0.04;
            leaf.drawEllipse(lx, ly, w * 0.008, h * 0.035);
        }
        leaf.endFill();
        this._bgPlant.addChild(leaf);
        mid.addChild(this._bgPlant);

        // ── Cozy bedroom: a soft bed on the left, the intimate half of the room ──
        const bedX = w * 0.02;
        const bedY = h * 0.78;
        const bedW = w * 0.22;
        const bedH = h * 0.12;
        const bed = new PIXI.Graphics();
        // bed frame / base
        bed.beginFill(0x7a5a3a);
        bed.drawRoundedRect(bedX, bedY, bedW, bedH, 6);
        bed.endFill();
        // mattress
        bed.beginFill(0xe8d8c4);
        bed.drawRoundedRect(bedX + 3, bedY + 2, bedW - 6, bedH * 0.7, 4);
        bed.endFill();
        // pillow
        bed.beginFill(0xf5ebe0);
        bed.drawRoundedRect(bedX + 6, bedY + 2, bedW * 0.32, bedH * 0.35, 6);
        bed.endFill();
        // blanket fold
        bed.beginFill(0xc9a882, 0.7);
        bed.drawRoundedRect(bedX + bedW * 0.35, bedY + 2, bedW * 0.6, bedH * 0.3, 4);
        bed.endFill();
        mid.addChild(bed);

        // ── Desk lamp: warm point light from the side ──
        const lampGlow = new PIXI.Sprite(radialTex(256, 'rgba(255,200,120,0.55)', 'rgba(255,200,120,0)'));
        lampGlow.anchor.set(0.5);
        lampGlow.position.set(w * 0.14, h * 0.55);
        lampGlow.width = w * 0.5;
        lampGlow.height = h * 0.7;
        back.addChild(lampGlow);

        // ── Fairy lights strung across the top ──
        this._bgFairy = [];
        const fairy = new PIXI.Graphics();
        for (let i = 0; i < 12; i++) {
            const fx = w * 0.05 + i * (w * 0.08);
            const fy = h * 0.12 + Math.sin(i * 0.7) * h * 0.03;
            fairy.beginFill(0xffe8b0, 0.9);
            fairy.drawCircle(fx, fy, 2.5);
            fairy.endFill();
            const dot = new PIXI.Graphics();
            dot.beginFill(0xffe8b0, 0.9);
            dot.drawCircle(0, 0, 2.5);
            dot.endFill();
            dot.position.set(fx, fy);
            dot._phase = Math.random() * Math.PI * 2;
            this._bgFairy.push(dot);
            back.addChild(dot);
        }
        // string
        const string = new PIXI.Graphics();
        string.lineStyle(1, 0xc9a882, 0.5);
        for (let i = 0; i < 12; i++) {
            const fx = w * 0.05 + i * (w * 0.08);
            const fy = h * 0.12 + Math.sin(i * 0.7) * h * 0.03;
            if (i === 0) string.moveTo(fx, fy); else string.lineTo(fx, fy);
        }
        back.addChild(string);

        // ── Front: dust motes drifting through the light ──
        this._bgDust = {
            topY: winY * 0.6,
            bottomY: h * 0.97,
            shaftTop: h * 0.55,
            cxTop: (fL + fR) / 2 * w,
            cxBottom: ((fL + fR) / 2 - fShift / 2) * w,
            spread: w * 0.34,
        };
        this.pixiParticles = [];
        for (let i = 0; i < 26; i++) {
            const p = new PIXI.Graphics();
            p.beginFill(0xffe8c8, 0.4);
            p.drawCircle(0, 0, 1 + Math.random() * 1.6);
            p.endFill();
            p._vx = (Math.random() - 0.5) * 0.06;
            p._vy = 0.02 + Math.random() * 0.05;
            front.addChild(p);
            this.pixiParticles.push(p);
            this._spawnDust(p, this._bgDust);
        }

        const vig = new PIXI.Sprite(radialTex(256, 'rgba(30,20,14,0)', 'rgba(30,20,14,0.5)'));
        vig.width = w;
        vig.height = h;

        this._pixiScene.addChild(back, mid, front, vig);
    }

    _spawnDust(p, d) {
        const y = d.topY + Math.random() * (d.bottomY - d.topY);
        const prog = clamp((y - d.shaftTop) / Math.max(1, d.bottomY - d.shaftTop), 0, 1);
        p.x = lerp(d.cxTop, d.cxBottom, prog) + (Math.random() - 0.5) * d.spread;
        p.y = y;
        p._life = Math.random() * 200;
    }

    _tickPixiBackground(t) {
        if (!this._bgLayers) return;

        // Parallax: foreground layers drift further than the wall
        const factors = [4, 9, 14];
        for (let i = 0; i < this._bgLayers.length; i++) {
            const layer = this._bgLayers[i];
            layer.x += (this._parallax.x * factors[i] - layer.x) * 0.06;
            layer.y += (this._parallax.y * factors[i] * 0.5 - layer.y) * 0.06;
        }

        this._bgPlant.rotation = Math.sin(t * 1.1) * 0.05;
        this._bgGlow.alpha = 0.85 + Math.sin(t * 0.6) * 0.15;
        if (this._bgShaft) this._bgShaft.alpha = 0.5 + Math.sin(t * 0.45) * 0.12;

        if (this._bgFairy) {
            for (const d of this._bgFairy) {
                d.alpha = 0.5 + 0.5 * (0.5 + 0.5 * Math.sin(t * 2 + d._phase));
            }
        }

        for (const c of this._bgClouds) {
            c.x += c._vx;
            if (c.x > c._cloudRight) c.x = c._cloudLeft;
        }

        const d = this._bgDust;
        for (const p of this.pixiParticles) {
            p._life++;
            p.x += p._vx + Math.sin(p._life * 0.03) * 0.05;
            p.y += p._vy;
            p.alpha = 0.12 + 0.38 * Math.abs(Math.sin(p._life * 0.025));
            if (p.y > d.bottomY || p.x < -4) this._spawnDust(p, d);
        }
    }

    _applyQuality() {
        if (!this.renderer) return;
        const level = QUALITY_LEVELS[this.quality] || QUALITY_LEVELS.medium;
        const w = Math.max(1, this.container.clientWidth);
        const h = Math.max(1, this.container.clientHeight);
        const pixelCap = Math.sqrt(level.maxPixels / (w * h));
        const dpr = Math.max(0.75, Math.min(window.devicePixelRatio || 1, level.dpr, pixelCap));
        this.renderer.setPixelRatio(dpr);
    }

    setQuality(level) {
        if (!QUALITY_LEVELS[level]) return;
        this.quality = level;
        try { localStorage.setItem('mai-quality', level); } catch (e) { /* private mode */ }
        this._applyQuality();
    }

    _resize() {
        const w = this.container.clientWidth;
        const h = this.container.clientHeight;
        if (w === 0 || h === 0) return;
        this._applyQuality();
        this.renderer.setSize(w, h);
        this.camera.aspect = w / h;
        this.camera.updateProjectionMatrix();
        // PixiJS resizes itself via resizeTo, but ensure canvas is behind Three.js
        if (this.pixiApp?.view) {
            this.pixiApp.view.style.zIndex = '0';
            this.renderer.domElement.style.position = 'relative';
            this.renderer.domElement.style.zIndex = '1';
        }
        // Room layout is drawn at fixed proportions, so rebuild it when the
        // panel size actually changes. Debounced: ResizeObserver fires on
        // every pixel while a window is being dragged.
        if (this.pixiApp && (w !== this._pixiSceneW || h !== this._pixiSceneH)) {
            this._pixiSceneW = w;
            this._pixiSceneH = h;
            clearTimeout(this._pixiRebuildTimer);
            this._pixiRebuildTimer = setTimeout(() => this._buildPixiScene(), 120);
        }
    }

    // ── Camera Control System (X,Y,Z axis control) ──
    _setupCameraControls() {
        // Scroll wheel for Z-axis zoom
        this.renderer.domElement.addEventListener('wheel', (e) => {
            e.preventDefault();
            const zoomSpeed = 0.001;
            this.cameraDistance = Math.max(0.5, Math.min(3.0, this.cameraDistance - e.deltaY * zoomSpeed));
            this._updateCameraPosition();
        }, { passive: false });

        // Mouse drag for X,Y axis camera movement
        let isDragging = false;
        let lastMouseX = 0;
        let lastMouseY = 0;

        this.renderer.domElement.addEventListener('mousedown', (e) => {
            if (e.button !== 0) return;
            e.preventDefault();
            isDragging = true;
            lastMouseX = e.clientX;
            lastMouseY = e.clientY;
        });

        window.addEventListener('mouseup', () => {
            isDragging = false;
        });

        window.addEventListener('mousemove', (e) => {
            if (!isDragging) return;
            const deltaX = e.clientX - lastMouseX;
            const deltaY = e.clientY - lastMouseY;

            // Convert CSS pixels to world units at the current camera depth.
            // A fixed world-unit speed makes the character drift relative to
            // the cursor whenever the viewport or zoom level changes.
            const rect = this.renderer.domElement.getBoundingClientRect();
            const distance = Math.abs(this.camera.position.z - this.baseLookAt.z);
            const fovRadians = THREE.MathUtils.degToRad(this.camera.fov);
            const worldUnitsPerPixel = rect.height > 0 && distance > 0
                ? (2 * distance * Math.tan(fovRadians / 2)) / rect.height
                : 0;

            this.cameraOffsetX -= deltaX * worldUnitsPerPixel;
            this.cameraOffsetY += deltaY * worldUnitsPerPixel;
            
            lastMouseX = e.clientX;
            lastMouseY = e.clientY;
            
            this._updateCameraPosition();
        });

        // Trackpad scroll for Z-axis (alternative to mouse wheel)
        this.renderer.domElement.addEventListener('touchstart', (e) => {
            if (e.touches.length === 2) {
                // Two-finger pinch for zoom
                this.lastTouchDistance = this._getTouchDistance(e.touches);
            }
        });

        this.renderer.domElement.addEventListener('touchmove', (e) => {
            if (e.touches.length === 2) {
                e.preventDefault();
                const currentDistance = this._getTouchDistance(e.touches);
                const delta = this.lastTouchDistance - currentDistance;
                const zoomSpeed = 0.005;
                this.cameraDistance = Math.max(0.5, Math.min(3.0, this.cameraDistance + delta * zoomSpeed));
                this.lastTouchDistance = currentDistance;
                this._updateCameraPosition();
            }
        }, { passive: false });
    }

    _getTouchDistance(touches) {
        const dx = touches[0].clientX - touches[1].clientX;
        const dy = touches[0].clientY - touches[1].clientY;
        return Math.sqrt(dx * dx + dy * dy);
    }

    _updateCameraPosition() {
        if (!this.baseCameraPosition.length()) return;
        
        // Apply distance multiplier to the camera-to-target distance, rather
        // than scaling the camera's absolute world Z coordinate.
        const baseDistance = this.baseCameraPosition.z - this.baseLookAt.z;
        const newZ = this.baseLookAt.z + baseDistance * this.cameraDistance + this.cameraOffsetZ;
        
        // Apply X,Y offsets
        const newX = this.baseCameraPosition.x + this.cameraOffsetX;
        const newY = this.baseCameraPosition.y + this.cameraOffsetY;
        
        this.camera.position.set(newX, newY, newZ);
        this.camera.lookAt(this.baseLookAt.x + this.cameraOffsetX, this.baseLookAt.y + this.cameraOffsetY, this.baseLookAt.z);
    }

    // ── Material & shading tuning ──
    // three-vrm replaces `mesh.material` with an ARRAY [surface, outline] for every
    // material that gets an MToon outline, so each material has to be visited
    // individually — touching `mesh.material` directly only mutates the array.
    //
    // VRoid's MToon parameters are deliberately left exactly as exported.
    // shadingToonyFactor ~0.95 and the full-strength matcap are what make the
    // cel-shaded anime look; softening them (0.55 / 0.15) turns the model into
    // plain Lambert and throws the VRoid sheen away. The faceting came from the
    // flat, ambient-only lighting and the missing MSAA, not from the material.
    _tuneMaterials(vrm) {
        const maxAnisotropy = this.renderer.capabilities.getMaxAnisotropy();
        vrm.scene.traverse((obj) => {
            obj.frustumCulled = false;
            if (!obj.isMesh || !obj.material) return;

            const materials = Array.isArray(obj.material) ? obj.material : [obj.material];
            for (const mat of materials) {
                // Keep textures crisp at grazing angles instead of a blurry, hard-edged surface
                if (mat.map) mat.map.anisotropy = Math.min(8, maxAnisotropy);

                if (!mat.isMToonMaterial) continue;

                // The MToon shader honours FLAT_SHADED (it switches to derivative
                // normals), so smooth shading must be asserted explicitly and the
                // material recompiled for the define to change.
                if (mat.flatShading) {
                    mat.flatShading = false;
                    mat.needsUpdate = true;
                }
            }
        });
    }

    // ── Cozy Background System ──
    _loadModel() {
        const loader = new GLTFLoader();
        loader.register((parser) => new VRMLoaderPlugin(parser));
        loader.register((parser) => new VRMAnimationLoaderPlugin(parser));

        // Only the model and idle animation block first render; motion3 clips
        // are fetched when a motion is actually requested.
        Promise.all([
            new Promise((resolve) => loader.load('/assets/mai.vrm', resolve)),
            new Promise((resolve) => loader.load('/assets/idle_loop.vrma', resolve)),
        ]).then(([vrmGltf, vrmaGltf]) => {
            const vrm = vrmGltf.userData.vrm;
            if (!vrm) { console.error('[VRM] No VRM data'); return; }

            VRMUtils.removeUnnecessaryVertices(vrm.scene);
            VRMUtils.combineSkeletons(vrm.scene);
            this._tuneMaterials(vrm);

            this.vrmGroup = new THREE.Group();
            this.vrmGroup.add(vrm.scene);
            // Removed rotation - let model face its default direction
            this.scene.add(this.vrmGroup);
            this._addContactShadow();

            vrm.springBoneManager?.reset();
            // Tune spring bones for realistic hair movement
            if (vrm.springBoneManager) {
                vrm.springBoneManager.colliderGroups.forEach(group => {
                    group.colliders.forEach(collider => {
                        if (collider.radius) collider.radius *= 0.9;
                    });
                });
                // Reduce stiffness on all spring bone joints for more fluid motion
                vrm.springBoneManager.joints.forEach(joint => {
                    if (joint.settings) {
                        joint.settings.stiffness *= 0.6;
                        joint.settings.dragForce *= 0.85;
                        joint.settings.gravityPower *= 1.3;
                    }
                });
            }
            this.vrmGroup.updateMatrixWorld(true);
            this.vrm = vrm;

            if (!this.vrm.lookAt.target) {
                this.vrm.lookAt.target = new THREE.Object3D();
            }
            this.scene.add(this.vrm.lookAt.target);

            this.currentMotion = null;
            this.motionTime = 0;
            this.motionPlaying = false;

            // Enumerate the presets this model actually has and build every
            // emotion combo from those only (mai.vrm: happy/angry/sad/
            // relaxed/surprised/aa/ih/ou/ee/oh/blink*/neutral — no blush,
            // think or lookUp exists to be written).
            this._availableExpressions = availableExpressionNames(vrm.expressionManager);
            if (this._availableExpressions.size === 0) {
                console.warn('[VRM] No expression presets enumerated; emotion targets will trust the map');
            } else {
                console.log('[VRM] Expressions available:', [...this._availableExpressions].join(', '));
            }
            this._rootBase = {
                x: this.vrmGroup.position.x, y: this.vrmGroup.position.y, z: this.vrmGroup.position.z,
                rx: this.vrmGroup.rotation.x, ry: this.vrmGroup.rotation.y, rz: this.vrmGroup.rotation.z,
            };
            if (this._pendingEmotion) {
                const pending = this._pendingEmotion;
                this._pendingEmotion = null;
                this._setEmotion(pending.emotion, pending.intensity);
            }

            try {
                const vrmaAnims = vrmaGltf?.userData?.vrmAnimations;
                if (vrmaAnims && vrmaAnims.length > 0) {
                    const clip = createVRMAnimationClip(vrmaAnims[0], vrm);

                    // Strip arm/hand/shoulder/finger tracks — we control those ourselves.
                    const armBones = [
                        'leftShoulder', 'rightShoulder',
                        'leftUpperArm', 'rightUpperArm',
                        'leftLowerArm', 'rightLowerArm',
                        'leftHand', 'rightHand',
                        'leftThumbMetacarpal', 'leftThumbProximal', 'leftThumbDistal',
                        'leftIndexProximal', 'leftIndexIntermediate', 'leftIndexDistal',
                        'leftMiddleProximal', 'leftMiddleIntermediate', 'leftMiddleDistal',
                        'leftRingProximal', 'leftRingIntermediate', 'leftRingDistal',
                        'leftLittleProximal', 'leftLittleIntermediate', 'leftLittleDistal',
                        'rightThumbMetacarpal', 'rightThumbProximal', 'rightThumbDistal',
                        'rightIndexProximal', 'rightIndexIntermediate', 'rightIndexDistal',
                        'rightMiddleProximal', 'rightMiddleIntermediate', 'rightMiddleDistal',
                        'rightRingProximal', 'rightRingIntermediate', 'rightRingDistal',
                        'rightLittleProximal', 'rightLittleIntermediate', 'rightLittleDistal',
                    ];
                    // Procedural-idle bookkeeping, read from the clip itself at
                    // runtime: which nodes the mixer drives every frame, and
                    // the base quaternion of each stripped bone (its first
                    // keyframe — the authored hanging-arm pose). The additive
                    // idle layer restores stripped bones to this base before
                    // adding its offsets, so it can neither drift nor impose
                    // a hardcoded pose on a differently-authored model.
                    this._idleBaseQuats = {};
                    for (const bone of armBones) {
                        const nodeName = vrm.humanoid.getNormalizedBoneNode(bone)?.name;
                        if (!nodeName) continue;
                        const track = clip.tracks.find(t => t.name === `${nodeName}.quaternion`);
                        if (track && track.values && track.values.length >= 4) {
                            this._idleBaseQuats[bone] = new THREE.Quaternion(
                                track.values[0], track.values[1], track.values[2], track.values[3]);
                        }
                    }

                    // Tracks target the normalized nodes (Normalized_J_Bip_L_Hand.quaternion),
                    // so match on those names — a humanoid bone name never appears in them.
                    const armTrackPrefixes = armBones
                        .map(bone => vrm.humanoid.getNormalizedBoneNode(bone)?.name)
                        .filter(Boolean)
                        .map(name => `${name}.`);
                    clip.tracks = clip.tracks.filter(track =>
                        !armTrackPrefixes.some(prefix => track.name.startsWith(prefix)));

                    // Built AFTER stripping so it names only what the mixer
                    // actually drives now; the procedural layer restores its
                    // captured base on everything else (the stripped arms).
                    this._idleDriven = new Set();
                    for (const track of clip.tracks) {
                        this._idleDriven.add(track.name.slice(0, track.name.lastIndexOf('.')));
                    }

                    this.mixer = new THREE.AnimationMixer(vrm.scene);
                    const action = this.mixer.clipAction(clip);
                    action.play();
                    this._idleAction = action;
                    this.mixer.addEventListener('finished', (e) => this._onMixerFinished(e));
                }
            } catch (e) {
                console.error('[VRM] VRMA playback error:', e);
            }

            this._frameModel();
            this.loaded = true;
            console.log('[VRM] Ready');
        }).catch((err) => console.error('[VRM] Load error:', err));
    }

    // ── Motion3 Playback ──
    // Reuse one in-flight promise per file so duplicate requests never fetch twice.
    _loadMotion(index) {
        if (this.motionClips[index]) return Promise.resolve(this.motionClips[index]);
        if (this._motionLoading.has(index)) return this._motionLoading.get(index);
        const url = MOTION_FILES[index];
        const promise = loadMotion3(url)
            .then(clip => { this.motionClips[index] = clip; this._motionLoading.delete(index); return clip; })
            .catch(e => { console.warn(`[VRM] Failed to load motion: ${url}`, e); this._motionLoading.delete(index); return null; });
        this._motionLoading.set(index, promise);
        return promise;
    }

    _startMotion(clip, loop) {
        this.currentMotion = clip;
        this.currentMotionLoop = loop;
        this.motionTime = 0;
        this.motionPlaying = true;
        console.log(`[VRM] Playing motion: ${clip.name} (dur: ${clip.duration}s, loop: ${loop})`);
    }

    playMotion(index) {
        if (index < 0 || index >= MOTION_FILES.length) return false;
        const clip = this.motionClips[index];
        if (clip) {
            this._startMotion(clip, false);
            return true;
        }
        this._loadMotion(index).then(loaded => { if (loaded) this._startMotion(loaded, false); });
        return true;
    }

    playMotionByName(name, loop = false) {
        if (!name) return false;
        const target = name.toLowerCase().trim();
        let index = this.motionClips.findIndex(c => c && c.name && c.name.toLowerCase() === target);
        if (index < 0) {
            index = MOTION_FILES.findIndex(url => url.split('/').pop().replace('.motion3.json', '').toLowerCase() === target);
        }
        if (index < 0) {
            console.warn(`[VRM] Motion not found: ${name}`);
            return false;
        }
        const clip = this.motionClips[index];
        if (clip) {
            this._startMotion(clip, loop);
            return true;
        }
        this._loadMotion(index).then(loaded => { if (loaded) this._startMotion(loaded, loop); });
        return true;
    }

    // Write an expression only when the loaded model actually has it, so a
    // missing preset can never be written (three-vrm would no-op it, but
    // the guard keeps intent explicit and testable).
    _setExpressionValue(name, value) {
        const em = this.vrm?.expressionManager;
        if (!em) return;
        if (this._availableExpressions && this._availableExpressions.size > 0
            && !this._availableExpressions.has(name)) return;
        em.setValue(name, value);
    }

    stopMotion() {
        this.motionPlaying = false;
        this.currentMotion = null;
        if (this.vrm?.expressionManager) {
            this._setExpressionValue('blinkLeft', 0);
            this._setExpressionValue('blinkRight', 0);
            this._setExpressionValue('happy', 0);
            this._setExpressionValue('sad', 0);
            if (!this.speaking) {
                this._setExpressionValue('aa', 0);
            }
        }
    }

    _updateMotion3(delta) {
        if (!this.motionPlaying || !this.currentMotion || !this.vrm) return;

        this.motionTime += delta;
        const clip = this.currentMotion;
        const em = this.vrm.expressionManager;
        const h = this.vrm.humanoid;

        // Evaluate all curves for current timestamp
        const getVal = (paramId) => clip.evaluate(paramId, this.motionTime);

        // 1. Head and body angles -> VRM humanoid bones (degrees to radians)
        const angleX = getVal('ParamAngleX');
        const angleY = getVal('ParamAngleY');
        const angleZ = getVal('ParamAngleZ');
        const bodyAngleX = getVal('ParamBodyAngleX');
        const bodyAngleY = getVal('ParamBodyAngleY');
        const bodyAngleZ = getVal('ParamBodyAngleZ');

        const deg2rad = Math.PI / 180;
        if (h) {
            const head = h.getNormalizedBoneNode('head');
            const neck = h.getNormalizedBoneNode('neck');
            const spine = h.getNormalizedBoneNode('spine');

            if (head) {
                if (angleY !== null) head.rotation.x += -angleY * deg2rad * 0.7; // pitch
                if (angleX !== null) head.rotation.y += angleX * deg2rad * 0.7;  // yaw
                if (angleZ !== null) head.rotation.z += angleZ * deg2rad * 0.7;  // roll
            }
            if (neck) {
                if (angleY !== null) neck.rotation.x += -angleY * deg2rad * 0.3;
                if (angleX !== null) neck.rotation.y += angleX * deg2rad * 0.3;
                if (angleZ !== null) neck.rotation.z += angleZ * deg2rad * 0.3;
            }
            if (spine) {
                if (bodyAngleY !== null) spine.rotation.x += -bodyAngleY * deg2rad * 0.5;
                if (bodyAngleX !== null) spine.rotation.y += bodyAngleX * deg2rad * 0.5;
                if (bodyAngleZ !== null) spine.rotation.z += bodyAngleZ * deg2rad * 0.5;
            }
        }

        // 2. Map Live2D facial parameter curves directly to standard VRM blendshapes
        if (em) {
            const browL = getVal('ParamBrowLForm');
            const browR = getVal('ParamBrowRForm');
            const eyeL = getVal('ParamEyeLOpen');
            const eyeR = getVal('ParamEyeROpen');
            const eyeLSmile = getVal('ParamEyeLSmile');
            const eyeRSmile = getVal('ParamEyeRSmile');
            const mouthForm = getVal('ParamMouthForm');
            const mouthOpen = getVal('ParamMouthOpenY');
            const cheek = getVal('ParamCheek');

            // Brow sad/angry: negative BrowForm -> sad blendshape
            if (browL !== null && browL < -0.2) {
                const sadVal = Math.min(1.0, -browL);
                em.setValue('sad', Math.max(em.getValue('sad') || 0, sadVal));
            } else if (browL !== null && browL > 0.3) {
                const happyVal = Math.min(1.0, browL);
                em.setValue('happy', Math.max(em.getValue('happy') || 0, happyVal));
            }

            // Eyes: squint / close
            if (eyeL !== null && eyeL < 0.7) {
                const blinkL = (1.0 - eyeL);
                em.setValue('blinkLeft', Math.max(em.getValue('blinkLeft') || 0, blinkL));
            }
            if (eyeR !== null && eyeR < 0.7) {
                const blinkR = (1.0 - eyeR);
                em.setValue('blinkRight', Math.max(em.getValue('blinkRight') || 0, blinkR));
            }

            // Smile eyes
            if ((eyeLSmile !== null && eyeLSmile > 0.3) || (eyeRSmile !== null && eyeRSmile > 0.3)) {
                const smileVal = Math.max(eyeLSmile || 0, eyeRSmile || 0);
                em.setValue('happy', Math.max(em.getValue('happy') || 0, smileVal));
            }

            // Mouth form: frown (negative) -> sad, smile (positive) -> happy
            if (mouthForm !== null && mouthForm < -0.3) {
                em.setValue('sad', Math.max(em.getValue('sad') || 0, -mouthForm * 0.8));
            }

            // Mouth open (sobbing, gasp, speaking)
            if (mouthOpen !== null && mouthOpen > 0.05 && !this.speaking) {
                em.setValue('aa', mouthOpen * 0.7);
            }

            // Cheek raise (Live2D blush curve): mai.vrm has no blush preset,
            // so this reads as a small happy lift instead of a no-op write.
            if (cheek !== null && cheek > 0.2) {
                em.setValue('happy', Math.max(em.getValue('happy') || 0, cheek * 0.3));
            }
        }

        // Handle loop/stop (action motions do not loop by default)
        const isLooping = this.currentMotionLoop !== undefined ? this.currentMotionLoop : clip.loop;
        if (!isLooping && this.motionTime >= clip.duration) {
            this.stopMotion();
        }
    }

    // A soft ground ellipse gives the avatar a contact point instead of
    // floating in a transparent void.
    _addContactShadow() {
        const geometry = new THREE.CircleGeometry(0.42, 32);
        const material = new THREE.MeshBasicMaterial({
            color: 0x1a1410, transparent: true, opacity: 0.22, depthWrite: false,
        });
        this.contactShadow = new THREE.Mesh(geometry, material);
        this.contactShadow.rotation.x = -Math.PI / 2;
        this.contactShadow.position.y = 0.002;
        this.scene.add(this.contactShadow);
    }

    _frameModel() {
        if (!this.vrm?.scene) return;

        const box = new THREE.Box3();
        const tmp = new THREE.Box3();
        this.vrm.scene.updateMatrixWorld(true);

        this.vrm.scene.traverse((obj) => {
            if (!obj.visible || !obj.isMesh || !obj.geometry) return;
            if (obj.name.startsWith('VRMC_springBone_collider')) return;
            if (!obj.geometry.boundingBox) obj.geometry.computeBoundingBox();
            tmp.copy(obj.geometry.boundingBox);
            tmp.applyMatrix4(obj.matrixWorld);
            box.union(tmp);
        });

        const size = new THREE.Vector3();
        const center = new THREE.Vector3();
        box.getSize(size);
        box.getCenter(center);
        if (this.contactShadow) {
            this.contactShadow.position.set(center.x, box.min.y + 0.002, center.z);
            this.contactShadow.scale.setScalar(Math.max(0.5, size.x * 0.55));
        }

        const rad = (CAMERA_FOV / 2 * Math.PI) / 180;
        // Frame from head to waist — aim camera at upper body, not full-body center
        const lookY = center.y + size.y * 0.25; // Aim higher (face area)
        const zDist = (size.y * 0.25) / Math.tan(rad); // Much closer to match Airi's framing

        // Store base positions for camera control
        this.baseCameraPosition.set(center.x, lookY, center.z + zDist);
        this.baseLookAt.set(center.x, lookY, center.z);
        
        // Apply current camera controls
        this._updateCameraPosition();

        this.eyeHeight = lookY;
        // Fix "looking up": aim her gaze a touch BELOW eye height so she meets the lens straight-on.
        this.defaultLookAt.set(this.camera.position.x, this.eyeHeight - 0.015, this.camera.position.z);
        this.gazePoint.copy(this.defaultLookAt);
        this.fixationTarget.copy(this.defaultLookAt);
    }

    // ── Lip Sync Setup ──
    setAnalyser(a) {
        this.analyser = a;
        if (a) this.timeData = new Uint8Array(a.fftSize);
    }

    setAudioPlayer(player) {
        this.audioPlayer = player;
    }

    // ── Advanced Lip Sync (Airi-style winner+runner + smoothstep release) ──
    _updateLipSync(delta) {
        if (!this.vrm?.expressionManager) return;

        // The schedule bound to the sentence under the playhead. Fall back to
        // the latest prepared schedule when no audio player is attached.
        const viseme = this.audioPlayer && typeof this.audioPlayer.getVisemeState === 'function'
            ? this.audioPlayer.getVisemeState() : null;
        const active = this.speaking && (viseme
            || (this.visemeSchedule && this.visemeSchedule.length > 0 && this.visemeDuration > 0));

        // Initialize lip sync state if needed
        if (!this.lipSyncState) {
            this.lipSyncState = {
                smooth: { A: 0, E: 0, I: 0, O: 0, U: 0 },
                lastActiveAt: 0
            };
        }

        if (!active) {
            // Smoothstep release when speech ends (Airi: useMotionUpdatePluginLipSync).
            // Each vowel fades from the weight actually written for IT (not one
            // shared value copied onto every vowel, which popped closed vowels
            // open), and _updateLipSync runs last among expression writers so
            // nothing after it can reopen the mouth during the fade.
            if (this.lipSyncRelease.remainingMs > 0) {
                this.lipSyncRelease.remainingMs = Math.max(0, this.lipSyncRelease.remainingMs - delta * 1000);
                const blend = this._smoothstep(1 - this.lipSyncRelease.remainingMs / LIP_RELEASE_DURATION_MS);
                const keep = 1 - blend;
                for (const bs of Object.values(VOWEL_MAP)) {
                    const faded = (this._lipWeights?.[bs] || 0) * keep;
                    this._lipWeights[bs] = faded;
                    this.smoothedVowels[bs] = keep > 0 ? faded / 0.7 : 0;
                    this.vrm.expressionManager.setValue(bs, faded);
                }
                if (this.lipSyncRelease.remainingMs <= 0) {
                    this._lipEnv = 0;
                    this._lipSilentSec = 0;
                    this.lipSyncRelease.lastForcedValue = 0;
                }
            } else {
                // Fully released — force closed every frame (don't linger),
                // except an 'aa' the expression layer owns (shock/excited
                // gasp): lip sync is last writer only while speaking or
                // releasing, so a non-speaking expression 'aa' survives.
                // During an expression transition _updateExpressions (which
                // ran earlier this frame) owns the value; afterwards the
                // sustained target is re-asserted here.
                const exprAa = this._emotionTargets?.get('aa') || 0;
                const exprAaActive = exprAa > 0.01
                    || (this.isTransitioning && (this._emotionStarts?.get('aa') || 0) > 0.01);
                for (const bs of Object.values(VOWEL_MAP)) {
                    if (bs === 'aa' && exprAaActive) {
                        if (!this.isTransitioning) this.vrm.expressionManager.setValue('aa', exprAa);
                        continue;
                    }
                    this.smoothedVowels[bs] = 0;
                    if (this._lipWeights) this._lipWeights[bs] = 0;
                    this.vrm.expressionManager.setValue(bs, 0);
                }
                this._lipEnv = 0;
            }
            return;
        }

        // Track last forced value for smooth release
        this.lipSyncRelease.remainingMs = LIP_RELEASE_DURATION_MS;

        // Live speech amplitude drives how wide the mouth opens. A fast
        // attack/release envelope keeps the lips in sync with the actual sound,
        // independent of the streaming viseme timeline.
        const rms = this._computeRMS();
        // 0.55 exponent: responsive at low volumes (whisper visible);
        // 1.2 multiplier: compensates at high volumes for natural emphasis.
        const amp = Math.pow(Math.min(rms * 1.2, 1), 0.55);
        if (this._lipEnv === undefined) this._lipEnv = 0;
        this._lipEnv = lipEnvelopeStep(this._lipEnv, amp, delta, LIP_ENVELOPE_ATTACK_MS, LIP_ENVELOPE_RELEASE_MS);
        const openness = clamp(this._lipEnv * 1.2, 0, 1);

        // Close the mouth during real silence or after a brief gap, measured
        // in accumulated frame time (the audio clock's own units), not
        // wall-clock arrival time. LIP_SILENCE_VOL (0.04 post-curve)
        // corresponds to near-digital-silence in raw RMS.
        if (amp >= LIP_SILENCE_VOL) this._lipSilentSec = 0;
        else this._lipSilentSec = (this._lipSilentSec || 0) + delta;
        const silent = amp < LIP_SILENCE_VOL || this._lipSilentSec > LIP_IDLE_MS / 1000;

        // The viseme schedule only picks WHICH vowel shape to show, not how
        // open — and it is indexed by AUDIO time (elapsed scheduled PCM /
        // total scheduled PCM on the AudioContext timeline), never by
        // wall-clock time since the text arrived.
        let seg = null;
        if (viseme) {
            seg = visemeAtAudioTime(viseme.segments, viseme.elapsedSeconds, viseme.duration);
        } else if (this.visemeSchedule && this.visemeSchedule.length > 0) {
            const total = (this.audioPlayer && typeof this.audioPlayer.getKnownDuration === 'function'
                ? this.audioPlayer.getKnownDuration() : 0) || this.visemeDuration;
            const playhead = this.audioPlayer && typeof this.audioPlayer.getPlayhead === 'function'
                ? this.audioPlayer.getPlayhead() : 0;
            seg = visemeAtAudioTime(this.visemeSchedule, playhead, total);
        }
        const currentVowel = seg ? Object.keys(VOWEL_MAP).find(k => VOWEL_MAP[k] === seg.viseme) : null;

        // Distribute openness to the active vowel (small neutral opening on
        // consonants so the mouth doesn't snap shut between every syllable).
        if (!this._lipTarget) this._lipTarget = { A: 0, E: 0, I: 0, O: 0, U: 0 };
        const target = this._lipTarget;
        target.A = 0; target.E = 0; target.I = 0; target.O = 0; target.U = 0;
        if (!this._lipWeights) this._lipWeights = { aa: 0, ee: 0, ih: 0, oh: 0, ou: 0 };
        if (!silent) {
            if (currentVowel) {
                target[currentVowel] = Math.min(LIP_CAP, openness);
            } else {
                target.I = Math.min(LIP_CAP * 0.5, openness * 0.35);
            }
        }

        // Smooth transitions with the same attack/release envelope as the
        // amplitude, so a vowel change crossfades instead of snapping, and
        // remember the weights written for the utterance-end release.
        let maxWeight = 0;
        for (const key of ['A', 'E', 'I', 'O', 'U']) {
            const bs = VOWEL_MAP[key];
            this.smoothedVowels[bs] = lipEnvelopeStep(
                this.smoothedVowels[bs], target[key], delta,
                LIP_ENVELOPE_ATTACK_MS, LIP_ENVELOPE_RELEASE_MS);
            const weight = (this.smoothedVowels[bs] <= 0.01 ? 0 : this.smoothedVowels[bs]) * 0.7;
            this._lipWeights[bs] = weight;
            this.vrm.expressionManager.setValue(bs, weight);
            if (weight > maxWeight) maxWeight = weight;
        }
        // Track last forced value for smoothstep release
        this.lipSyncRelease.lastForcedValue = maxWeight;
    }

    // True 0..1 amplitude from the live audio waveform (time domain). Prefer
    // the decoded PCM window: it is sample-accurate and also works for muted
    // (local-speaker) mirrors whose analyser tap is silent.
    _computeRMS() {
        if (this.audioPlayer && typeof this.audioPlayer.getLevel === 'function') {
            const level = this.audioPlayer.getLevel();
            if (level > 0) return level;
        }
        if (!this.analyser) return 0;
        if (!this.timeData || this.timeData.length !== this.analyser.fftSize) {
            this.timeData = new Uint8Array(this.analyser.fftSize);
        }
        this.analyser.getByteTimeDomainData(this.timeData);
        let sum = 0;
        for (let i = 0; i < this.timeData.length; i++) {
            const v = (this.timeData[i] - 128) / 128;
            sum += v * v;
        }
        return Math.sqrt(sum / this.timeData.length);
    }

    // ── Natural Blink System with partial blinks and smoother curves ──
    _updateBlink(delta) {
        if (!this.vrm?.expressionManager) return;
        const dtMs = delta * 1000;

        // Initialize blink state if needed
        if (!this._blinkState) {
            this._blinkState = {
                phase: 'idle', // idle | closing | opening
                progress: 0,
                startLeft: 1, startRight: 1,
                delayMs: this._rand(BLINK_DELAY_MIN, BLINK_DELAY_MAX) * 1000,
                openDurationMs: this._rand(BLINK_OPEN_MIN, BLINK_OPEN_MAX) * 1000,
                isPartial: false,
                partialIntensity: 1,
            };
        }
        const bs = this._blinkState;

        // Natural ease curves using sine for smoother motion
        const easeOutSine = (t) => Math.sin((t * Math.PI) / 2);
        const easeInSine = (t) => 1 - Math.cos((t * Math.PI) / 2);
        const clamp01 = (v) => Math.min(1, Math.max(0, v));

        // Get current eye openness as base
        const baseLeft = clamp01(this.vrm.expressionManager.getValue('eyeLOpen') ?? 1);
        const baseRight = clamp01(this.vrm.expressionManager.getValue('eyeROpen') ?? 1);

        // Skip blink if eyes are already nearly closed (including via blink, blinkLeft/Right, or smiling eyes)
        const curBlink = this.vrm.expressionManager.getValue('blink') ?? 0;
        const curBlinkL = this.vrm.expressionManager.getValue('blinkLeft') ?? 0;
        const curBlinkR = this.vrm.expressionManager.getValue('blinkRight') ?? 0;
        const curHappy = this.vrm.expressionManager.getValue('happy') ?? 0;
        // Wide-eyed emotions (shock/surprise) suppress blink curves; shy and
        // skeptical hold a partial squint. Both scale with the emotion blend
        // weight so they fade with the expression itself.
        const emoSpec = EMOTION_MAP[this.currentEmotion];
        const blinkSuppress = (emoSpec?.blinkSuppress || 0) * (this._emotionWeight || 0);
        const squint = (emoSpec?.squint || 0) * (this._emotionWeight || 0);
        const eyesClosed = baseLeft <= BLINK_SKIP_THRESHOLD || curBlink > 0.4 || (curBlinkL > 0.4 && curBlinkR > 0.4) || curHappy > 0.6 || blinkSuppress > 0.5;
        if (bs.phase === 'idle' && eyesClosed) {
            bs.delayMs = this._rand(BLINK_DELAY_MIN, BLINK_DELAY_MAX) * 1000;
            return;
        }

        // Idle: count down delay to next blink
        if (bs.phase === 'idle') {
            bs.delayMs -= dtMs;
            if (bs.delayMs <= 0) {
                bs.phase = 'closing';
                bs.progress = 0;
                bs.startLeft = baseLeft;
                bs.startRight = baseRight;
                // Determine if this is a partial blink (more natural)
                bs.isPartial = secureRand() < PARTIAL_BLINK_CHANCE;
                bs.partialIntensity = bs.isPartial ? 0.4 + secureRand() * 0.3 : 1; // 40-70% for partial
            }
            if (squint > 0) {
                const floorOpen = 1 - squint;
                this.vrm.expressionManager.setValue('eyeLOpen', Math.max(baseLeft, floorOpen));
                this.vrm.expressionManager.setValue('eyeROpen', Math.max(baseRight, floorOpen));
            }
            return;
        }

        // Closing: move toward zero with smooth sine curve
        if (bs.phase === 'closing') {
            bs.progress = Math.min(1, bs.progress + dtMs / (BLINK_CLOSE_DURATION * 1000));
            const eased = easeOutSine(bs.progress);
            const closeAmount = bs.partialIntensity * eased * (1 - blinkSuppress); // Partial blinks don't close fully
            const eyeL = clamp01(bs.startLeft * (1 - closeAmount));
            const eyeR = clamp01(bs.startRight * (1 - closeAmount));
            this.vrm.expressionManager.setValue('eyeLOpen', eyeL);
            this.vrm.expressionManager.setValue('eyeROpen', eyeR);
            // Also set blink expression for models that use it
            this.vrm.expressionManager.setValue('blink', Math.sin(bs.progress * Math.PI) * bs.partialIntensity * (1 - blinkSuppress));
            if (bs.progress >= 1) {
                bs.phase = 'opening';
                bs.progress = 0;
                bs.openDurationMs = this._rand(BLINK_OPEN_MIN, BLINK_OPEN_MAX) * 1000;
            }
            return;
        }

        // Opening: move back to base with smooth sine curve
        bs.progress = Math.min(1, bs.progress + dtMs / bs.openDurationMs);
        const eased = easeInSine(bs.progress);
        const eyeL = clamp01(bs.startLeft * (1 - (1 - eased) * (1 - blinkSuppress)));
        const eyeR = clamp01(bs.startRight * (1 - (1 - eased) * (1 - blinkSuppress)));
        this.vrm.expressionManager.setValue('eyeLOpen', eyeL);
        this.vrm.expressionManager.setValue('eyeROpen', eyeR);
        this.vrm.expressionManager.setValue('blink', Math.sin((1 - bs.progress) * Math.PI) * bs.partialIntensity * (1 - blinkSuppress));

        if (bs.progress >= 1) {
            // Blink complete — reset to idle
            bs.phase = 'idle';
            bs.progress = 0;
            bs.delayMs = this._rand(BLINK_DELAY_MIN, BLINK_DELAY_MAX) * 1000;
            // Double blink chance (less likely after partial blink)
            if (!bs.isPartial && secureRand() < DOUBLE_BLINK_CHANCE) {
                bs.delayMs = 120; // Quick second blink
            }
        }
    }

    // ── Natural gaze: CPT saccades + mouse tracking (Airi-style) ──
    _updateGaze(delta) {
        if (!this.vrm?.lookAt) return;

        this.gazeTimer += delta;
        if (this._gazeAvertTimer === undefined) {
            this._gazeAvertTimer = this._rand(GAZE_AVERT_MIN_S, GAZE_AVERT_MAX_S);
        }
        this._gazeAvertTimer -= delta;
        if (this.gazeTimer >= this.nextGazeShift) {
            this.gazeTimer = 0;
            this.nextGazeShift = this._cptSaccadeInterval(); // CPT-distributed

            if (this._gazeAvertTimer <= 0 && secureRand() < GAZE_AVERT_CHANCE) {
                // Brief look-down/away aversion (shy beat), not a room wander:
                // down and to one side, then the next saccade returns. The
                // eyes land instantly (fixation is fast below); the head
                // follows lagged through the critically damped head spring.
                this._gazeAvertTimer = this._rand(GAZE_AVERT_MIN_S, GAZE_AVERT_MAX_S);
                const side = secureRand() < 0.5 ? -1 : 1;
                this.gazePoint.set(
                    this.defaultLookAt.x + side * this._rand(0.25, 0.5),
                    this.defaultLookAt.y - this._rand(0.18, 0.34),
                    this.defaultLookAt.z
                );
                this.gazeWander = 1;
            } else if (secureRand() < WANDER_CHANCE) {
                // Look around the room (toward desk/books), then back.
                const side = secureRand() < 0.5 ? -1 : 1;
                this.gazePoint.set(
                    this.defaultLookAt.x + side * this._rand(0.4, 0.9),
                    this.defaultLookAt.y + this._rand(-0.1, 0.3),
                    this.defaultLookAt.z
                );
                this.gazeWander = 1;
            } else {
                // Small natural saccade near the user.
                this.gazePoint.set(
                    this.defaultLookAt.x + (secureRand() - 0.5) * 0.12,
                    this.defaultLookAt.y + (secureRand() - 0.5) * 0.08,
                    this.defaultLookAt.z
                );
                this.gazeWander = 0;
            }
        }

        // Mouse tracking: project screen cursor to 3D gaze plane (Airi: useLive2DEyeFocusFor)
        if (this.userPresent && this.gazeWander < 0.5 && this.camera) {
            // Project mouse position onto the eye-height plane
            _gazePointer.set(this.mouseX, this.mouseY);
            _gazeRaycaster.setFromCamera(_gazePointer, this.camera);
            // Intersect with horizontal plane at eye height
            _gazePlane.constant = -this.defaultLookAt.z;
            if (_gazeRaycaster.ray.intersectPlane(_gazePlane, _gazeHit)) {
                // Blend mouse influence (stronger when closer)
                const influence = 0.25;
                this.gazePoint.x = lerp(this.gazePoint.x, _gazeHit.x * influence + this.defaultLookAt.x * (1 - influence), 0.08);
                this.gazePoint.y = lerp(this.gazePoint.y, _gazeHit.y * influence + this.defaultLookAt.y * (1 - influence), 0.08);
            }
        }

        // Voice is the strongest attention cue: look at the mic/user while
        // they are speaking, even if the cursor is elsewhere.
        if (this.userSpeaking && this.gazeWander < 0.5) {
            this.gazePoint.x = lerp(this.gazePoint.x, this.defaultLookAt.x - 0.12, 0.14);
            this.gazePoint.y = lerp(this.gazePoint.y, this.defaultLookAt.y + 0.04, 0.14);
        }

        // If the user is typing, glance toward where they are (camera-left of her view).
        if (this.userTyping && this.gazeWander < 0.5) {
            this.gazePoint.x = lerp(this.gazePoint.x, this.defaultLookAt.x - 0.35, 0.08);
            this.gazePoint.y = lerp(this.gazePoint.y, this.defaultLookAt.y - 0.05, 0.08);
        }

        if (this._thinkingGlanceUntil && performance.now() < this._thinkingGlanceUntil) {
            this.gazePoint.x = lerp(this.gazePoint.x, this.defaultLookAt.x - 0.45, 0.25);
            this.gazePoint.y = lerp(this.gazePoint.y, this.defaultLookAt.y + 0.05, 0.25);
        }

        // Emotion gaze bias (shy looks down/away, think looks up): applied to
        // a reused copy each frame so saccades keep owning gazePoint and the
        // bias can never accumulate. Eyes lead via fixation; head follows.
        this._gazeBiased.copy(this.gazePoint);
        if (this._emotionGaze && (this._emotionWeight || 0) > 0.001) {
            const gs = (0.4 + 0.6 * (this._emotionIntensity ?? 0.5)) * this._emotionWeight;
            this._gazeBiased.x += this._emotionGaze.x * gs;
            this._gazeBiased.y += this._emotionGaze.y * gs;
        }

        // Ease the fixation target toward the chosen gaze point.
        const lerpSpeed = 1 - Math.exp(-12 * delta);
        this.fixationTarget.lerp(this._gazeBiased, lerpSpeed);
        // Tiny constant micro-drift so the eyes never feel frozen.
        if (!this.reducedMotion) {
            this.fixationTarget.x += Math.sin(performance.now() * 0.0007) * 0.004;
            this.fixationTarget.y += Math.sin(performance.now() * 0.0009 + 1.3) * 0.003;
        }

        if (this.vrm.lookAt.target) {
            this.vrm.lookAt.target.position.copy(this.fixationTarget);
            this.vrm.lookAt.update(delta);
        }

        // Update spring-damper head tracking toward mouse
        this._updateHeadSpring(delta);
    }

    // Spring-damper head physics (Airi: useMotionUpdatePluginBeatSync)
    _updateHeadSpring(delta) {
        if (!this.vrm?.humanoid) return;

        // The eyes lead: fixationTarget (above) already eased fast toward
        // the gaze point. The head chases the same target through the
        // critically damped spring, so a wander/aversion lands in the eyes
        // first and the head settles after it — never the other way round.
        // Mouse position still biases the head a little when present.
        const scale = this.reducedMotion ? 0 : 1;
        const fixYaw = clamp(
            (this.fixationTarget.x - this.defaultLookAt.x) * HEAD_GAZE_YAW_GAIN + this.mouseX * 0.03,
            -HEAD_GAZE_YAW_MAX, HEAD_GAZE_YAW_MAX);
        const fixPitch = clamp(
            -(this.fixationTarget.y - this.defaultLookAt.y) * HEAD_GAZE_PITCH_GAIN - this.mouseY * 0.015,
            -HEAD_GAZE_PITCH_MAX, HEAD_GAZE_PITCH_MAX);
        const targetYaw = fixYaw * scale;
        const targetPitch = fixPitch * scale; // Three.js rot.x positive = down
        const targetRoll = fixYaw * 0.25 * scale;

        const s = this.headSpring;
        // Spring-damper on each axis
        const pitchResult = this._springDamper(s.posPitch, targetPitch, s.velPitch, delta);
        s.posPitch = pitchResult.pos; s.velPitch = pitchResult.vel;
        const yawResult = this._springDamper(s.posYaw, targetYaw, s.velYaw, delta);
        s.posYaw = yawResult.pos; s.velYaw = yawResult.vel;
        const rollResult = this._springDamper(s.posRoll, targetRoll, s.velRoll, delta);
        s.posRoll = rollResult.pos; s.velRoll = rollResult.vel;

        // Apply spring-damper offset on top of existing head rotation
        const head = this.vrm.humanoid.getNormalizedBoneNode('head');
        if (head) {
            head.rotation.x += s.posPitch;
            head.rotation.y += s.posYaw;
            head.rotation.z += s.posRoll;
        }
        const neck = this.vrm.humanoid.getNormalizedBoneNode('neck');
        if (neck) {
            neck.rotation.x += s.posPitch * 0.4;
            neck.rotation.y += s.posYaw * 0.4;
            neck.rotation.z += s.posRoll * 0.3;
        }
    }

    // ── Expressions with Airi-style smooth easing ──
    _ease(t) {
        // Airi's easeInOutCubic for smoother transitions
        return t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2;
    }

    _clampIntensity(value) {
        return Math.min(1, Math.max(0, value));
    }

    _setEmotion(name, intensity = 1) {
        const canonical = resolveEmotionName(name) || 'neutral';
        const norm = this._clampIntensity(Number.isFinite(intensity) ? intensity : 0.5);
        this.currentEmotion = canonical;
        this._emotionIntensity = norm;
        if (!this.vrm?.expressionManager) {
            // Model not loaded yet: remember and apply at load.
            this._pendingEmotion = { emotion: canonical, intensity: norm };
            return;
        }
        const built = buildEmotionTargets(canonical, norm, this._availableExpressions, { speaking: this.speaking });
        this._emotionPosture = built.posture;
        this._emotionLean = built.lean;
        this._emotionGaze = built.gaze;
        this._emotionHoldSec = built.holdSec;
        this._emotionAge = 0;
        this._emotionDecaying = false;
        this._blendDuration = built.blendDuration;
        this._beginExpressionTransition(built.targets);
    }

    // Capture live values as transition starts (smooth from whatever the
    // face is doing now) and aim every previously-touched preset at its
    // new target (0 unless the new emotion names it).
    _beginExpressionTransition(targetObj) {
        const em = this.vrm?.expressionManager;
        if (!em) return;
        this._emotionStarts.clear();
        this._emotionTargets.clear();
        const names = new Set([...this._emotionTouched, ...Object.keys(targetObj || {})]);
        for (const n of names) {
            this._emotionStarts.set(n, em.getValue(n) || 0);
            const t = targetObj && Object.prototype.hasOwnProperty.call(targetObj, n) ? targetObj[n] : 0;
            this._emotionTargets.set(n, this._clampIntensity(t));
            this._emotionTouched.add(n);
        }
        this.isTransitioning = true;
        this.transitionProgress = 0;
        // Keep the legacy maps mirroring the same state for any reader.
        this.currentExpressionValues = this._emotionStarts;
        this.targetExpressionValues = this._emotionTargets;
    }

    _beginEmotionDecay() {
        const neutral = {};
        if (!this._availableExpressions || this._availableExpressions.size === 0
            || this._availableExpressions.has('neutral')) {
            neutral.neutral = 1;
        }
        this._emotionDecaying = true;
        this._blendDuration = 0.7;
        this._beginExpressionTransition(neutral);
    }

    _updateExpressions(delta) {
        const em = this.vrm?.expressionManager;
        if (!em || !this.currentEmotion) return;

        // Hold, then decay to neutral — advanced by frame dt (never wall
        // clock), and paused while speaking so a sentence cannot eat the
        // expression she is speaking with. Neutral never decays further.
        if (this.currentEmotion !== 'neutral' && !this._emotionDecaying && !this.speaking) {
            this._emotionAge += delta;
            if (isEmotionDecaying(this._emotionAge, this._emotionHoldSec)) this._beginEmotionDecay();
        }
        const weightTarget = (this._emotionDecaying || this.currentEmotion === 'neutral') ? 0 : 1;
        this._emotionWeight = dampStep(this._emotionWeight || 0, weightTarget, delta, 3);

        if (!this.isTransitioning) return;
        const dur = this._blendDuration || EMOTION_MAP[this.currentEmotion]?.blendDuration || 0.3;
        this.transitionProgress += delta / dur;
        if (this.transitionProgress >= 1) { this.transitionProgress = 1; this.isTransitioning = false; }

        // Airi-style: Use easeInOutCubic for all expression transitions
        const eased = this._ease(this.transitionProgress);
        for (const [n, t] of this._emotionTargets) {
            if (this.speaking && n === 'aa') continue; // lip sync owns the mouth while speaking
            const s = this._emotionStarts.get(n) || 0;
            this._setExpressionValue(n, s + (t - s) * eased);
        }
        if (!this.isTransitioning && this._emotionDecaying) {
            this._emotionDecaying = false;
            this.currentEmotion = 'neutral';
            this._emotionAge = 0;
            this._emotionPosture = EMOTION_MAP.neutral.posture;
            this._emotionLean = 0;
            this._emotionGaze = null;
        }
    }

    _updateMicroExpressions(delta) {
        if (!this.vrm?.expressionManager) return;
        if (this.speaking || this.isTransitioning || this.restMode) return;

        this.microExpressionTimer += delta;
        
        // Trigger new micro-expression
        if (!this.microExpressionActive && this.microExpressionTimer >= this.nextMicroExpression) {
            this.microExpressionTimer = 0;
            this.nextMicroExpression = 3 + secureRand() * 5;
            this.microExpressionActive = true;
            this.microExpressionDuration = 0.8 + secureRand() * 0.6;
            this.microExpressionProgress = 0;
            
            // Airi-style: varied micro-expressions with subtle intensity
            // Layered, subtle flickers — a low breathe of expression that
            // makes the face read as "alive" rather than a static mask.
            const microOptions = [
                { expressions: { happy: 0.08 + secureRand() * 0.06 }, duration: 0.8 },
                { expressions: { neutral: 0.90 + secureRand() * 0.08 }, duration: 1.0 },
                { expressions: { surprised: 0.05 + secureRand() * 0.04 }, duration: 0.5 },
                { expressions: { blink: 0.15 + secureRand() * 0.10 }, duration: 0.3 },
                { expressions: { oh: 0.04 + secureRand() * 0.03 }, duration: 0.5 },
                { expressions: { sad: 0.05 + secureRand() * 0.04 }, duration: 0.6 },     // faint frown flicker
                { expressions: { angry: 0.04 + secureRand() * 0.04 }, duration: 0.5 },   // brow tension flicker
                { expressions: { relaxed: 0.06 + secureRand() * 0.05 }, duration: 0.9 }, // soft calm loosening
                // No mouth micro-shapes: lip sync owns the vowels whenever it
                // is active/releasing, and a flicker here would be zeroed.
            ];
            const chosen = microOptions[Math.floor(secureRand() * microOptions.length)];
            this.microExpressionTargets = chosen.expressions;
            this.microExpressionDuration = chosen.duration;
        }

        // Update active micro-expression with smooth in-out
        if (this.microExpressionActive) {
            this.microExpressionProgress += delta / this.microExpressionDuration;
            
            // Smooth in-out curve (sine-based)
            const curve = Math.sin(Math.min(1, this.microExpressionProgress) * Math.PI);
            
            for (const [name, target] of Object.entries(this.microExpressionTargets)) {
                const current = this.microExpressionCurrent[name] || 0;
                const speed = 1 - Math.exp(-3 * delta);
                const targetWithCurve = target * curve;
                this.microExpressionCurrent[name] = current + (targetWithCurve - current) * speed;
                
                // Apply micro-expression on top of existing expressions
                const existing = this.vrm.expressionManager.getValue(name) || 0;
                // Only add if it won't conflict with major expressions
                if (existing < 0.2 || name === 'blink') {
                    this.vrm.expressionManager.setValue(name, this.microExpressionCurrent[name]);
                }
            }
            
            // End micro-expression
            if (this.microExpressionProgress >= 1) {
                this.microExpressionActive = false;
                this.microExpressionProgress = 0;
                // Fade out
                for (const name of Object.keys(this.microExpressionTargets)) {
                    this.microExpressionCurrent[name] = 0;
                }
            }
        }
    }

    // ── Spontaneous Smiling System ──
    _updateSpontaneousSmile(delta) {
        if (!this.vrm?.expressionManager) return;
        if (this.speaking || this.isTransitioning || !this.userPresent) return;

        this.spontaneousSmileTimer += delta;

        // Check if it's time for potential smile
        if (!this.spontaneousSmileActive && this.spontaneousSmileTimer >= this.nextSmileTime) {
            this.spontaneousSmileTimer = 0;
            this.nextSmileTime = 8 + secureRand() * 12; // Reset timer for next check

            // Only smile 15% of the time (natural, not forced)
            if (secureRand() < SPONTANEOUS_SMILE_CHANCE) {
                this.spontaneousSmileActive = true;
                this.spontaneousSmileDuration = 2 + secureRand() * 2; // 2-4 seconds
                this.spontaneousSmileProgress = 0;
                this.spontaneousSmileIntensity = 0.1 + secureRand() * 0.2; // Subtle: 0.1-0.3
            }
        }

        // Update active smile with smooth fade in-out
        if (this.spontaneousSmileActive) {
            this.spontaneousSmileProgress += delta / this.spontaneousSmileDuration;

            // Smooth in-out curve (sine-based for natural feel)
            const curve = Math.sin(Math.min(1, this.spontaneousSmileProgress) * Math.PI);
            const smileValue = this.spontaneousSmileIntensity * curve;

            // Apply smile if it won't conflict with major emotions
            const existingHappy = this.vrm.expressionManager.getValue('happy') || 0;
            if (existingHappy < 0.3) {
                this.vrm.expressionManager.setValue('happy', smileValue);
            }

            // End smile
            if (this.spontaneousSmileProgress >= 1) {
                this.spontaneousSmileActive = false;
                this.spontaneousSmileProgress = 0;
                // Fade out
                if (existingHappy < 0.3) {
                    this.vrm.expressionManager.setValue('happy', 0);
                }
            }
        }
    }

    // ── Enhanced Emotion posture + idle behaviors + rest state (Airi-style) ──
    _updateLife(delta, elapsed) {
        if (!this.vrm?.humanoid) return;
        const h = this.vrm.humanoid;

        // Decide rest mode from time since interaction.
        const since = (performance.now() - this.lastInteraction) / 1000;
        const wasRest = this.restMode;
        this.restMode = since > REST_IDLE_SECONDS;
        if (this.restMode !== wasRest) {
            this.breathScale = this.restMode ? 0.5 : 1.0; // Deeper rest mode breathing
        }
        if (!this.restMode) this.breathScale = lerp(this.breathScale, 1.0, 1 - Math.exp(-2 * delta));

        // Emotion-driven head posture + spine lean from EMOTION_MAP (utils.js),
        // scaled by intensity and the decay weight so both fade to neutral.
        let tp = 0, ty = 0, tr = 0, lean = 0;
        if (this._emotionPosture && (this._emotionWeight || 0) > 0.001) {
            const s = (0.4 + 0.6 * (this._emotionIntensity ?? 0.5)) * this._emotionWeight;
            tp = this._emotionPosture.pitch * s;
            ty = this._emotionPosture.yaw * s;
            tr = this._emotionPosture.roll * s;
            lean = (this._emotionLean || 0) * s;
        }
        if (this.agentStatus === 'thinking') { ty = 0.06; tp = -0.04; tr = 0.06; }
        if (this.restMode) { tp = lerp(tp, 0.06, 0.7); ty = lerp(ty, 0.02, 0.5); }

        // Enhanced idle behaviors with more variety
        if (!this.speaking && !this.reducedMotion) {
            this.idleBehaviorTimer -= delta;
            if (!this.idleBehavior && this.idleBehaviorTimer <= 0) {
                this.idleBehaviorTimer = this._rand(IDLE_BEHAVIOR_MIN, IDLE_BEHAVIOR_MAX);
                // No arm-swinging behaviors: a random arm swing reads as a glitch.
                // Posture events (shoulderRoll / spineStretch / headTilt) are
                // applied by the procedural idle layer from this same timer;
                // head kinds also feed the posture targets below.
                const behaviorOptions = ['glance', 'adjust', 'breatheDeep', 'headNod', 'shoulderShrug', 'weightShift', 'shoulderRoll', 'spineStretch', 'headTilt'];
                const kind = behaviorOptions[Math.floor(secureRand() * behaviorOptions.length)];
                const durations = { glance: 1.4, adjust: 1.2, breatheDeep: 2.4, headNod: 1.0, shoulderShrug: 1.4, weightShift: 2.0, shoulderRoll: 1.6, spineStretch: 2.0, headTilt: 1.8 };
                this.idleBehavior = { kind, dur: durations[kind] };
                this.idleBehaviorT = 0;
                this._idleTiltSide = secureRand() < 0.5 ? -1 : 1;
            }
            if (this.idleBehavior) {
                this.idleBehaviorT += delta;
                const k = this.idleBehavior.kind;
                const p = this.idleBehaviorT / this.idleBehavior.dur;
                const env = Math.sin(Math.min(1, p) * Math.PI); // 0→1→0
                
                switch (k) {
                    case 'glance': 
                        ty += env * 0.15; tp += env * 0.02; break;
                    case 'adjust': 
                        tr += env * 0.03; tp -= env * 0.02; break;
                    case 'breatheDeep':
                        this.breathScale = lerp(this.breathScale, 1.3, env * 0.5); break;
                    case 'headNod':
                        tp += env * 0.04; // Subtle nod down
                        break;
                    case 'shoulderShrug':
                        tr += env * 0.02; // Slight shoulder roll
                        break;
                    case 'headTilt':
                        tr += env * POSTURE_HEAD_TILT_MAX * (this._idleTiltSide || 1);
                        break;
                    case 'weightShift':
                        // The procedural layer owns hips position now (it runs
                        // after the mixer and restores its own offsets); just
                        // ask it to pick a fresh side on the next frame.
                        this._pendingWeightKick = true;
                        break;
                    // 'shoulderRoll' / 'spineStretch': procedural layer only.
                }
                if (p >= 1) this.idleBehavior = null;
            }
        }

        // Head nod when user types (acknowledgment)
        if (this.userTyping && !this.speaking) {
            const nodIntensity = Math.min((performance.now() - this.lastInteraction) / 1000, 1);
            tp += Math.sin(elapsed * 8) * 0.02 * nodIntensity;
        }

        // Smooth toward posture targets with slightly faster response.
        const ps = 1 - Math.exp(-8 * delta);
        this.postureHead.pitch = lerp(this.postureHead.pitch, tp, ps);
        this.postureHead.yaw = lerp(this.postureHead.yaw, ty, ps);
        this.postureHead.roll = lerp(this.postureHead.roll, tr, ps);

        const head = h.getNormalizedBoneNode('head');
        const neck = h.getNormalizedBoneNode('neck');
        if (head) {
            head.rotation.x += this.postureHead.pitch;
            head.rotation.y += this.postureHead.yaw;
            head.rotation.z += this.postureHead.roll;
        }
        if (neck) {
            neck.rotation.x += this.postureHead.pitch * 0.4;
            neck.rotation.y += this.postureHead.yaw * 0.4;
            neck.rotation.z += this.postureHead.roll * 0.4;
        }
        // Spine lean (shock/flabbergasted recoil, shy hunch): additive on the
        // mixer/idle spine pose, exactly like the head posture above.
        if (lean !== 0) {
            const spine = h.getNormalizedBoneNode('spine');
            if (spine) spine.rotation.x += lean;
            const chest = h.getNormalizedBoneNode('chest');
            if (chest) chest.rotation.x += lean * 0.6;
        }
    }

    // ── Public API ──
    setEmotion(emotion, intensity) {
        const canonical = resolveEmotionName(emotion) || 'neutral';
        const norm = this._clampIntensity(Number.isFinite(intensity) ? intensity : 0.5);
        this._setEmotion(canonical, norm);
        // Congruent micro-action (step-back hop, occasional clap, shy
        // look-away), gated inside _startAction by active/cooldown rules so
        // a stream of emotions can never spam physical actions.
        const micro = emotionMicroAction(canonical, secureRand());
        if (micro === 'gazeAway') this.setGazeAvoidTrigger();
        else if (micro) this._startAction(micro, { source: 'emotion', intensity: norm });
        this.lastInteraction = performance.now();
    }

    prepareVisemes(text) {
        const sched = buildVisemeSchedule(text, this.prosody);
        this.visemeSchedule = sched.segments;
        // Store for sentence pitch contour detection
        this._lastUtteranceText = text;
        this._lastUtteranceEndsWithQuestion = /[?]$/.test(text.trim()) || /[？]$/.test(text.trim());
    }

    setVisemeDuration(d) {
        this.visemeDuration = Number.isFinite(d) && d >= 0 ? d : 0;
    }

    // Measured from the rendered sentence, not guessed from punctuation.
    // Prosody for the next sentence usually arrives while the previous one is
    // still speaking, so this only stores it; prepareVisemes applies it to the
    // sentence it is actually given instead of re-timing the one already
    // scheduled. A sentence that was prepared but has not started speaking is
    // the only one safe to refresh in place.
    setProsody(p) {
        this.prosody = p || null;
        if (!this.speaking && this.visemeSchedule && this._lastUtteranceText) {
            this.prepareVisemes(this._lastUtteranceText);
        }
    }

    setSpeaking(s) {
        const was = this.speaking;
        this.speaking = s;
        if (s) {
            this.lastInteraction = performance.now();
            this.lipSyncRelease.remainingMs = 0; // Cancel any pending release
            this._lipSilentSec = 0;
        }
        if (!s && was) {
            // Reliable utterance-end close: arm the per-vowel release from
            // the weights last written, even if no inactive frame ran yet.
            // (Previously this only worked if an active frame happened to
            // run immediately before the end.)
            this.lipSyncRelease.remainingMs = LIP_RELEASE_DURATION_MS;
            let maxW = 0;
            if (this._lipWeights) {
                for (const bs of Object.values(VOWEL_MAP)) {
                    if ((this._lipWeights[bs] || 0) > maxW) maxW = this._lipWeights[bs];
                }
            }
            this.lipSyncRelease.lastForcedValue = maxW;
            this.visemeSchedule = null;
            this.visemeDuration = 0;
            // Don't reset vowels immediately — let smoothstep release handle
            // fade-out. Emotion decay is frame-driven in _updateExpressions
            // and resumes now that speaking has ended.
        }
    }

    setStatus(status) {
        this.agentStatus = status || 'idle';
        if (status !== 'idle') this.lastInteraction = performance.now();
    }

    // Turn-taking choreography. The backend owns the phase; this method only
    // maps it to posture, breath and gaze, so text and expression cannot fight.
    setPhase(phase) {
        const next = ['wake', 'listening', 'thinking', 'speaking', 'interrupted', 'idle'].includes(phase)
            ? phase : 'idle';
        if (this.phase === next) return;
        this.phase = next;
        if (next !== 'thinking') this._thinkingGlanceUntil = 0;
        this.lastInteraction = performance.now();

        if (next === 'thinking' || next === 'listening') this.agentStatus = next;
        switch (next) {
            case 'listening':
            case 'wake':
                this.gazeWander = 0;
                this.breathScale = 1.15;
                this.headSpring.targetPitch += 0.03; // lean in
                break;
            case 'thinking':
                // Signature beat: before answering, she looks toward the work
                // you were doing (keyboard side), then returns to you.
                this.gazeWander = 0;
                this.gazePoint.set(
                    this.defaultLookAt.x - 0.45,
                    this.defaultLookAt.y + 0.05,
                    this.defaultLookAt.z
                );
                this._thinkingGlanceUntil = performance.now() + 450;
                this.breathScale = 0.9;
                break;
            case 'speaking':
                this.gazeWander = 0;
                this.breathScale = 1.25;
                break;
            case 'interrupted':
                this.gazeWander = 0;
                this.headSpring.targetYaw += 0.08; // small recoil
                this.headSpring.targetPitch -= 0.04;
                break;
            default:
                this.gazeWander = 0;
                this.breathScale = 1;
                this.agentStatus = 'idle';
                break;
        }
    }

    setUserSpeaking(b) {
        this.userSpeaking = !!b;
        if (this.userSpeaking) {
            this.gazeWander = 0;
            this.breathScale = 1.1;
        }
    }

    setUserTyping(b) {
        this.userTyping = !!b;
        if (b) this.lastInteraction = performance.now();
    }

    notifyUserPresent() {
        this.userPresent = true;
        this.lastInteraction = performance.now();
    }

    // ── Explicit Action Mode ──
    // Physical actions (jump/wave/clap/spin/backflip/bow/walk/run/dance/
    // stepback) run through the action manager below: VRMA clips crossfade
    // on the mixer with a procedural fallback, or fully procedural motion
    // on the root/bones. Legacy emotion names (smile/nod/headshake/…)
    // keep the motion3-parameter path they had before.
    performAction(action, duration, opts) {
        if (!action) return false;
        const source = opts && opts.source ? opts.source : 'explicit';
        const canonical = resolveActionName(action);
        if (canonical) {
            return this._startAction(canonical, { source, duration });
        }

        const act = action.toLowerCase().trim();
        const ACTION_EMOTIONS = {
            smile: { emotion: 'happy', intensity: 0.85 },
            happy: { emotion: 'happy', intensity: 1.0 },
            sad: { emotion: 'sad', intensity: 0.9 },
            flustered: { emotion: 'shy', intensity: 0.95 },
            blushing: { emotion: 'shy', intensity: 1.0 },
            blush: { emotion: 'shy', intensity: 1.0 },
            pouting: { emotion: 'frustrated', intensity: 0.9 },
            crying: { emotion: 'sad', intensity: 1.0 },
            depression: { emotion: 'sad', intensity: 0.8 },
            angry: { emotion: 'angry', intensity: 0.95 },
            surprised: { emotion: 'surprised', intensity: 0.9 },
            thinking: { emotion: 'think', intensity: 0.85 },
            nod: { emotion: 'calm', intensity: 0.7 },
            headshake: { emotion: 'skeptical', intensity: 0.75 },
        };

        const cfg = ACTION_EMOTIONS[act] || { emotion: 'neutral', intensity: 0.7 };
        this._setEmotion(cfg.emotion, cfg.intensity);

        const ok = this.playMotionByName(act, false);
        if (!ok) {
            console.log(`[VRM] Action ${act} mapped to emotion ${cfg.emotion} (no motion clip match)`);
        }
        this.lastInteraction = performance.now();
        return true;
    }

    // ── Action manager ──
    // One action at a time (a second trigger is dropped, never blended or
    // popped over the first). Explicit backend actions bypass cooldowns;
    // emotion-triggered micro-actions never do. All timing runs on
    // _actionTime (frame dt), so hidden tabs cannot expire cooldowns.
    _startAction(canonical, opts) {
        const def = ACTION_DEFS[canonical];
        if (!def || !this.vrm || !this.vrmGroup) return false;
        if (this._currentAction || this.dancing) return false;
        if (canonical === 'backflip' && this.reducedMotion) {
            console.log('[VRM] backflip skipped (prefers-reduced-motion)');
            return false;
        }
        const source = opts && opts.source ? opts.source : 'explicit';
        if (!source || source === 'emotion') {
            if (!tryAcquireAction(this._actionCooldowns, canonical, this._actionTime, def.cooldownSec, false)) return false;
        } else {
            tryAcquireAction(this._actionCooldowns, canonical, this._actionTime, def.cooldownSec, true);
        }
        if (this.motionPlaying) this.stopMotion();

        const requested = opts && Number.isFinite(opts.duration) && opts.duration > 0 ? opts.duration : null;
        const state = {
            name: canonical, def, source,
            t: 0, phase: 'pending',
            kind: def.procedural || 'clipPending',
            dur: def.durationSec || 0,
            loop: !!(def.clip && (canonical === 'walk' || canonical === 'run')),
            intensity: opts && Number.isFinite(opts.intensity) ? opts.intensity : 1,
            clipAction: null, baseQuats: null, prevBob: 0, endT: 0, flipStart: def.flipStartSec || 0, flipDur: def.flipDurSec || 1.15,
            requestedDuration: requested,
        };
        if (state.loop) state.dur = Math.min(8, Math.max(1.5, requested || def.durationSec || 3.5));
        if (canonical === 'dance') state.dur = Math.min(30, Math.max(2, requested || def.durationSec || 8));
        this._currentAction = state;

        if (def.emotion) this._setEmotion(def.emotion, def.emotionIntensity);
        this.lastInteraction = performance.now();
        console.log(`[VRM] Action ${canonical} (${source}, kind=${state.kind})`);

        if (state.kind !== 'clipPending') state.phase = 'active';
        if (state.kind === 'clipPending') {
            this._loadVrmaClip(def.clip, def.stripHipsTranslation).then((clip) => {
                if (this._currentAction !== state) return;
                if (clip) this._beginClipAction(state, clip);
                else this._beginProceduralFallback(state);
            });
        } else if (state.kind === 'dance') {
            this._beginDance(state.dur);
        } else {
            this._captureActionBases(state);
        }
        return true;
    }

    _beginProceduralFallback(state) {
        const fb = state.def.fallback;
        if (!fb) { this._currentAction = null; return; }
        state.kind = fb;
        state.phase = 'active';
        state.loop = false;
        state.dur = fb === 'locomotion' ? state.dur
            : fb === 'hop' ? 0.85
            : fb === 'backflip' ? (state.flipStart + state.flipDur + 0.35)
            : fb === 'wave' ? 2.0
            : fb === 'clap' ? 1.8 : 1.5;
        this._captureActionBases(state);
        console.log(`[VRM] Action ${state.name}: clip unavailable, procedural fallback ${fb}`);
    }

    _beginDance(duration) {
        this.dancing = true;
        this.danceTime = 0;
        this.danceDuration = duration || 8;
        this.danceHipsBaseY = null;
    }

    // Base quats for bones the mixer does not drive (arms in the idle clip):
    // procedural arm poses are applied as base*offset each frame, so they
    // can neither accumulate nor drift, and release exactly to base.
    _captureActionBases(state) {
        this._idleEnsureCache();
        state.baseQuats = {};
        const names = ['leftShoulder', 'rightShoulder', 'leftUpperArm', 'rightUpperArm', 'leftLowerArm', 'rightLowerArm', 'leftHand', 'rightHand'];
        for (const name of names) {
            const node = this._idleBones?.[name];
            if (!node) continue;
            const base = this._idleBaseQuats?.[name];
            state.baseQuats[name] = base ? base.clone() : node.quaternion.clone();
        }
    }

    _getVrmaLoader() {
        if (!this._vrmaLoader) {
            const loader = new GLTFLoader();
            loader.register((parser) => new VRMLoaderPlugin(parser));
            loader.register((parser) => new VRMAnimationLoaderPlugin(parser));
            this._vrmaLoader = loader;
        }
        return this._vrmaLoader;
    }

    _loadVrmaClip(url, stripHipsTranslation) {
        const key = `${url}|${stripHipsTranslation ? 'nohips' : 'full'}`;
        const cached = this._vrmaClipCache.get(key);
        if (cached) return cached;
        const promise = this._getVrmaLoader().loadAsync(url)
            .then((gltf) => {
                const anims = gltf?.userData?.vrmAnimations;
                if (!anims || anims.length === 0) throw new Error('no VRM animations');
                const clip = createVRMAnimationClip(anims[0], this.vrm);
                if (stripHipsTranslation) {
                    // March in place: keep the walk cycle, drop root travel.
                    clip.tracks = clip.tracks.filter((t) => !t.name.endsWith('.position'));
                }
                return clip;
            })
            .catch((e) => {
                console.warn(`[VRM] VRMA clip unavailable (${url}), will use procedural fallback:`, e);
                this._vrmaClipCache.delete(key);
                return null;
            });
        this._vrmaClipCache.set(key, promise);
        return promise;
    }

    _beginClipAction(state, clip) {
        if (!this.mixer) { this._beginProceduralFallback(state); return; }
        const action = this.mixer.clipAction(clip);
        this._actionDrivenNodes = new Set();
        for (const track of clip.tracks) {
            this._actionDrivenNodes.add(track.name.slice(0, track.name.lastIndexOf('.')));
        }
        action.setLoop(state.loop ? THREE.LoopRepeat : THREE.LoopOnce, Infinity);
        action.clampWhenFinished = !state.loop;
        if (state.def.timeScale) action.timeScale = state.def.timeScale;
        if (this._idleAction) this._idleAction.fadeOut(0.3);
        action.reset();
        action.fadeIn(0.3);
        action.play();
        state.clipAction = action;
        state.clip = clip;
        state.phase = 'active';
        state.kind = 'clip';
        if (!state.loop) state.dur = clip.duration / (state.def.timeScale || 1);
    }

    _onMixerFinished(e) {
        const state = this._currentAction;
        if (!state || state.kind !== 'clip' || state.phase !== 'active' || state.loop) return;
        if (e && e.action && state.clipAction && e.action !== state.clipAction) return;
        this._finishClipAction(state);
    }

    _finishClipAction(state) {
        if (!state || state.phase !== 'active') return;
        state.phase = 'ending';
        state.endT = 0;
        this._beginArmSettle();
        if (state.clipAction) state.clipAction.fadeOut(0.35);
        if (this._idleAction) { this._idleAction.reset(); this._idleAction.fadeIn(0.35); this._idleAction.play(); }
    }

    // After a clip (or the procedural dance) releases the arms, slerp them
    // from wherever they are back to the authored idle base over 0.35s so
    // the hand-off is invisible, then leave them exactly at base.
    _beginArmSettle() {
        this._idleEnsureCache();
        const from = {};
        const names = ['leftShoulder', 'rightShoulder', 'leftUpperArm', 'rightUpperArm', 'leftLowerArm', 'rightLowerArm', 'leftHand', 'rightHand'];
        for (const name of names) {
            const node = this._idleBones?.[name];
            if (node) from[name] = node.quaternion.clone();
        }
        this._armSettle = { from, t: 0, dur: 0.35 };
    }

    _restoreArmBases() {
        this._idleEnsureCache();
        for (const name of Object.keys(this._armSettle?.from || {})) {
            const node = this._idleBones?.[name];
            const base = this._idleBaseQuats?.[name];
            if (node && base) node.quaternion.copy(base);
        }
    }

    _updateArmSettle(delta) {
        const settle = this._armSettle;
        if (!settle) return;
        settle.t += delta;
        const p = Math.min(1, settle.t / settle.dur);
        const eased = this._smoothstep(p);
        this._idleEnsureCache();
        for (const name of Object.keys(settle.from)) {
            const node = this._idleBones?.[name];
            const base = this._idleBaseQuats?.[name];
            if (node && base) node.quaternion.slerpQuaternions(settle.from[name], base, eased);
        }
        if (p >= 1) {
            this._restoreArmBases();
            this._armSettle = null;
        }
    }

    _resetRoot() {
        const r = this._rootBase;
        if (!r || !this.vrmGroup) return;
        this.vrmGroup.position.set(r.x, r.y, r.z);
        this.vrmGroup.rotation.set(r.rx, r.ry, r.rz);
    }

    _endAction(state) {
        // Final frame at envelope 0, then exact base restoration.
        this._applyProceduralAction(state, state.dur);
        this._resetRoot();
        if (state.baseQuats) {
            this._idleEnsureCache();
            for (const name of Object.keys(state.baseQuats)) {
                const node = this._idleBones?.[name];
                if (node) node.quaternion.copy(state.baseQuats[name]);
            }
        }
        if (state.name === 'dance') { this.dancing = false; this.danceHipsBaseY = null; }
        this._currentAction = null;
    }

    _applyActionBone(state, name, x, y, z, capturBase) {
        const node = this._idleBones?.[name];
        if (!node) return;
        _idleEuler.set(x, y, z);
        _idleQuat.setFromEuler(_idleEuler);
        if (capturBase && state.baseQuats?.[name]) node.quaternion.copy(state.baseQuats[name]);
        node.quaternion.multiply(_idleQuat);
    }

    // Procedural action poses, applied after mixer+idle+dance each frame.
    // Bones the idle clip drives are offset on top (mixer rewrites them
    // next frame); bones it does not (arms) are set from captured bases.
    _applyProceduralAction(state, t) {
        const r = this._rootBase;
        const kind = state.kind;
        const dur = state.dur || 1;
        if (kind === 'clip') {
            if (state.name === 'backflip') {
                this.vrmGroup.rotation.x = r.rx + backflipPitchAt(t, state.flipStart, state.flipDur);
            }
            if (state.loop) {
                const loco = state.def.locomotion || {};
                this.vrmGroup.rotation.y = r.ry + facingYawAt(t, dur, loco.turnRad || 0);
            }
            return;
        }
        if (kind === 'spin') {
            this.vrmGroup.rotation.y = r.ry + spinAngleAt(t, dur, this.reducedMotion);
            return;
        }
        if (kind === 'backflip') {
            this.vrmGroup.rotation.x = r.rx + backflipPitchAt(t, state.flipStart, state.flipDur);
            this.vrmGroup.position.y = r.y + hopHeightAt(Math.min(Math.max(t - state.flipStart, 0), state.flipDur), state.flipDur) * 0.14 * (this.reducedMotion ? 0 : 1);
            return;
        }
        if (kind === 'hop') {
            const hgt = hopHeightAt(t, dur) * (this.reducedMotion ? 0.3 : 1);
            this.vrmGroup.position.y = r.y + hgt * 0.16;
            const env = smoothEnvelope(t, dur);
            this._applyActionBone(state, 'leftUpperLeg', -0.45 * env, 0, 0, false);
            this._applyActionBone(state, 'rightUpperLeg', -0.3 * env, 0, 0, false);
            this._applyActionBone(state, 'leftLowerLeg', 0.6 * env, 0, 0, false);
            this._applyActionBone(state, 'rightLowerLeg', 0.45 * env, 0, 0, false);
            this._applyActionBone(state, 'leftUpperArm', -0.5 * env, 0, -0.25 * env, true);
            this._applyActionBone(state, 'rightUpperArm', -0.5 * env, 0, 0.25 * env, true);
            return;
        }
        if (kind === 'bow') {
            const env = smoothEnvelope(t, dur);
            this._applyActionBone(state, 'spine', 0.38 * env, 0, 0, false);
            this._applyActionBone(state, 'chest', 0.18 * env, 0, 0, false);
            this._applyActionBone(state, 'neck', 0.1 * env, 0, 0, false);
            this._applyActionBone(state, 'head', 0.22 * env, 0, 0, false);
            this._applyActionBone(state, 'leftUpperArm', 0.12 * env, 0, -0.06 * env, true);
            this._applyActionBone(state, 'rightUpperArm', 0.12 * env, 0, 0.06 * env, true);
            return;
        }
        if (kind === 'stepback') {
            const env = smoothEnvelope(t, dur);
            const k = Math.max(0.5, state.intensity || 1);
            this.vrmGroup.position.z = r.z - 0.07 * env * k;
            this.vrmGroup.position.y = r.y + (this.reducedMotion ? 0 : 0.025 * Math.sin(Math.min(1, t / dur) * Math.PI));
            this._applyActionBone(state, 'spine', -0.06 * env, 0, 0, false);
            this._applyActionBone(state, 'head', -0.05 * env, 0, 0, false);
            return;
        }
        if (kind === 'wave') {
            const env = smoothEnvelope(t, dur);
            this._applyActionBone(state, 'rightShoulder', 0, 0, 0.25 * env, true);
            this._applyActionBone(state, 'rightUpperArm', -0.15 * env, 0, 2.25 * env, true);
            this._applyActionBone(state, 'rightLowerArm', 0, 0, (0.3 + 0.28 * Math.sin(t * 11)) * env, true);
            this._applyActionBone(state, 'head', 0, 0, 0.05 * env, false);
            return;
        }
        if (kind === 'clap') {
            const env = smoothEnvelope(t, dur);
            const beat = Math.sin(t * 10);
            this._applyActionBone(state, 'leftUpperArm', -1.05 * env, 0, 0.35 * env, true);
            this._applyActionBone(state, 'rightUpperArm', -1.05 * env, 0, -0.35 * env, true);
            this._applyActionBone(state, 'leftLowerArm', (-0.35 + 0.22 * beat) * env, 0, (-0.3 - 0.18 * beat) * env, true);
            this._applyActionBone(state, 'rightLowerArm', (-0.35 + 0.22 * beat) * env, 0, (0.3 + 0.18 * beat) * env, true);
            this._applyActionBone(state, 'head', 0.03 * env, 0, 0, false);
            return;
        }
        if (kind === 'locomotion') {
            const loco = state.def.locomotion || {};
            const run = !!loco.run;
            const freq = run ? 11 : 7.5; // rad/s gait phase
            const pose = locomotionPoseAt(t * freq, run, this._locoPose);
            // Envelope to exactly 0 at both ends: gait phase at t=dur is
            // arbitrary, so without this the legs would pop on release.
            const amp = (this.reducedMotion ? 0.35 : 1) * smoothEnvelope(t, dur);
            this._applyActionBone(state, 'leftUpperLeg', pose.leftLegPitch * amp, 0, 0, false);
            this._applyActionBone(state, 'rightUpperLeg', pose.rightLegPitch * amp, 0, 0, false);
            this._applyActionBone(state, 'leftLowerLeg', pose.leftKneePitch * amp, 0, 0, false);
            this._applyActionBone(state, 'rightLowerLeg', pose.rightKneePitch * amp, 0, 0, false);
            this._applyActionBone(state, 'leftFoot', pose.leftFootPitch * amp, 0, 0, false);
            this._applyActionBone(state, 'rightFoot', pose.rightFootPitch * amp, 0, 0, false);
            this._applyActionBone(state, 'leftUpperArm', pose.leftArmPitch * amp, 0, -0.08 * amp, true);
            this._applyActionBone(state, 'rightUpperArm', pose.rightArmPitch * amp, 0, 0.08 * amp, true);
            this._applyActionBone(state, 'leftLowerArm', -0.25 * amp, 0, 0, true);
            this._applyActionBone(state, 'rightLowerArm', -0.25 * amp, 0, 0, true);
            this._applyActionBone(state, 'spine', 0.07 * amp, 0, 0, false);
            // Hips bob as a telescoping delta: mixer writes hips Y afresh
            // every frame, so adding (bob - prevBob) lands exactly back on
            // the clip pose when the envelope returns to 0 at the end.
            const hips = this._idleBones?.hips;
            const bob = pose.bob * amp;
            if (hips) hips.position.y += bob - state.prevBob;
            state.prevBob = bob;
            this.vrmGroup.rotation.y = r.ry + facingYawAt(t, dur, loco.turnRad || 0);
            return;
        }
        // 'dance' is applied by _updateDance; nothing extra here.
    }

    _updateActions(delta) {
        this._actionTime += delta;
        this._updateArmSettle(delta);
        const state = this._currentAction;
        if (!state) return;
        if (state.phase === 'pending') return; // waiting on a clip load; idle keeps playing

        if (state.name === 'dance' && state.kind === 'dance') {
            if (!this.dancing) {
                this._beginArmSettle();
                this._currentAction = null;
            }
            return;
        }

        if (state.phase === 'ending') {
            state.endT += delta;
            if (state.endT >= 0.35) {
                if (state.clipAction) state.clipAction.stop();
                this._actionDrivenNodes.clear();
                this._restoreArmBases();
                this._resetRoot();
                this._currentAction = null;
            }
            return;
        }

        state.t += delta;
        if (state.kind === 'clip') {
            this._applyProceduralAction(state, state.t);
            // Safety net behind the mixer 'finished' event (one-shots) and
            // the duration stop (looped walk/run).
            if ((state.loop && state.t >= state.dur) || (!state.loop && state.t >= state.dur + 0.6)) {
                this._finishClipAction(state);
            }
            return;
        }
        if (state.t >= state.dur) {
            this._endAction(state);
            return;
        }
        this._applyProceduralAction(state, state.t);
    }

    // ── Dance Mode ──
    // Drives the 3D humanoid bones rhythmically. The bundled .motion3.json is a
    // Live2D parameter file — applied to VRM blendshapes it produces no visible
    // body motion, so we dance procedurally to guarantee she actually moves.
    // No MotionPack clip is a dance loop (see ACTION_DEFS in utils.js), so
    // the procedural dance stays the dance. Routed through _startAction.
    dance(duration) {
        return this._startAction('dance', { source: 'explicit', duration });
    }

    _updateDance(elapsed, delta) {
        if (!this.dancing || !this.vrm?.humanoid) return;
        this.danceTime += delta;
        const h = this.vrm.humanoid;
        const beat = this.danceTime * 6 * Math.PI * 2; // 6 beats/sec
        const bone = (name) => h.getNormalizedBoneNode(name);

        // Hips: bounce + sway
        const hips = bone('hips');
        if (hips) {
            if (this.danceHipsBaseY === null) this.danceHipsBaseY = hips.position.y;
            hips.position.y = this.danceHipsBaseY + Math.abs(Math.sin(beat / 2)) * 0.03
                + Math.sin(beat / 4) * 0.008;
            hips.rotation.z = Math.sin(beat / 2) * 0.09;
            hips.rotation.y = Math.sin(beat / 4) * 0.05;
        }
        // Spine & chest sway opposite the hips
        const spine = bone('spine');
        if (spine) spine.rotation.z = -Math.sin(beat / 2) * 0.06;
        const chest = bone('chest');
        if (chest) chest.rotation.z = Math.sin(beat / 2) * 0.03;

        // Arms pump on the beat
        const lu = bone('leftUpperArm');
        if (lu) {
            lu.rotation.z = -1.15 + Math.sin(beat) * 0.35;
            lu.rotation.x = Math.sin(beat / 2) * 0.2;
        }
        const ru = bone('rightUpperArm');
        if (ru) {
            ru.rotation.z = 1.15 + Math.sin(beat + Math.PI) * 0.35;
            ru.rotation.x = Math.sin(beat / 2 + Math.PI) * 0.2;
        }
        const ll = bone('leftLowerArm');
        if (ll) ll.rotation.x = -0.5 + Math.sin(beat + Math.PI / 2) * 0.35;
        const rl = bone('rightLowerArm');
        if (rl) rl.rotation.x = -0.5 + Math.sin(beat + Math.PI * 1.5) * 0.35;

        // Head bob
        const head = bone('head');
        if (head) {
            head.rotation.z = Math.sin(beat / 2) * 0.05;
            head.rotation.x = Math.sin(beat) * 0.03;
        }

        // End of dance — return to idle. The excited emotion decays to
        // neutral on its own hold timer; _updateActions settles the arms.
        if (this.danceTime >= this.danceDuration) {
            this.dancing = false;
            this.danceHipsBaseY = null;
        }
    }

    // ── Procedural Idle Layer ──
    // Additive small-angle quaternion offsets applied AFTER mixer.update()
    // (and after _updateMotion3) each frame, so every clip still reads
    // underneath. Mixer-driven bones were just written by the clip, so the
    // offset multiplies straight on top. Bones the mixer does not drive
    // (shoulders/arms/hands — stripped from the VRMA at load) are first
    // restored to the base quaternion captured from those stripped tracks,
    // so offsets can never integrate into drift between frames. Bone nodes
    // and temp quaternions are cached/reused: no per-frame allocation.
    _idleEnsureCache() {
        if (this._idleBones) return;
        const h = this.vrm.humanoid;
        const names = ['hips', 'spine', 'chest', 'upperChest', 'neck', 'head',
            'leftShoulder', 'rightShoulder', 'leftUpperArm', 'rightUpperArm',
            'leftLowerArm', 'rightLowerArm', 'leftHand', 'rightHand',
            'leftUpperLeg', 'rightUpperLeg', 'leftLowerLeg', 'rightLowerLeg',
            'leftFoot', 'rightFoot'];
        const bones = {};
        for (const name of names) {
            const node = h.getNormalizedBoneNode(name);
            if (node) bones[name] = node;
        }
        this._idleBones = bones;
        if (!this._idleDriven) this._idleDriven = new Set();
        if (!this._idleBaseQuats) this._idleBaseQuats = {};
        // Fallback only (no VRMA base captured): snapshot the current pose.
        for (const name of names) {
            const node = bones[name];
            if (node && !this._idleDriven.has(node.name) && !this._idleBaseQuats[name]) {
                this._idleBaseQuats[name] = node.quaternion.clone();
            }
        }
    }

    _applyIdleBone(name, x, y, z, axis, angle) {
        const node = this._idleBones?.[name];
        if (!node) return;
        // Restore the authored base only on bones nothing is driving right
        // now: not the idle clip, and not an active action clip (its arms
        // must read cleanly under the reduced idle sway).
        const drivenNow = this._idleDriven.has(node.name)
            || (this._currentAction && this._actionDrivenNodes.has(node.name));
        if (!drivenNow) {
            const base = this._idleBaseQuats?.[name];
            if (base) node.quaternion.copy(base);
        }
        _idleEuler.set(x, y, z);
        _idleQuat.setFromEuler(_idleEuler);
        node.quaternion.multiply(_idleQuat);
        if (axis && angle) {
            _idleQuat.setFromAxisAngle(axis, angle);
            node.quaternion.multiply(_idleQuat);
        }
    }

    // Measure palm twist / elbow bend / finger curl axes from the model's
    // own rest geometry (called lazily on first idle update). Palm normal
    // is cross(fingerDir, thumbDir) at the hand, flipped to face forward;
    // twist is the signed angle from that normal to inward (toward the
    // midline) around the arm axis. Curl axes rotate each fingertip toward
    // the palm. Everything degrades to no-ops when bones are missing.
    _measureHands() {
        if (this._handMeasure) return;
        this._handMeasure = { twist: {}, elbow: {}, fingers: [] };
        try {
            const h = this.vrm?.humanoid;
            if (!h) return;
            // Measure in the clip's base (hanging-arm) pose, not the
            // normalized T-pose: at load the normalized rig is a T-pose
            // (identity rotations, arms horizontal), where the palm-twist
            // angle computes to ~0 and bend/curl axes come out wrong.
            // Snapshot current quats, apply base quats, measure, restore.
            const armBoneNames = [];
            for (const side of ['left', 'right']) {
                armBoneNames.push(side + 'UpperArm', side + 'LowerArm', side + 'Hand',
                    side + 'ThumbMetacarpal', side + 'ThumbProximal', side + 'ThumbDistal');
                for (const fn of ['Index', 'Middle', 'Ring', 'Little']) {
                    armBoneNames.push(side + fn + 'Proximal', side + fn + 'Intermediate', side + fn + 'Distal');
                }
            }
            const savedQuats = [];
            for (const name of armBoneNames) {
                const n = h.getNormalizedBoneNode(name);
                if (!n) continue;
                savedQuats.push([n, n.quaternion.clone()]);
                const base = this._idleBaseQuats?.[name];
                if (base) n.quaternion.copy(base);
            }
            this.vrm.scene.updateMatrixWorld(true);
            const V = THREE.Vector3;
            const wp = (n) => n ? n.getWorldPosition(new V()) : null;
            const wqi = (n) => n ? n.getWorldQuaternion(new THREE.Quaternion()).invert() : null;
            const hips = h.getNormalizedBoneNode('hips');
            const fwd = new V(0, 0, 1);
            if (hips) fwd.applyQuaternion(wq(hips));
            const hipsX = hips ? wp(hips).x : 0;
            for (const side of ['left', 'right']) {
                const upper = h.getNormalizedBoneNode(side + 'UpperArm');
                const fore = h.getNormalizedBoneNode(side + 'LowerArm');
                const hand = h.getNormalizedBoneNode(side + 'Hand');
                const mid = h.getNormalizedBoneNode(side + 'MiddleProximal');
                const thumb = h.getNormalizedBoneNode(side + 'ThumbMetacarpal')
                    || h.getNormalizedBoneNode(side + 'ThumbProximal');
                if (!upper || !fore || !hand || !mid || !thumb) continue;
                const handPos = wp(hand);
                const fDir = wp(mid).sub(handPos);
                if (fDir.lengthSq() < 1e-10) continue;
                fDir.normalize();
                const tDir = wp(thumb).sub(handPos);
                if (tDir.lengthSq() < 1e-10) continue;
                tDir.normalize();
                const palmN = new V().crossVectors(fDir, tDir);
                if (palmN.lengthSq() < 1e-10) continue;
                palmN.normalize();
                if (palmN.dot(fwd) < 0) palmN.negate();
                const sideSign = handPos.x - hipsX >= 0 ? 1 : -1;
                const inward = new V(-sideSign, 0, 0);
                const axisW = wp(fore).sub(wp(upper));
                if (axisW.lengthSq() < 1e-10) continue;
                axisW.normalize();
                const sin = new V().crossVectors(palmN, inward).dot(axisW);
                const cos = palmN.dot(inward);
                let ang = Math.atan2(sin, cos) * PALM_TWIST_FRAC;
                ang = Math.max(-PALM_TWIST_MAX, Math.min(PALM_TWIST_MAX, ang));
                const axisLocal = axisW.clone().applyQuaternion(wqi(upper));
                this._handMeasure.twist[side + 'UpperArm'] = { axisLocal, angle: ang };

                const bendAxisW = new V().crossVectors(axisW, fwd);
                if (bendAxisW.lengthSq() > 1e-10) {
                    bendAxisW.normalize();
                    this._handMeasure.elbow[side] = {
                        axisLocal: bendAxisW.applyQuaternion(wqi(fore)),
                        amt: side === 'left' ? ELBOW_BEND_L : ELBOW_BEND_R,
                    };
                }

                const specs = [
                    [side + 'ThumbMetacarpal', side + 'ThumbProximal', THUMB_CURL * 0.7],
                    [side + 'ThumbProximal', side + 'ThumbDistal', THUMB_CURL],
                    [side + 'ThumbDistal', null, THUMB_CURL * 0.8],
                ];
                for (const fn of ['Index', 'Middle', 'Ring', 'Little']) {
                    specs.push([side + fn + 'Proximal', side + fn + 'Intermediate', FINGER_CURL_PROX]);
                    specs.push([side + fn + 'Intermediate', side + fn + 'Distal', FINGER_CURL_MID]);
                    specs.push([side + fn + 'Distal', null, FINGER_CURL_DIST]);
                }
                for (const [boneName, nextName, amt] of specs) {
                    const node = h.getNormalizedBoneNode(boneName);
                    if (!node) continue;
                    const nodePos = wp(node);
                    const nextNode = nextName ? h.getNormalizedBoneNode(nextName) : null;
                    let dirW;
                    if (nextNode) {
                        dirW = wp(nextNode).sub(nodePos);
                    } else {
                        dirW = nodePos.clone().sub(wp(node.parent));
                    }
                    if (dirW.lengthSq() < 1e-10) continue;
                    dirW.normalize();
                    const axisW2 = new V().crossVectors(dirW, palmN.clone().negate());
                    if (axisW2.lengthSq() < 1e-10) continue;
                    axisW2.normalize();
                    this._handMeasure.fingers.push({
                        name: boneName, node,
                        axisLocal: axisW2.applyQuaternion(wqi(node)),
                        amt, base: node.quaternion.clone(),
                        phase: this._handMeasure.fingers.length * 0.7 + (side === 'right' ? 1.3 : 0),
                    });
                }
            }
            for (const [n, q] of savedQuats) n.quaternion.copy(q);
            this.vrm.scene.updateMatrixWorld(true);
        } catch (e) {
            this._handMeasure = { twist: {}, elbow: {}, fingers: [] };
        }
    }

    _applyFingerCurl(m, scale) {
        const node = m.node;
        if (!node) return;
        const drivenNow = this._idleDriven?.has(node.name)
            || (this._currentAction && this._actionDrivenNodes.has(node.name));
        if (drivenNow) return;
        node.quaternion.copy(m.base);
        const amt = m.amt * scale * (1 + 0.10 * Math.sin(this._noiseT * 0.8 + m.phase));
        _idleQuat.setFromAxisAngle(m.axisLocal, amt);
        node.quaternion.multiply(_idleQuat);
    }

    _pickWeightTarget() {
        const side = secureRand() < 0.5 ? -1 : 1;
        this._weightTargetX = side * (0.45 + secureRand() * 0.55) * WEIGHT_SHIFT_X_MAX;
    }

    // Step one arm's lagged springs toward smoothed-noise targets and leave
    // the result in a reused scratch object (read immediately by the caller).
    _stepArmSprings(upper, fore, seed, delta, scale) {
        springStep(upper.pitch,
            proceduralNoise(this._noiseT * 0.53, seed) * ARM_SWAY_PITCH_MAX * scale,
            delta, ARM_SPRING_STIFFNESS, ARM_SPRING_DAMPING, 1);
        springStep(upper.roll,
            proceduralNoise(this._noiseT * 0.47, seed + 1) * ARM_SWAY_ROLL_MAX * scale,
            delta, ARM_SPRING_STIFFNESS, ARM_SPRING_DAMPING, 1);
        springStep(fore.pitch,
            (-upper.pitch.pos * 0.55 + proceduralNoise(this._noiseT * 0.61, seed + 2) * FOREARM_SWAY_MAX) * scale,
            delta, FOREARM_SPRING_STIFFNESS, FOREARM_SPRING_DAMPING, 1);
        springStep(fore.roll,
            proceduralNoise(this._noiseT * 0.5, seed + 3) * FOREARM_SWAY_MAX * 0.6 * scale,
            delta, FOREARM_SPRING_STIFFNESS, FOREARM_SPRING_DAMPING, 1);
        if (!this._armOut) this._armOut = { ux: 0, uz: 0, fx: 0, fz: 0 };
        this._armOut.ux = upper.pitch.pos;
        this._armOut.uz = upper.roll.pos;
        this._armOut.fx = fore.pitch.pos;
        this._armOut.fz = fore.roll.pos;
    }

    _updateIdle(elapsed, delta) {
        if (!this.vrm?.humanoid || !(delta > 0)) return;
        this._idleEnsureCache();
        this._noiseT = (this._noiseT || 0) + delta;

        // Reduced motion scales the whole layer to ~0; locomotion (dance or
        // a playing motion3 clip, which overwrite these bones themselves)
        // scales it down so the clip reads cleanly.
        const locomotion = this.dancing || this.motionPlaying || this._currentAction;
        const scale = this.reducedMotion ? 0
            : locomotion ? IDLE_LOCOMOTION_SCALE
            : this.restMode ? IDLE_REST_SCALE : 1;

        // Posture-event envelope from the existing idleBehavior timer
        // (set in _updateLife; lags at most one frame, which is inaudible).
        let postureKind = null;
        let postureEnv = 0;
        if (this.idleBehavior && this.idleBehavior.dur > 0) {
            postureKind = this.idleBehavior.kind;
            const p = clamp(this.idleBehaviorT / this.idleBehavior.dur, 0, 1);
            postureEnv = Math.sin(p * Math.PI);
        }

        // Breathing: phase advanced by dt at a slowly varying 12–16/min
        // rate, depth modulated by slow noise + breathScale, with an
        // occasional one-cycle pause.
        const breathRateBpm = BREATH_RATE_MIN_BPM
            + (proceduralNoise(this._noiseT * 0.11, 3) * 0.5 + 0.5)
            * (BREATH_RATE_MAX_BPM - BREATH_RATE_MIN_BPM);
        const prevPhase = this._breathPhase;
        this._breathPhase += delta * (breathRateBpm * Math.PI * 2 / 60);
        if (Math.floor(prevPhase / (Math.PI * 2)) !== Math.floor(this._breathPhase / (Math.PI * 2))) {
            if ((this._breathPauseLeft || 0) > 0) this._breathPauseLeft--;
            else if (secureRand() < BREATH_PAUSE_CHANCE) this._breathPauseLeft = 1;
        }
        let breathAmpMod = BREATH_AMP_MOD_MIN
            + (proceduralNoise(this._noiseT * 0.07, 7) * 0.5 + 0.5)
            * (BREATH_AMP_MOD_MAX - BREATH_AMP_MOD_MIN);
        if ((this._breathPauseLeft || 0) > 0) breathAmpMod *= BREATH_PAUSE_AMP;
        const breath = breathWave(this._breathPhase);
        const bAmp = breathAmpMod * (this.breathScale || 1) * scale;
        const stretch = postureKind === 'spineStretch' ? postureEnv * scale : 0;

        // Weight shift: pick a fresh side every 8–15 s (or on an idleBehavior
        // kick), then ease there over seconds — a shift, never a step.
        this._weightTimer -= delta;
        if (this._weightTimer <= 0 || this._pendingWeightKick) {
            this._pendingWeightKick = false;
            this._weightTimer = this._rand(WEIGHT_SHIFT_MIN_S, WEIGHT_SHIFT_MAX_S);
            this._pickWeightTarget();
        }
        this._weightX = dampStep(this._weightX, this._weightTargetX * scale, delta, WEIGHT_DAMP_LAMBDA);
        const wNorm = clamp(this._weightX / WEIGHT_SHIFT_X_MAX, -1, 1);
        const hips = this._idleBones.hips;
        if (hips) {
            if (this._idleDriven.has(hips.name)) {
                hips.position.x += this._weightX;
            } else {
                if (!this._hipsBasePos) {
                    this._hipsBasePos = { x: hips.position.x, y: hips.position.y, z: hips.position.z };
                }
                hips.position.x = this._hipsBasePos.x + this._weightX;
            }
        }

        // Trunk: breath pitch + stretch on spine/chest, weight yaw with the
        // spine counter-rotating against the hips.
        this._applyIdleBone('hips',
            breath * 0.004 * bAmp,
            wNorm * WEIGHT_HIPS_YAW_MAX,
            wNorm * WEIGHT_HIPS_ROLL_MAX);
        this._applyIdleBone('spine',
            breath * BREATH_SPINE_PITCH_MAX * bAmp - stretch * POSTURE_STRETCH_PITCH_MAX,
            -wNorm * WEIGHT_SPINE_COUNTER_YAW_MAX,
            -wNorm * WEIGHT_HIPS_ROLL_MAX * 0.5);
        this._applyIdleBone('chest',
            breath * BREATH_CHEST_PITCH_MAX * bAmp - stretch * POSTURE_STRETCH_PITCH_MAX * 0.6,
            wNorm * WEIGHT_CHEST_YAW_MAX, 0);

        // Shoulders: breath rise, slow asymmetric sway, shoulder-roll events.
        const shoulderRoll = postureKind === 'shoulderRoll' ? postureEnv * POSTURE_SHOULDER_ROLL_MAX * scale : 0;
        const shoulderPitch = breath * BREATH_SHOULDER_RISE_MAX * bAmp + shoulderRoll;
        this._applyIdleBone('leftShoulder', shoulderPitch, 0,
            proceduralNoise(this._noiseT * 0.41, 13) * SHOULDER_SWAY_MAX * scale);
        this._applyIdleBone('rightShoulder', shoulderPitch, 0,
            proceduralNoise(this._noiseT * 0.43, 17) * SHOULDER_SWAY_MAX * scale);

        // Head micro-motion only: gaze direction itself is owned by
        // _updateGaze (eyes lead) + the critically damped head spring +
        // _updateLife emotion posture, all additive on top of this.
        const headPitchN = proceduralNoise(this._noiseT * 0.31, 41) * 0.004 * scale;
        const headYawN = proceduralNoise(this._noiseT * 0.27, 43) * 0.005 * scale;
        const headRollN = proceduralNoise(this._noiseT * 0.23, 47) * 0.003 * scale;
        this._applyIdleBone('head', headPitchN, headYawN, headRollN);
        this._applyIdleBone('neck', headPitchN * 0.4, headYawN * 0.4, headRollN * 0.4);

        // Arms: relaxation settle + per-arm lagged sway on top of the pose
        // the clip/base quaternion already holds (read at runtime, never a
        // hardcoded arm angle). Forearms follow smaller and later. Palm
        // twist, elbow bend and finger curl are measured from rest geometry
        // (_measureHands) so the hands hang palms-in with relaxed fingers
        // instead of flat-forward mannequin paddles.
        this._measureHands();
        const twistL = this._handMeasure?.twist?.['leftUpperArm'];
        const twistR = this._handMeasure?.twist?.['rightUpperArm'];
        const elbowL = this._handMeasure?.elbow?.['left'];
        const elbowR = this._handMeasure?.elbow?.['right'];
        this._stepArmSprings(this._armSpringL, this._foreSpringL, 11, delta, scale);
        const armL = this._armOut;
        this._applyIdleBone('leftUpperArm',
            ARM_RELAX_PITCH * scale + armL.ux, 0, -ARM_RELAX_DROP_Z * scale - armL.uz,
            twistL?.axisLocal, (twistL?.angle || 0) * scale);
        this._applyIdleBone('leftLowerArm', armL.fx, 0, -armL.fz,
            elbowL?.axisLocal, (elbowL?.amt || 0) * scale);
        this._applyIdleBone('leftHand', 0, 0,
            proceduralNoise(this._noiseT * 0.59, 53) * HAND_SWAY_MAX * scale);

        this._stepArmSprings(this._armSpringR, this._foreSpringR, 23, delta, scale);
        const armR = this._armOut;
        this._applyIdleBone('rightUpperArm',
            ARM_RELAX_PITCH * scale + armR.ux, 0, ARM_RELAX_DROP_Z * scale + armR.uz,
            twistR?.axisLocal, (twistR?.angle || 0) * scale);
        this._applyIdleBone('rightLowerArm', armR.fx, 0, armR.fz,
            elbowR?.axisLocal, (elbowR?.amt || 0) * scale);
        this._applyIdleBone('rightHand', 0, 0,
            proceduralNoise(this._noiseT * 0.57, 59) * HAND_SWAY_MAX * scale);

        if (this._handMeasure?.fingers) {
            for (const m of this._handMeasure.fingers) {
                this._applyFingerCurl(m, scale);
            }
        }
    }

    // ── Procedural Hair Sway ──
    // Adds ambient wind/drift on top of spring bone physics for realistic hair movement
    _updateHairSway(elapsed, delta) {
        if (!this.vrm?.humanoid) return;
        const h = this.vrm.humanoid;

        // Multi-frequency wind layers for organic feel
        const wind1 = Math.sin(elapsed * 0.7) * 0.008;   // Slow, broad sway
        const wind2 = Math.sin(elapsed * 1.3 + 0.5) * 0.004; // Medium flutter
        const wind3 = Math.sin(elapsed * 2.1 + 1.2) * 0.002; // Fast micro-tremor
        const windX = wind1 + wind2 + wind3;
        const windZ = Math.sin(elapsed * 0.9 + 0.8) * 0.005 + Math.sin(elapsed * 1.7) * 0.003;

        // Head movement influence — hair follows head with delay
        const headNode = h.getNormalizedBoneNode('head');
        const headVelX = headNode ? headNode.rotation.y * 0.15 : 0;
        const headVelZ = headNode ? headNode.rotation.x * 0.1 : 0;

        // Apply to hair-related bones
        const hairBones = [
            'leftHair', 'rightHair', 'frontHair', 'backHair',
            // Lower arms deliberately excluded: the procedural idle layer
            // restores them to base each frame, so an accumulating += here
            // would fight it (and drift) instead of swaying.
        ];

        for (const boneName of hairBones) {
            const node = h.getNormalizedBoneNode(boneName);
            if (!node) continue;

            // Hair sway — multiple frequencies + head influence
            const swayX = (windX + headVelX) * (boneName.includes('Hair') ? 1.0 : 0.3);
            const swayZ = (windZ + headVelZ) * (boneName.includes('Hair') ? 0.7 : 0.2);

            node.rotation.x += swayZ;
            node.rotation.z += swayX;
        }

        // Ahoge (antenna hair) — extra bouncy, independent motion
        // The ahoge is typically a child bone of the head
        if (headNode) {
            const ahogeBounce = Math.sin(elapsed * 2.5) * 0.012 + Math.sin(elapsed * 4.1) * 0.006;
            headNode.rotation.x += ahogeBounce * 0.3;
        }
    }

    // ── Speech Body Animation (Phase 3) ──
    // Natural head nods, breathing sync, and body movement during speech
    _updateSpeechBody(delta, elapsed) {
        if (!this.speaking || !this.vrm?.humanoid) return;
        const h = this.vrm.humanoid;

        // RMS amplitude drives speech intensity
        const rms = this._computeRMS();
        const intensity = Math.min(rms * 2, 1); // 0..1 speech intensity

        // Head nod on emphasis (high amplitude = forward nod)
        if (intensity > 0.4) {
            const nodAmount = (intensity - 0.4) * 0.05; // max 0.03 rad
            const head = h.getNormalizedBoneNode('head');
            if (head) head.rotation.x += nodAmount * Math.sin(elapsed * 6);
        }

        // Subtle head tilt on questions (detected by viseme schedule ending)
        const viseme = this.audioPlayer && typeof this.audioPlayer.getVisemeState === 'function'
            ? this.audioPlayer.getVisemeState() : null;
        const phase = viseme ? viseme.phase : (this.visemeDuration > 0
            ? (this.audioPlayer ? this.audioPlayer.getPlayhead() : 0) / this.visemeDuration : 0);
        if (phase > 0.8 && this._lastUtteranceEndsWithQuestion) {
            const head = h.getNormalizedBoneNode('head');
            if (head) head.rotation.z += 0.015 * (phase - 0.8) * 5; // gentle tilt
        }

        // Breathing increases during speech (using air to speak)
        // Already handled by _updateIdle's breathScale — just boost it
        this.breathScale = Math.max(this.breathScale, 1.2);

        // Subtle shoulder lift during louder passages
        if (intensity > 0.3) {
            const lift = (intensity - 0.3) * 0.015;
            const leftShoulder = h.getNormalizedBoneNode('leftShoulder');
            const rightShoulder = h.getNormalizedBoneNode('rightShoulder');
            if (leftShoulder) leftShoulder.rotation.x += lift;
            if (rightShoulder) rightShoulder.rotation.x += lift;
        }

        // Hand gesture during expressive moments (amplitude spikes)
        if (intensity > 0.6) {
            const gesture = Math.sin(elapsed * 4) * 0.015 * (intensity - 0.6);
            const leftHand = h.getNormalizedBoneNode('leftHand');
            const rightHand = h.getNormalizedBoneNode('rightHand');
            if (leftHand) leftHand.rotation.z += gesture;
            if (rightHand) rightHand.rotation.z -= gesture;
        }
    }

    // ── Sentence Pitch Contour (Phase 5) ──
    // Adds natural intonation to head movement based on sentence type
    _updateSentencePitch(delta) {
        if (!this.speaking || !this.vrm?.humanoid) return;

        const viseme = this.audioPlayer && typeof this.audioPlayer.getVisemeState === 'function'
            ? this.audioPlayer.getVisemeState() : null;
        const playhead = this.audioPlayer ? this.audioPlayer.getPlayhead() : 0;
        const phase = viseme ? viseme.phase
            : (this.visemeDuration > 0 ? playhead / this.visemeDuration : 0);

        // Detect sentence type from last prepared text
        const text = this._lastUtteranceText || '';
        const endsWithQuestion = /[?]$/.test(text.trim()) || /[？]$/.test(text.trim());
        const endsWithExclamation = /[!]$/.test(text.trim()) || /[！]$/.test(text.trim());
        const energy = this.prosody ? 0.6 + this.prosody.pitchVariance * 0.8 : 1;

        if (endsWithQuestion) {
            // Questions: head tilts UP at the end
            const rise = Math.max(0, phase - 0.7) / 0.3; // 0..1 in last 30%
            const head = this.vrm.humanoid.getNormalizedBoneNode('head');
            if (head) head.rotation.x -= rise * 0.025 * energy; // pitch up (negative = up)
        } else if (endsWithExclamation) {
            // Exclamations: head lifts with energy
            const lift = Math.max(0, phase - 0.8) / 0.2;
            const head = this.vrm.humanoid.getNormalizedBoneNode('head');
            if (head) head.rotation.x -= lift * 0.02 * energy;
        } else {
            // Statements: head nods down at the end
            const drop = Math.max(0, phase - 0.8) / 0.2;
            const head = this.vrm.humanoid.getNormalizedBoneNode('head');
            if (head) head.rotation.x += drop * 0.015 * energy;
        }
    }

    // ── Gaze Avoidance (Embarrassment/Uncertainty) ──
    // Triggers when AI response contains uncertainty markers ("I'm not sure", "I might be wrong", etc.)
    // Character looks down and to the side briefly, like a person feeling sheepish
    _updateGazeAvoidance(delta) {
        if (!this.vrm?.lookAt) return;

        // Cooldown countdown
        if (this.gazeAvoidCooldown > 0) {
            this.gazeAvoidCooldown -= delta;
        }

        if (this.gazeAvoidActive) {
            this.gazeAvoidTimer += delta;
            const progress = Math.min(1, this.gazeAvoidTimer / this.gazeAvoidDuration);

            // Smooth in-out curve
            const ease = progress < 0.5
                ? 2 * progress * progress
                : 1 - Math.pow(-2 * progress + 2, 2) / 2;

            // Interpolate gaze point toward avoidance target
            if (this.vrm.lookAt.target) {
                this.vrm.lookAt.target.position.lerp(this.gazeAvoidTarget, ease * 0.15);
                this.vrm.lookAt.update(delta);
            }

            // End avoidance
            if (progress >= 1) {
                this.gazeAvoidActive = false;
                this.gazeAvoidTimer = 0;
                this.gazeAvoidCooldown = GAZE_AVOID_COOLDOWN;
            }
        }
    }

    // Public API: call when streaming response contains uncertainty markers
    // (app.js already verified the marker exists, so just trigger)
    setGazeAvoidTrigger() {
        if (!this.vrm?.lookAt || this.gazeAvoidActive || this.gazeAvoidCooldown > 0) return;

        this.gazeAvoidActive = true;
        this.gazeAvoidTimer = 0;
        this.gazeAvoidDuration = GAZE_AVOID_DURATION * (0.7 + secureRand() * 0.6); // 1.05-1.95s

        const side = secureRand() < 0.5 ? -1 : 1;
        const sideBias = GAZE_AVOID_SIDE_BIAS;
        this.gazeAvoidTarget.set(
            this.defaultLookAt.x + side * this._rand(0.3, 0.6) * sideBias,
            this.defaultLookAt.y - this._rand(0.15, 0.35), // look down
            this.defaultLookAt.z
        );

        // No blush preset exists on mai.vrm; embarrassment reads through
        // this gaze aversion plus the shy emotion's posture/gaze offsets.
    }

    // ── Cloth/Ribbon Procedural Physics ──
    // Adds wind-affected micro-movement to accessory bones (ribbons, collars, skirts, etc.)
    _updateClothPhysics(delta, elapsed) {
        if (!this.vrm?.humanoid || this.clothBones.length === 0) return;

        const h = this.vrm.humanoid;

        // Initialize cloth bones on first run (find common accessory bone names)
        if (!this._clothInitialized) {
            this._clothInitialized = true;
            const accessoryBoneNames = [
                'ribbon', 'collar', 'necktie', 'bow', 'scarf',
                'skirt', 'skirtFront', 'skirtBack', 'skirtLeft', 'skirtRight',
                'coat', 'coatTail', 'jacket', 'cape', 'cloak',
                'hairRibbon', 'hairBand', 'hairTail', 'sideTail',
                'apron', 'frill', 'lace', 'ribbonBack', 'ribbonFront',
            ];

            for (const boneName of accessoryBoneNames) {
                const node = h.getNormalizedBoneNode(boneName);
                if (node) {
                    this.clothBones.push({
                        node,
                        boneName,
                        restRot: node.rotation.clone(),
                        restPos: node.position.clone(),
                        velocity: new THREE.Vector3(),
                        angularVelocity: new THREE.Euler(),
                        stiffness: CLOTH_SPRING_STIFFNESS * (0.8 + secureRand() * 0.4), // variance per bone
                        drag: CLOTH_DRAG_COEFF,
                        mass: 0.5 + secureRand() * 0.5, // 0.5-1.0
                    });
                }
            }
            console.log(`[VRM] Cloth physics initialized on ${this.clothBones.length} bones`);
        }

        // Wind simulation
        this.clothWindTime += delta;

        // Base wind (slow, continuous)
        const windX = Math.sin(this.clothWindTime * CLOTH_WIND_BASE_SPEED) * 0.008;
        const windZ = Math.sin(this.clothWindTime * CLOTH_WIND_BASE_SPEED * 1.3 + 0.7) * 0.005;

        // Random gusts
        if (!this.clothGustActive && secureRand() < CLOTH_WIND_GUST_CHANCE) {
            this.clothGustActive = true;
            this.clothGustTimer = CLOTH_WIND_GUST_DURATION;
            this.clothGustDirection.set(
                (secureRand() - 0.5) * 2,
                secureRand() * 0.5,
                (secureRand() - 0.5) * 2
            ).normalize();
        }

        let gustX = 0, gustZ = 0;
        if (this.clothGustActive) {
            this.clothGustTimer -= delta;
            const gustStrength = Math.sin((1 - this.clothGustTimer / CLOTH_WIND_GUST_DURATION) * Math.PI) * 0.02;
            gustX = this.clothGustDirection.x * gustStrength;
            gustZ = this.clothGustDirection.z * gustStrength;
            if (this.clothGustTimer <= 0) {
                this.clothGustActive = false;
            }
        }

        // Head movement influence (cloth follows head with delay)
        const headNode = h.getNormalizedBoneNode('head');
        const headVelX = headNode ? headNode.rotation.y * 0.05 : 0;
        const headVelZ = headNode ? headNode.rotation.x * 0.03 : 0;

        // Apply physics to each cloth bone
        for (const cloth of this.clothBones) {
            const totalWindX = windX + gustX + headVelX;
            const totalWindZ = windZ + gustZ + headVelZ;

            // Spring force toward rest position
            const springForceX = (cloth.restRot.x - cloth.node.rotation.x) * cloth.stiffness;
            const springForceZ = (cloth.restRot.z - cloth.node.rotation.z) * cloth.stiffness;
            const springForceY = (cloth.restRot.y - cloth.node.rotation.y) * cloth.stiffness * 0.5;

            // Wind force (scaled by bone mass)
            const windForceX = totalWindX / cloth.mass;
            const windForceZ = totalWindZ / cloth.mass;

            // Integrate velocity (semi-implicit Euler)
            cloth.angularVelocity.x += (springForceX + windForceX) * delta;
            cloth.angularVelocity.z += (springForceZ + windForceZ) * delta;
            cloth.angularVelocity.y += springForceY * delta;

            // Drag
            cloth.angularVelocity.x *= cloth.drag;
            cloth.angularVelocity.y *= cloth.drag;
            cloth.angularVelocity.z *= cloth.drag;

            // Apply rotation
            cloth.node.rotation.x += cloth.angularVelocity.x * delta;
            cloth.node.rotation.y += cloth.angularVelocity.y * delta;
            cloth.node.rotation.z += cloth.angularVelocity.z * delta;

            // Also apply subtle position sway for hanging items (ribbons, skirt hems)
            if (cloth.boneName.includes('ribbon') || cloth.boneName.includes('skirt') || cloth.boneName.includes('tail')) {
                cloth.velocity.x += (windForceX - cloth.node.position.x) * delta * 2;
                cloth.velocity.z += (windForceZ - cloth.node.position.z) * delta * 2;
                cloth.velocity.x *= 0.95;
                cloth.velocity.z *= 0.95;
                cloth.node.position.x += cloth.velocity.x * delta;
                cloth.node.position.z += cloth.velocity.z * delta;
            }
        }
    }

    // Optional F3 overlay: measured p95 (not a mean), draw calls and GPU memory.
    _updatePerf(elapsed, delta) {
        this.frameSamples.push(delta * 1000);
        if (this.frameSamples.length > 120) this.frameSamples.shift();
        if (!this.debugHudVisible || elapsed - this._lastPerfAt < 0.5) return;
        this._lastPerfAt = elapsed;
        if (!this.debugHud) {
            this.debugHud = document.createElement('div');
            this.debugHud.id = 'mai-perf';
            this.debugHud.style.cssText = 'position:absolute;top:8px;right:8px;padding:4px 8px;'
                + 'background:rgba(12,12,20,.8);color:#a0a0b8;font:11px monospace;'
                + 'border-radius:6px;pointer-events:none;z-index:5;white-space:pre';
            this.container.appendChild(this.debugHud);
        }
        const sorted = this.frameSamples.slice().sort((a, b) => a - b);
        const p95 = sorted[Math.floor(sorted.length * 0.95)] || 0;
        const info = this.renderer.info;
        const tts = this.audioPlayer && this.audioPlayer.stats;
        const ttsLine = tts
            ? `\ntts ${tts.chunks}ch ${tts.seconds.toFixed(1)}s done ${tts.done} gaps ${tts.gaps}`
            : '';
        this.debugHud.textContent = `p95 ${p95.toFixed(1)}ms  draw ${info.render.calls}  tris ${info.render.triangles}\n`
            + `geo ${info.memory.geometries}  tex ${info.memory.textures}  quality ${this.quality}`
            + ttsLine;
    }

    // One motivated light direction; its colour follows the time of day and
    // softens with her mood. This keeps the room coherent without a bloom pass.
    _updateLighting(elapsed) {
        if (!this.keyLight || elapsed - (this._lastLightingAt || 0) < 1) return;
        this._lastLightingAt = elapsed;
        const hour = new Date().getHours();
        const evening = hour < 7 || hour >= 18;
        const sad = this.currentEmotion === 'sad' || this.currentEmotion === 'stressed';
        const bright = this.currentEmotion === 'excited' || this.currentEmotion === 'happy';
        this.keyLight.color.setHex(evening || sad ? 0xffd0a0 : 0xffedda);
        this.keyLight.intensity = sad ? 0.55 : bright ? 0.95 : evening ? 0.65 : 0.85;
        this.ambientLight.intensity = sad ? 0.22 : evening ? 0.26 : 0.30;
    }

    _animate() {
        requestAnimationFrame(() => this._animate());
        if (!this.renderer) return; // Wait for async _init to complete
        // A hidden tab still gets occasional rAF ticks. Skip physics/animation
        // and drop the accumulated clock time so the first visible frame does
        // not integrate seconds of hidden time in one step.
        if (document.hidden) {
            this._wasHidden = true;
            this.clock.getDelta();
            return;
        }
        if (this._wasHidden) {
            this._wasHidden = false;
            this.clock.getDelta();
        }
        const delta = Math.min(this.clock.getDelta(), 0.1);
        const elapsed = this.clock.getElapsedTime();
        this._updatePerf(elapsed, delta);

        if (this.vrm) {
            this._updateLighting(elapsed);
            if (this.mixer) this.mixer.update(delta);
            // Clip layers first (mixer, then motion3 parameters), THEN the
            // additive procedural idle offsets on top, so clips always read.
            // Motion3 also moved here (was last) so its mouth writes cannot
            // reopen the mouth after the lip-sync release has closed it.
            this._updateMotion3(delta);
            this._updateIdle(elapsed, delta);     // additive procedural layer
            this._updateLife(delta, elapsed);     // emotion posture + idleBehavior timer
            this._updateGaze(delta);              // eyes lead; head spring chases
            this._updateGazeAvoidance(delta);     // gaze avoidance (embarrassment)
            this._updateDance(elapsed, delta);      // absolute while dancing; idle layer scaled down
            this._updateActions(delta);             // physical actions on top of mixer/idle/dance

            this.vrm.humanoid?.update();
            // Update spring bones every frame for smooth hair physics
            this.vrm.springBoneManager?.update(delta);

            // Procedural hair sway — adds ambient wind/drift on top of spring physics
            this._updateHairSway(elapsed, delta);

            // Cloth/ribbon physics
            this._updateClothPhysics(delta, elapsed);

            this._updateBlink(delta);
            this._updateExpressions(delta);
            this._updateMicroExpressions(delta);
            this._updateSpontaneousSmile(delta);
            this._updateSpeechBody(delta, elapsed);
            this._updateSentencePitch(delta);
            // Lip sync LAST among expression writers: its utterance-end
            // release/zero is authoritative for the mouth vowels.
            this._updateLipSync(delta);

            this.vrm.expressionManager?.update();
            this.vrm.nodeConstraintManager?.update();
        }

        this.renderer.render(this.scene, this.camera);
    }
}

window.CharacterRenderer = CharacterRenderer;
