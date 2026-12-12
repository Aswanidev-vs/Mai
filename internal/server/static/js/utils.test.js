// Viseme timing must follow measured prosody, not just punctuation.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

function loadHelpers() {
    const context = { console, window: {} };
    vm.createContext(context);
    vm.runInContext(
        `${source}\nthis.dampStep = dampStep; this.lipEnvelopeStep = lipEnvelopeStep;`
        + `this.proceduralNoise = proceduralNoise; this.breathWave = breathWave;`
        + `this.visemePhaseAtAudioTime = visemePhaseAtAudioTime;`
        + `this.visemeAtAudioTime = visemeAtAudioTime; this.springStep = springStep;`,
        context);
    return context;
}

const source = fs.readFileSync(new URL('./utils.js', import.meta.url), 'utf8');

function loadSchedule() {
    const context = { console, window: {} };
    vm.createContext(context);
    vm.runInContext(`${source}\nthis.buildVisemeSchedule = buildVisemeSchedule;`, context);
    return context.buildVisemeSchedule;
}

test('prosody stretches pauses and raises mouth openness', () => {
    const schedule = loadSchedule();
    const text = 'Hello, world.';
    const plain = schedule(text);
    const measured = schedule(text, { pauseRatio: 0.8, pitchVariance: 0.9, rms: 0.5 });

    const silentTime = (s) => s.segments
        .filter((seg) => seg.viseme === null)
        .reduce((sum, seg) => sum + (seg.t1 - seg.t0), 0);
    assert.ok(silentTime(measured) > silentTime(plain), 'real pauses must lengthen silent segments');

    const peakOpen = (s) => Math.max(...s.segments.filter((seg) => seg.viseme !== null).map((seg) => seg.open));
    assert.ok(peakOpen(measured) >= peakOpen(plain), 'lively pitch must open the mouth at least as far');
});

test('lip envelope attacks in ~30ms and releases in ~120ms, never overshooting', () => {
    const { lipEnvelopeStep } = loadHelpers();
    // One time-constant of attack: 1 - e^-1 ≈ 0.632 of the way to target.
    assert.ok(Math.abs(lipEnvelopeStep(0, 1, 0.03, 30, 120) - 0.632) < 0.001);
    // One time-constant of release: e^-1 ≈ 0.368 remaining.
    assert.ok(Math.abs(lipEnvelopeStep(1, 0, 0.12, 30, 120) - 0.368) < 0.001);
    // Release is slower than attack, steps stay inside [from, to], dt=0 holds.
    assert.ok(lipEnvelopeStep(0, 1, 0.016, 30, 120) > 1 - lipEnvelopeStep(1, 0, 0.016, 30, 120));
    assert.equal(lipEnvelopeStep(0.4, 1, 0, 30, 120), 0.4);
    let v = 0;
    for (let i = 0; i < 600; i++) {
        v = lipEnvelopeStep(v, 1, 1 / 60, 30, 120);
        assert.ok(v >= 0 && v <= 1, `envelope escaped [0,1]: ${v}`);
    }
    assert.ok(v > 0.999);
});

test('viseme indexing is by audio time: elapsed/total scheduled PCM', () => {
    const { visemeAtAudioTime, visemePhaseAtAudioTime } = loadHelpers();
    const segs = [
        { t0: 0, t1: 0.5, viseme: 'aa' },
        { t0: 0.5, t1: 1, viseme: 'ee' },
    ];
    assert.equal(visemeAtAudioTime(segs, 0.25, 1.0), segs[0]);
    assert.equal(visemeAtAudioTime(segs, 0.75, 1.0), segs[1]);
    assert.equal(visemeAtAudioTime(segs, 99, 1.0), segs[1]); // clamped, never past the end
    assert.equal(visemeAtAudioTime(segs, 0.5, 0), null);
    assert.equal(visemePhaseAtAudioTime(0.3, 0.6), 0.5);
    assert.equal(visemePhaseAtAudioTime(-1, 0.6), 0);
});

test('idle noise and breath waveforms stay within their amplitude bounds', () => {
    const { proceduralNoise, breathWave } = loadHelpers();
    let breathMax = 0;
    let breathMin = 0;
    for (let t = 0; t < 200; t += 0.01) {
        for (const seed of [3, 11, 23, 41]) {
            const n = proceduralNoise(t, seed);
            assert.ok(n >= -1 && n <= 1, `noise escaped [-1,1]: ${n}`);
        }
        const b = breathWave(t);
        assert.ok(b >= -1 && b <= 1, `breath escaped [-1,1]: ${b}`);
    }
    for (let p = 0; p < Math.PI * 2; p += 0.001) {
        breathMax = Math.max(breathMax, breathWave(p));
        breathMin = Math.min(breathMin, breathWave(p));
    }
    assert.ok(breathMax > 0.8 && breathMin < -0.8, 'breath should use most of its range');
});

test('damp and critically damped spring approach without overshoot', () => {
    const { dampStep, springStep } = loadHelpers();
    let v = 0;
    for (let i = 0; i < 180; i++) {
        v = dampStep(v, 1, 1 / 60, 5);
        assert.ok(v >= 0 && v <= 1, `damped value overshot: ${v}`);
    }
    assert.ok(v > 0.999);

    // Same constants character.js uses for the head: stiffness 55, ζ = 1.
    const stiffness = 55;
    const damping = 2 * Math.sqrt(stiffness * 1);
    const state = { pos: 0, vel: 0 };
    let maxPos = 0;
    for (let i = 0; i < 180; i++) {
        springStep(state, 1, 1 / 60, stiffness, damping, 1);
        maxPos = Math.max(maxPos, state.pos);
        assert.ok(state.pos <= 1 + 1e-9, `critical spring overshot: ${state.pos}`);
    }
    assert.ok(maxPos <= 1 + 1e-9);
    assert.ok(Math.abs(state.pos - 1) < 0.01, `spring should settle, at ${state.pos}`);
});

// The amplitude constants in character.js are the safety rails for the
// additive layer: if a future tune widens them past human-scale, fail here.
test('procedural idle amplitudes in character.js stay human-scale', () => {
    const src = fs.readFileSync(new URL('./character.js', import.meta.url), 'utf8');
    const num = (name) => {
        const m = src.match(new RegExp(`const ${name} = ([0-9.]+);`));
        assert.ok(m, `constant ${name} not found`);
        return Number(m[1]);
    };
    assert.ok(num('BREATH_SPINE_PITCH_MAX') <= 0.02);
    assert.ok(num('BREATH_CHEST_PITCH_MAX') <= 0.02);
    assert.ok(num('BREATH_RATE_MIN_BPM') >= 10 && num('BREATH_RATE_MIN_BPM') <= 14);
    assert.ok(num('BREATH_RATE_MAX_BPM') >= 14 && num('BREATH_RATE_MAX_BPM') <= 18);
    assert.ok(num('WEIGHT_SHIFT_X_MAX') >= 0.01 && num('WEIGHT_SHIFT_X_MAX') <= 0.02);
    // Arm sway was raised (0.02 -> 0.032) when palm twist/elbow bend/finger
    // curl were added: the sway alone was sub-perceptual (~1 deg).
    assert.ok(num('ARM_SWAY_PITCH_MAX') <= 0.035);
    assert.ok(num('FOREARM_SWAY_MAX') < num('ARM_SWAY_PITCH_MAX'));
    assert.ok(num('HEAD_GAZE_YAW_MAX') <= 0.25);
    assert.equal(num('LIP_ENVELOPE_ATTACK_MS'), 30);
    assert.equal(num('LIP_ENVELOPE_RELEASE_MS'), 120);
    assert.equal(num('IDLE_BEHAVIOR_MIN'), 15);
    assert.equal(num('IDLE_BEHAVIOR_MAX'), 40);
});
