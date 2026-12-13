// Utility functions

function escapeHtml(text) {
    const div = document.createElement('div');
    div.textContent = text;
    return div.innerHTML;
}

function renderMarkdown(text) {
    let html = escapeHtml(text);
    // Code blocks
    html = html.replace(/```(\w*)\n([\s\S]*?)```/g, '<pre><code>$2</code></pre>');
    // Inline code
    html = html.replace(/`([^`]+)`/g, '<code>$1</code>');
    // Bold
    html = html.replace(/\*\*(.+?)\*\*/g, '<strong>$1</strong>');
    // Italic
    html = html.replace(/\*(.+?)\*/g, '<em>$1</em>');
    // Line breaks
    html = html.replace(/\n/g, '<br>');
    return html;
}

function debounce(fn, ms) {
    let timer;
    return function (...args) {
        clearTimeout(timer);
        timer = setTimeout(() => fn.apply(this, args), ms);
    };
}

function generateId() {
    if (crypto?.randomUUID) return crypto.randomUUID();
    return Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
}

// ── Prosody-Enhanced Viseme Schedule ──
// Maps spoken text to a normalized (0..1) timeline of mouth shapes with
// natural speech rhythm: punctuation pauses, stress emphasis, breath points.

const VISEME_VOWELS = {
    a: 'aa', e: 'ee', i: 'ih', o: 'oh', u: 'ou',
    à: 'aa', á: 'aa', â: 'aa', ã: 'aa', ä: 'aa', æ: 'aa', å: 'aa',
    è: 'ee', é: 'ee', ê: 'ee', ë: 'ee',
    ì: 'ih', í: 'ih', î: 'ih', ï: 'ih',
    ò: 'oh', ó: 'oh', ô: 'oh', õ: 'oh', ö: 'oh',
    ù: 'ou', ú: 'ou', û: 'ou', ü: 'ou',
};

const isLatinVowel = (ch) => Object.prototype.hasOwnProperty.call(VISEME_VOWELS, ch.toLowerCase());
const isCJK = (ch) => /[一-鿿]/.test(ch);
const isDigit = (ch) => ch >= '0' && ch <= '9';
const isWhitespace = (ch) => /\s/.test(ch);
const isPunctuation = (ch) => /[.,!?;:'"()\-—…、。！？；：""''（）]/.test(ch);
const isSentenceEnd = (ch) => /[.!?。！？]/.test(ch);
const isClauseEnd = (ch) => /[,;:—、；：]/.test(ch);

// Random jitter: ±10% of value for natural rhythm variance
function jitter(val) {
    return val * (0.9 + Math.random() * 0.2);
}

// Returns { segments: [{ t0, t1, viseme, open }] } normalized across 0..1.
// Now with prosody: punctuation pauses, stress emphasis, breath points.
function buildVisemeSchedule(text, prosody = null) {
    if (!text) return { segments: [] };

    // Measured speech features reshape the text-derived rhythm: real pauses
    // stretch silent units, and pitch variance drives how far the mouth opens.
    const pauseScale = prosody
        ? Math.max(0.5, Math.min(2.2, 0.6 + prosody.pauseRatio * 2.0)) : 1;
    const openScale = prosody
        ? Math.max(0.7, Math.min(1.25, 0.8 + prosody.pitchVariance * 0.7)) : 1;

    // Step 1: Build raw units with weights
    const units = [];
    let prevWasSpace = false;

    for (let i = 0; i < text.length; i++) {
        const raw = text[i];
        const ch = raw.toLowerCase();

        if (isWhitespace(ch)) {
            if (!prevWasSpace) {
                units.push({ viseme: null, weight: jitter(0.4 * pauseScale), open: 0.0 });
            }
            prevWasSpace = true;
            continue;
        }
        prevWasSpace = false;

        if (isSentenceEnd(raw)) {
            // Sentence-ending punctuation: longer pause (breath point)
            // Treat an ellipsis as one pause rather than three consecutive
            // breath points, which would make a natural "hmm..." sound oddly
            // stretched during lip-sync.
            if (raw === '.' && i + 1 < text.length && text[i + 1] === '.') {
                while (i + 1 < text.length && text[i + 1] === '.') i++;
            }
            units.push({ viseme: null, weight: jitter(1.8 * pauseScale), open: 0.0 });
        } else if (isClauseEnd(raw)) {
            // Clause boundary: medium pause
            units.push({ viseme: null, weight: jitter(0.9 * pauseScale), open: 0.0 });
        } else if (isLatinVowel(ch)) {
            // Check if this is a stressed syllable (uppercase or start of word)
            const isStressed = raw !== ch || (i > 0 && (text[i-1] === ' ' || text[i-1] === undefined));
            const baseWeight = isStressed ? 2.0 : 1.5;
            units.push({ viseme: VISEME_VOWELS[ch] || 'aa', weight: jitter(baseWeight), open: 1.0 });
        } else if (isCJK(raw)) {
            units.push({ viseme: 'aa', weight: jitter(1.4), open: 1.0 });
        } else if (isDigit(ch)) {
            units.push({ viseme: 'oh', weight: jitter(1.2), open: 0.8 });
        } else {
            units.push({ viseme: null, weight: jitter(0.9), open: 0.15 });
        }
    }

    // Step 2: Add breath points for long sentences (>12 words)
    const wordCount = text.split(/\s+/).filter(w => w.length > 0).length;
    if (wordCount > 12) {
        // Insert a micro-pause at the natural midpoint
        const midIdx = Math.floor(units.length / 2);
        // Find nearest whitespace/punctuation around midpoint
        for (let offset = 0; offset < 10; offset++) {
            const checkIdx = midIdx + offset;
            if (checkIdx < units.length && units[checkIdx].viseme === null) {
                units[checkIdx].weight *= 1.5; // Extend existing pause
                break;
            }
            const checkIdx2 = midIdx - offset;
            if (checkIdx2 >= 0 && units[checkIdx2].viseme === null) {
                units[checkIdx2].weight *= 1.5;
                break;
            }
        }
    }

    // Step 3: Normalize to 0..1 timeline
    const totalWeight = units.reduce((s, u) => s + u.weight, 0) || 1;
    const segments = [];
    let cursor = 0;
    for (const u of units) {
        const dur = u.weight / totalWeight;
        const t0 = cursor;
        const t1 = Math.min(1, cursor + dur);
        segments.push({ t0, t1, viseme: u.viseme, open: Math.min(1, u.open * openScale) });
        cursor = t1;
    }
    if (segments.length > 0) segments[segments.length - 1].t1 = 1.0;

    return { segments };
}

// Find the segment active at normalized phase [0..1].
function visemeSegmentAt(segments, phase) {
    if (!segments || segments.length === 0) return null;
    const p = Math.max(0, Math.min(1, phase));
    for (const s of segments) {
        if (p >= s.t0 && p < s.t1) return s;
    }
    return segments[segments.length - 1];
}

// Smoothstep-style gate: 0 below lo, 1 above hi, smooth between.
function energyGate(value, lo, hi) {
    if (value <= lo) return 0;
    if (value >= hi) return 1;
    const t = (value - lo) / (hi - lo);
    return t * t * (3 - 2 * t);
}

// ── Pure timing helpers for procedural idle + lip-sync (character.js/audio.js) ──
// Frame-rate independent exponential approach. lambda is 1/timeConstant.
function dampStep(current, target, dt, lambda) {
    if (!Number.isFinite(current) || !Number.isFinite(target)) return target;
    if (!(dt > 0) || !(lambda > 0)) return target;
    const t = 1 - Math.exp(-lambda * dt);
    return current + (target - current) * t;
}

// Mouth envelope: fast attack (~30 ms) so lips open with the sound, slower
// release (~120 ms) so they do not flutter shut between syllables. The time
// constants are in milliseconds; the step itself is allocation-free.
function lipEnvelopeStep(current, target, dt, attackMs, releaseMs) {
    const from = Number.isFinite(current) ? current : 0;
    const to = Number.isFinite(target) ? target : 0;
    if (!(dt > 0)) return from;
    const tauMs = to > from ? attackMs : releaseMs;
    if (!(tauMs > 0)) return to;
    const k = 1 - Math.exp(-dt / (tauMs / 1000));
    return from + (to - from) * k;
}

// Layered-sine pseudo-noise in [-1, 1] for slow biological drift (breath
// amplitude, weight sway, arm sway). Deterministic for a given (t, seed) so
// it can be unit-tested for hard bounds; amplitudes chosen by the caller
// (character.js constants) keep every offset small.
function proceduralNoise(t, seed = 0) {
    const s = (Math.sin(t * 0.9 + seed * 1.7)
        + 0.55 * Math.sin(t * 1.9 + seed * 3.1)
        + 0.28 * Math.sin(t * 3.7 + seed * 5.3)) / 1.83;
    return Math.max(-1, Math.min(1, s));
}

// One breath cycle: inhale a little faster than exhale, bounded to [-1, 1].
// `phase` is accumulated by the caller at the (slowly varying) breath rate.
function breathWave(phase) {
    const s = Math.sin(phase);
    const shaped = s >= 0 ? Math.pow(s, 0.85) : -Math.pow(-s, 1.15);
    const layered = shaped + 0.12 * Math.sin(phase * 2 + 0.5);
    return Math.max(-1, Math.min(1, layered / 1.12));
}

// Phase of a viseme schedule on the *audio* clock: elapsed/totalDurations,
// where both come from scheduled PCM (AudioContext timeline), never from
// wall-clock arrival times.
function visemePhaseAtAudioTime(elapsedSec, totalSec) {
    if (!(totalSec > 0) || !Number.isFinite(elapsedSec)) return 0;
    return Math.max(0, Math.min(1, elapsedSec / totalSec));
}

function visemeAtAudioTime(segments, elapsedSec, totalSec) {
    if (!segments || segments.length === 0 || !(totalSec > 0)) return null;
    return visemeSegmentAt(segments, visemePhaseAtAudioTime(elapsedSec, totalSec));
}

// Semi-implicit spring-damper step mutating a reused {pos, vel} state (no
// allocation). With damping = 2*sqrt(stiffness*mass) the step is critically
// damped: it approaches the target as fast as possible without overshoot.
function springStep(state, target, dt, stiffness, damping, mass = 1) {
    if (!state || !(dt > 0)) return state;
    const m = mass > 0 ? mass : 1;
    const accel = (stiffness * (target - state.pos) - damping * state.vel) / m;
    state.vel += accel * dt;
    state.pos += state.vel * dt;
    return state;
}

// ── Emotions + physical actions (pure logic shared with character.js) ──
// mai.vrm's preset expressions are ONLY: happy, angry, sad, relaxed,
// surprised, aa/ih/ou/ee/oh, blink/blinkLeft/blinkRight, neutral. There is
// no blush/think/lookUp preset — entries naming one silently no-op in
// three-vrm, so every combo below is built exclusively from that list and
// buildEmotionTargets re-filters against the presets actually present on
// the loaded model. What a preset cannot say, posture/gaze/lean offsets
// (bones) say instead.
// === BEGIN GENERATED EMOTION_SPEC (source: internal/vrmanim/emotion.go; regenerate: go run ./cmd/emotiongen) ===
const EMOTION_MAP = {
    angry: { expression: [{ name: 'angry', value: 0.65 }], blendDuration: 0.3, holdSec: 4, posture: { pitch: 0.03, yaw: 0, roll: -0.06 }, lean: 0.02, squint: 0.08 },
    calm: { expression: [{ name: 'relaxed', value: 0.5 }], blendDuration: 0.7, holdSec: 4.5, posture: { pitch: 0.01, yaw: 0, roll: 0.01 } },
    excited: { expression: [{ name: 'aa', value: 0.18 }, { name: 'happy', value: 0.45 }, { name: 'surprised', value: 0.5 }], blendDuration: 0.2, holdSec: 3.5, posture: { pitch: -0.05, yaw: 0.02, roll: 0.04 }, lean: -0.03, blinkSuppress: 0.7 },
    flabbergasted: { expression: [{ name: 'aa', value: 0.5 }, { name: 'surprised', value: 0.8 }], blendDuration: 0.18, holdSec: 2.6, posture: { pitch: -0.06, yaw: 0.02, roll: 0.02 }, lean: -0.15, gaze: { x: 0, y: 0.08 }, blinkSuppress: 1 },
    frustrated: { expression: [{ name: 'angry', value: 0.6 }, { name: 'sad', value: 0.15 }], blendDuration: 0.35, holdSec: 4, posture: { pitch: 0.03, yaw: 0, roll: -0.06 }, lean: 0.04, squint: 0.1 },
    happy: { expression: [{ name: 'happy', value: 0.7 }], blendDuration: 0.4, holdSec: 4, posture: { pitch: -0.06, yaw: 0.02, roll: 0.05 }, blinkSuppress: 0.3 },
    neutral: { expression: [{ name: 'neutral', value: 1 }], blendDuration: 0.6, holdSec: Infinity, posture: { pitch: 0, yaw: 0, roll: 0 } },
    relaxed: { expression: [{ name: 'relaxed', value: 0.6 }], blendDuration: 0.5, holdSec: 4, posture: { pitch: 0.04, yaw: 0, roll: 0 }, gaze: { x: 0, y: -0.05 } },
    sad: { expression: [{ name: 'sad', value: 0.65 }], blendDuration: 0.5, holdSec: 4.5, posture: { pitch: 0.07, yaw: -0.02, roll: -0.03 }, lean: 0.03 },
    shock: { expression: [{ name: 'aa', value: 0.5 }, { name: 'surprised', value: 0.9 }], blendDuration: 0.12, holdSec: 1.6, posture: { pitch: -0.1, yaw: 0.01, roll: 0 }, lean: -0.09, blinkSuppress: 1 },
    shy: { expression: [{ name: 'happy', value: 0.32 }, { name: 'relaxed', value: 0.12 }], blendDuration: 0.35, holdSec: 4.5, posture: { pitch: 0.06, yaw: -0.09, roll: -0.07 }, lean: 0.04, gaze: { x: -0.38, y: -0.2 }, squint: 0.3 },
    skeptical: { expression: [{ name: 'sad', value: 0.12 }, { name: 'surprised', value: 0.18 }], blendDuration: 0.35, holdSec: 4, posture: { pitch: -0.02, yaw: 0.05, roll: -0.08 }, lean: -0.01, gaze: { x: 0.14, y: 0.03 }, squint: 0.18 },
    stressed: { expression: [{ name: 'angry', value: 0.5 }, { name: 'sad', value: 0.18 }], blendDuration: 0.35, holdSec: 4, posture: { pitch: 0.04, yaw: 0.01, roll: -0.03 }, lean: 0.02, squint: 0.12 },
    surprised: { expression: [{ name: 'aa', value: 0.15 }, { name: 'surprised', value: 0.8 }], blendDuration: 0.15, holdSec: 2.2, posture: { pitch: -0.08, yaw: 0.03, roll: 0 }, lean: -0.04, blinkSuppress: 1 },
    tease: { expression: [{ name: 'happy', value: 0.4 }, { name: 'relaxed', value: 0.15 }], blendDuration: 0.3, holdSec: 3.5, posture: { pitch: -0.04, yaw: 0.04, roll: 0.07 }, lean: -0.02, gaze: { x: 0.12, y: 0.02 } },
    think: { expression: [{ name: 'surprised', value: 0.18 }], blendDuration: 0.5, holdSec: 4, posture: { pitch: -0.07, yaw: 0.05, roll: 0.07 }, lean: -0.02, gaze: { x: -0.18, y: 0.22 } },
    touched: { expression: [{ name: 'happy', value: 0.5 }, { name: 'relaxed', value: 0.35 }], blendDuration: 0.4, holdSec: 4, posture: { pitch: -0.03, yaw: 0.01, roll: 0.03 }, lean: -0.01 },
};

const EMOTION_ALIASES = {
    afraid: 'shock',
    annoyed: 'frustrated',
    anxious: 'stressed',
    blush: 'shy',
    blushing: 'shy',
    cheerful: 'happy',
    crying: 'sad',
    depressed: 'sad',
    depression: 'sad',
    disbelief: 'flabbergasted',
    embarrassed: 'shy',
    fear: 'shock',
    flustered: 'shy',
    gloomy: 'sad',
    grin: 'excited',
    hmm: 'think',
    joy: 'happy',
    joyful: 'happy',
    peaceful: 'calm',
    pouting: 'frustrated',
    relaxed: 'calm',
    scared: 'shock',
    smile: 'happy',
    stunned: 'flabbergasted',
    thinking: 'think',
    thought: 'think',
    worried: 'stressed',
    worry: 'stressed',
    wow: 'flabbergasted',
};
// === END GENERATED EMOTION_SPEC ===

function resolveEmotionName(name) {
    if (!name || typeof name !== 'string') return null;
    const key = name.toLowerCase().trim();
    if (Object.prototype.hasOwnProperty.call(EMOTION_MAP, key)) return key;
    return Object.prototype.hasOwnProperty.call(EMOTION_ALIASES, key) ? EMOTION_ALIASES[key] : null;
}

// Preset names actually present on a three-vrm expression manager (Map or
// plain-object expressionMap/_expressionMap, a presets collection, or a
// plain name list). Returns a Set; empty when nothing is recognisable.
function availableExpressionNames(em) {
    const out = new Set();
    if (!em) return out;
    const collect = (coll) => {
        if (!coll) return;
        if (Array.isArray(coll)) { for (const k of coll) { if (typeof k === 'string') out.add(k); } return; }
        // Map/Set-like (duck-typed, not instanceof, so cross-realm managers work too)
        if (typeof coll.keys === 'function') {
            try { for (const k of coll.keys()) { if (typeof k === 'string') out.add(k); } return; } catch (e) { /* fall through */ }
        }
        if (typeof coll === 'object') { for (const k of Object.keys(coll)) out.add(k); }
    };
    collect(em.expressionMap);
    collect(em._expressionMap);
    if (out.size === 0) collect(em.presets);
    if (out.size === 0) collect(em.expressionNames);
    return out;
}

// Filtered, intensity-scaled expression targets for one emotion. Names the
// model does not have are dropped (never written); 'aa' is dropped while
// speaking because lip sync is the last writer for the mouth then. An empty
// availableSet (unknown model) trusts the map, which only names presets
// that exist on mai.vrm; a non-empty set is authoritative.
function buildEmotionTargets(canonical, intensity, availableSet, opts) {
    const name = resolveEmotionName(canonical) || 'neutral';
    const def = EMOTION_MAP[name];
    const norm = Math.min(1, Math.max(0, Number.isFinite(intensity) ? intensity : 0.5));
    const speaking = !!(opts && opts.speaking);
    const hasSet = availableSet && typeof availableSet.has === 'function' && availableSet.size > 0;
    const targets = {};
    for (const e of def.expression || []) {
        if (hasSet && !availableSet.has(e.name)) continue;
        if (speaking && e.name === 'aa') continue;
        targets[e.name] = Math.min(1, e.value * norm);
    }
    return {
        emotion: name,
        targets,
        posture: def.posture || { pitch: 0, yaw: 0, roll: 0 },
        lean: def.lean || 0,
        gaze: def.gaze || null,
        blendDuration: def.blendDuration || 0.4,
        holdSec: def.holdSec === undefined ? 4 : def.holdSec,
        intensity: norm,
    };
}

// True once an emotion has been held long enough to decay back to neutral.
function isEmotionDecaying(ageSec, holdSec) {
    return Number.isFinite(holdSec) && ageSec >= holdSec;
}

// Congruent micro-action for an emotion, if any. rand01 in [0,1) makes the
// "occasional" branches deterministic under test. Cooldowns are enforced by
// the caller (character.js action manager), not here.
function emotionMicroAction(canonical, rand01) {
    const r = Number.isFinite(rand01) ? rand01 : 0;
    switch (canonical) {
        case 'surprised':
        case 'shock':
        case 'flabbergasted':
            return 'stepback';
        case 'shy':
            return 'gazeAway';
        case 'happy':
            return r < 0.3 ? 'clap' : null;
        case 'excited':
            return r < 0.5 ? 'clap' : null;
        case 'touched':
            return r < 0.25 ? 'clap' : null;
        default:
            return null;
    }
}

// ── Physical actions ──
// Canonical keys mirror the backend contract (companion.action
// params.action): jump, spin, backflip, wave, clap, walk, run, bow, dance.
// Clip actions crossfade through the three.js mixer; if a clip fails to
// load (the root vrma/ set is not specVersion-tagged and three-vrm v3 may
// reject it) the named procedural fallback runs instead, so an action
// never silently does nothing and never pops. Dance deliberately has no
// clip: no MotionPack file is a dance loop (01 full-body show, 02 greeting
// seated start, 03 peace sign, 04 shoot, 05 spin, 06 model pose, 07 squat)
// — the existing procedural dance is the sensible route.
const ACTION_DEFS = {
    jump:     { clip: '/vrma/Jump.vrma', fallback: 'hop', cooldownSec: 6, emotion: 'excited', emotionIntensity: 0.55 },
    wave:     { clip: '/vrma/Goodbye.vrma', fallback: 'wave', cooldownSec: 10, emotion: 'happy', emotionIntensity: 0.65 },
    clap:     { clip: '/vrma/Clapping.vrma', fallback: 'clap', cooldownSec: 10, emotion: 'happy', emotionIntensity: 0.7 },
    spin:     { procedural: 'spin', durationSec: 1.15, cooldownSec: 8, emotion: 'happy', emotionIntensity: 0.6 },
    backflip: { clip: '/vrma/Jump.vrma', fallback: 'backflip', cooldownSec: 20, emotion: 'excited', emotionIntensity: 0.7, flipStartSec: 0.45, flipDurSec: 1.15 },
    bow:      { procedural: 'bow', durationSec: 1.7, cooldownSec: 8, emotion: 'touched', emotionIntensity: 0.5 },
    dance:    { procedural: 'dance', durationSec: 8, cooldownSec: 15, emotion: 'excited', emotionIntensity: 0.9 },
    walk:     { clip: '/assets/walk-front.vrma', stripHipsTranslation: true, fallback: 'locomotion', durationSec: 3.5, cooldownSec: 6, emotion: 'calm', emotionIntensity: 0.4, locomotion: { run: false, turnRad: 0.55 } },
    run:      { clip: '/assets/walk-front.vrma', stripHipsTranslation: true, fallback: 'locomotion', durationSec: 2.8, cooldownSec: 8, emotion: 'excited', emotionIntensity: 0.5, timeScale: 1.65, locomotion: { run: true, turnRad: 0.4 } },
    stepback: { procedural: 'stepback', durationSec: 0.5, cooldownSec: 4 },
};

const ACTION_ALIASES = {
    goodbye: 'wave', wavehand: 'wave', greeting: 'wave', hello: 'wave', hi: 'wave',
    applause: 'clap', applaud: 'clap',
    flip: 'backflip', somersault: 'backflip',
    twirl: 'spin', turn: 'spin', turnaround: 'spin', rotate: 'spin',
    jog: 'run', sprint: 'run',
    walking: 'walk', running: 'run',
    hop: 'jump', bounce: 'jump',
};

function resolveActionName(name) {
    if (!name || typeof name !== 'string') return null;
    const key = name.toLowerCase().trim().replace(/[\s_-]+/g, '');
    if (Object.prototype.hasOwnProperty.call(ACTION_DEFS, key)) return key;
    return Object.prototype.hasOwnProperty.call(ACTION_ALIASES, key) ? ACTION_ALIASES[key] : null;
}

function easeInOutCubic(t) {
    const p = Math.min(1, Math.max(0, t));
    return p < 0.5 ? 4 * p * p * p : 1 - Math.pow(-2 * p + 2, 3) / 2;
}

// Root yaw for a full 360° spin: 0 → 2π eased, landing facing the camera.
// Reduced motion turns it into a small out-and-back sway (net 0).
function spinAngleAt(tSec, durSec, reducedMotion) {
    const dur = durSec > 0 ? durSec : 1.15;
    const p = Math.min(1, Math.max(0, tSec / dur));
    if (reducedMotion) return 0.35 * Math.sin(p * Math.PI);
    return Math.PI * 2 * easeInOutCubic(p);
}

// Root pitch for a backflip: 0 before the window, a full -2π backward
// rotation inside it, and exactly -2π (≡ upright) after. The caller snaps
// the root back to its base rotation when the action ends, so she always
// lands upright facing forward.
function backflipPitchAt(tSec, startSec, durSec) {
    const dur = durSec > 0 ? durSec : 1.15;
    const p = (tSec - (startSec || 0)) / dur;
    if (p <= 0) return 0;
    if (p >= 1) return -Math.PI * 2;
    return -Math.PI * 2 * easeInOutCubic(p);
}

// 0→1→0 parabola hop height factor.
function hopHeightAt(tSec, durSec) {
    const dur = durSec > 0 ? durSec : 0.8;
    const p = Math.min(1, Math.max(0, tSec / dur));
    return Math.sin(p * Math.PI);
}

// Smooth 0→1→0 envelope (bow, step-back): zero at both ends, so applying
// it to bone/root offsets can never pop on entry or exit.
function smoothEnvelope(tSec, durSec) {
    const dur = durSec > 0 ? durSec : 1;
    const p = Math.min(1, Math.max(0, tSec / dur));
    return Math.sin(p * Math.PI);
}

// Facing turn for locomotion: ease to turnRad in the first quarter, hold,
// ease back to exactly 0 in the last quarter (ends facing the camera).
function facingYawAt(tSec, durSec, turnRad) {
    const dur = durSec > 0 ? durSec : 3;
    const p = Math.min(1, Math.max(0, tSec / dur));
    const edge = 0.25;
    if (p < edge) return turnRad * easeInOutCubic(p / edge);
    if (p > 1 - edge) return turnRad * (1 - easeInOutCubic((p - (1 - edge)) / edge));
    return turnRad;
}

const LOCOMOTION_WALK_LEG_SWING = 0.38;
const LOCOMOTION_RUN_LEG_SWING = 0.55;
const LOCOMOTION_WALK_KNEE_BEND = 0.5;
const LOCOMOTION_RUN_KNEE_BEND = 0.75;
const LOCOMOTION_WALK_BOB = 0.02;
const LOCOMOTION_RUN_BOB = 0.04;
const LOCOMOTION_WALK_ARM_SWING = 0.3;
const LOCOMOTION_RUN_ARM_SWING = 0.45;

// In-place march pose for one gait phase (radians/metres). Writes into the
// caller-supplied reused object — no per-frame allocation. Legs swing in
// opposition (forward = negative pitch, matching the dance/idle sign
// convention), knees bend as the leg swings forward, arms counter-swing.
function locomotionPoseAt(phaseRad, run, out) {
    const legSwing = run ? LOCOMOTION_RUN_LEG_SWING : LOCOMOTION_WALK_LEG_SWING;
    const kneeBend = run ? LOCOMOTION_RUN_KNEE_BEND : LOCOMOTION_WALK_KNEE_BEND;
    const bobAmp = run ? LOCOMOTION_RUN_BOB : LOCOMOTION_WALK_BOB;
    const armSwing = run ? LOCOMOTION_RUN_ARM_SWING : LOCOMOTION_WALK_ARM_SWING;
    const s = Math.sin(phaseRad);
    out.leftLegPitch = -legSwing * s;
    out.rightLegPitch = legSwing * s;
    out.leftKneePitch = kneeBend * Math.max(0, Math.sin(phaseRad - 0.6));
    out.rightKneePitch = kneeBend * Math.max(0, Math.sin(phaseRad + Math.PI - 0.6));
    out.leftFootPitch = -out.leftLegPitch * 0.35 - out.leftKneePitch * 0.2;
    out.rightFootPitch = -out.rightLegPitch * 0.35 - out.rightKneePitch * 0.2;
    out.leftArmPitch = armSwing * s;
    out.rightArmPitch = -armSwing * s;
    out.bob = bobAmp * (0.5 - 0.5 * Math.cos(phaseRad * 2));
    return out;
}

// Per-action cooldowns on an injected seconds clock (character.js advances
// it by frame dt, so hidden tabs / pauses cannot expire them early).
function createActionCooldowns() {
    return { readyAt: {} };
}

function tryAcquireAction(cooldowns, name, nowSec, cooldownSec, bypass) {
    if (!cooldowns || !name) return false;
    if (!bypass) {
        const readyAt = cooldowns.readyAt[name];
        if (readyAt !== undefined && nowSec < readyAt) return false;
    }
    cooldowns.readyAt[name] = nowSec + (cooldownSec > 0 ? cooldownSec : 0);
    return true;
}

// Explicit globals for Codacy cross-file resolution
Object.assign(window, { escapeHtml, renderMarkdown, debounce, generateId, buildVisemeSchedule, visemeSegmentAt, energyGate, dampStep, lipEnvelopeStep, proceduralNoise, breathWave, visemePhaseAtAudioTime, visemeAtAudioTime, springStep, EMOTION_MAP, EMOTION_ALIASES, ACTION_DEFS, ACTION_ALIASES, resolveEmotionName, availableExpressionNames, buildEmotionTargets, isEmotionDecaying, emotionMicroAction, resolveActionName, easeInOutCubic, spinAngleAt, backflipPitchAt, hopHeightAt, smoothEnvelope, facingYawAt, locomotionPoseAt, createActionCooldowns, tryAcquireAction, LOCOMOTION_WALK_LEG_SWING, LOCOMOTION_RUN_LEG_SWING, LOCOMOTION_WALK_KNEE_BEND, LOCOMOTION_RUN_KNEE_BEND, LOCOMOTION_WALK_BOB, LOCOMOTION_RUN_BOB, LOCOMOTION_WALK_ARM_SWING, LOCOMOTION_RUN_ARM_SWING });
