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

// Explicit globals for Codacy cross-file resolution
Object.assign(window, { escapeHtml, renderMarkdown, debounce, generateId, buildVisemeSchedule, visemeSegmentAt, energyGate, dampStep, lipEnvelopeStep, proceduralNoise, breathWave, visemePhaseAtAudioTime, visemeAtAudioTime, springStep });
