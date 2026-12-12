// Emotion combos and physical-action timing are pure logic in utils.js
// (character.js imports three.js and cannot load under node), so — like
// utils.test.js — these tests vm-load utils and drive the helpers with
// fake expression sets, fake bones and a fake root, plus source guards on
// character.js wiring that cannot be exercised headlessly.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('./utils.js', import.meta.url), 'utf8');
const charSource = fs.readFileSync(new URL('./character.js', import.meta.url), 'utf8');
const appSource = fs.readFileSync(new URL('./app.js', import.meta.url), 'utf8');

function loadHelpers() {
    const context = { console, window: {} };
    vm.createContext(context);
    vm.runInContext(
        `${source}\nthis.EMOTION_MAP = EMOTION_MAP; this.ACTION_DEFS = ACTION_DEFS;`
        + `this.resolveEmotionName = resolveEmotionName;`
        + `this.availableExpressionNames = availableExpressionNames;`
        + `this.buildEmotionTargets = buildEmotionTargets;`
        + `this.isEmotionDecaying = isEmotionDecaying;`
        + `this.emotionMicroAction = emotionMicroAction;`
        + `this.resolveActionName = resolveActionName;`
        + `this.spinAngleAt = spinAngleAt; this.backflipPitchAt = backflipPitchAt;`
        + `this.hopHeightAt = hopHeightAt; this.smoothEnvelope = smoothEnvelope;`
        + `this.facingYawAt = facingYawAt; this.locomotionPoseAt = locomotionPoseAt;`
        + `this.createActionCooldowns = createActionCooldowns;`
        + `this.tryAcquireAction = tryAcquireAction;`
        + `this.LOCOMOTION_WALK_LEG_SWING = LOCOMOTION_WALK_LEG_SWING;`
        + `this.LOCOMOTION_RUN_LEG_SWING = LOCOMOTION_RUN_LEG_SWING;`
        + `this.LOCOMOTION_WALK_BOB = LOCOMOTION_WALK_BOB;`
        + `this.LOCOMOTION_RUN_BOB = LOCOMOTION_RUN_BOB;`,
        context);
    return context;
}

const H = loadHelpers();
// The presets mai.vrm actually ships (enumerated from the .vrm at HEAD).
const MAI_PRESETS = new Set(['happy', 'angry', 'sad', 'relaxed', 'surprised',
    'aa', 'ih', 'ou', 'ee', 'oh', 'blink', 'blinkLeft', 'blinkRight', 'neutral']);

test('every emotion combo only names presets mai.vrm has', () => {
    for (const [name, def] of Object.entries(H.EMOTION_MAP)) {
        for (const e of def.expression) {
            assert.ok(MAI_PRESETS.has(e.name), `${name} uses unavailable preset ${e.name}`);
        }
    }
    // The headline fixes: shy/shock/flabbergasted must exist and render from
    // real presets, with shy leaning on bones/gaze rather than a blush.
    assert.deepEqual([...H.EMOTION_MAP.shy.expression.map((e) => e.name)], ['happy', 'relaxed']);
    assert.ok(H.EMOTION_MAP.shy.gaze && H.EMOTION_MAP.shy.gaze.y < 0, 'shy looks down');
    assert.ok(H.EMOTION_MAP.shock.expression.some((e) => e.name === 'surprised' && e.value >= 0.9));
    assert.ok(H.EMOTION_MAP.flabbergasted.expression.some((e) => e.name === 'aa' && e.value >= 0.5));
    assert.ok(H.EMOTION_MAP.flabbergasted.lean < -0.1, 'flabbergasted recoils back');
    assert.ok(H.EMOTION_MAP.think.gaze.y > 0, 'think looks up via gaze, not a preset');
});

test('buildEmotionTargets filters to available presets and scales by intensity', () => {
    const onlyHappy = new Set(['happy']);
    const shy = H.buildEmotionTargets('shy', 1, onlyHappy, {});
    assert.deepEqual(Object.keys(shy.targets), ['happy'], 'relaxed dropped when absent, no blush invented');
    assert.equal(shy.targets.happy, 0.32);

    const nothing = H.buildEmotionTargets('think', 1, onlyHappy, {});
    assert.equal(Object.keys(nothing.targets).length, 0, 'surprised dropped when absent; posture/gaze still carry it');
    assert.ok(nothing.gaze.y > 0);

    const half = H.buildEmotionTargets('happy', 0.5, MAI_PRESETS, {});
    assert.equal(half.targets.happy, 0.35);

    const clamped = H.buildEmotionTargets('happy', 5, MAI_PRESETS, {});
    assert.equal(clamped.targets.happy, 0.7, 'intensity clamps to 1');
});

test('expression aa is dropped while speaking (lip sync last writer), kept otherwise', () => {
    const speaking = H.buildEmotionTargets('shock', 1, MAI_PRESETS, { speaking: true });
    assert.ok(!('aa' in speaking.targets));
    assert.equal(speaking.targets.surprised, 0.9);
    const silent = H.buildEmotionTargets('shock', 0.5, MAI_PRESETS, { speaking: false });
    assert.equal(silent.targets.aa, 0.25);
});

test('resolveEmotionName canonicalises aliases and rejects unknowns', () => {
    assert.equal(H.resolveEmotionName('SHOCK'), 'shock');
    assert.equal(H.resolveEmotionName('flabbergasted'), 'flabbergasted');
    assert.equal(H.resolveEmotionName('thinking'), 'think');
    assert.equal(H.resolveEmotionName('flustered'), 'shy');
    assert.equal(H.resolveEmotionName('blushing'), 'shy');
    assert.equal(H.resolveEmotionName('pouting'), 'frustrated');
    assert.equal(H.resolveEmotionName(''), null);
    assert.equal(H.resolveEmotionName('bogus'), null);
});

test('availableExpressionNames reads Map, plain-object and list managers', () => {
    const fromMap = H.availableExpressionNames({ expressionMap: new Map([['happy', {}], ['aa', {}]]) });
    assert.deepEqual([...fromMap].sort(), ['aa', 'happy']);
    const fromObj = H.availableExpressionNames({ _expressionMap: { sad: {}, neutral: {} } });
    assert.deepEqual([...fromObj].sort(), ['neutral', 'sad']);
    const fromList = H.availableExpressionNames({ presets: ['happy', 'blink'] });
    assert.deepEqual([...fromList].sort(), ['blink', 'happy']);
    assert.equal(H.availableExpressionNames(null).size, 0);
    assert.equal(H.availableExpressionNames({}).size, 0);
});

test('emotion decay: holds, then decays; neutral never decays', () => {
    assert.equal(H.isEmotionDecaying(3.9, 4), false);
    assert.equal(H.isEmotionDecaying(4, 4), true);
    assert.equal(H.isEmotionDecaying(4.1, 4), true);
    assert.equal(H.isEmotionDecaying(1e9, Infinity), false);
    assert.equal(H.isEmotionDecaying(1e9, undefined), false);
    assert.equal(H.EMOTION_MAP.neutral.holdSec, Infinity);
    assert.ok(H.EMOTION_MAP.shock.holdSec < H.EMOTION_MAP.calm.holdSec, 'shock aa spike decays sooner');
});

test('emotion micro-action mapping is deterministic in the random draw', () => {
    assert.equal(H.emotionMicroAction('surprised', 0.99), 'stepback');
    assert.equal(H.emotionMicroAction('shock', 0.5), 'stepback');
    assert.equal(H.emotionMicroAction('flabbergasted', 0), 'stepback');
    assert.equal(H.emotionMicroAction('shy', 0.7), 'gazeAway');
    assert.equal(H.emotionMicroAction('happy', 0.1), 'clap');
    assert.equal(H.emotionMicroAction('happy', 0.9), null);
    assert.equal(H.emotionMicroAction('excited', 0.4), 'clap');
    assert.equal(H.emotionMicroAction('excited', 0.6), null);
    assert.equal(H.emotionMicroAction('angry', 0), null);
});

test('backend action keys resolve to themselves; aliases to canonical', () => {
    for (const key of ['jump', 'spin', 'backflip', 'wave', 'clap', 'walk', 'run', 'bow', 'dance']) {
        assert.equal(H.resolveActionName(key), key);
    }
    assert.equal(H.resolveActionName('Goodbye'), 'wave');
    assert.equal(H.resolveActionName('flip'), 'backflip');
    assert.equal(H.resolveActionName('twirl'), 'spin');
    assert.equal(H.resolveActionName('applause'), 'clap');
    assert.equal(H.resolveActionName('jog'), 'run');
    assert.equal(H.resolveActionName('backflip '), 'backflip');
    assert.equal(H.resolveActionName('teleport'), null);
    assert.equal(H.resolveActionName(''), null);
});

test('action defs: cooldowns, clip fallbacks, dance has no clip', () => {
    for (const [name, def] of Object.entries(H.ACTION_DEFS)) {
        assert.ok(def.cooldownSec > 0, `${name} needs a cooldown`);
        if (def.clip) assert.ok(def.fallback, `${name} clip needs a procedural fallback`);
    }
    assert.equal(H.ACTION_DEFS.jump.clip, '/vrma/Jump.vrma');
    assert.equal(H.ACTION_DEFS.wave.clip, '/vrma/Goodbye.vrma');
    assert.equal(H.ACTION_DEFS.clap.clip, '/vrma/Clapping.vrma');
    assert.equal(H.ACTION_DEFS.walk.stripHipsTranslation, true, 'walk marches in place');
    assert.equal(H.ACTION_DEFS.dance.clip, undefined, 'no MotionPack file is a dance loop');
    assert.equal(H.ACTION_DEFS.dance.procedural, 'dance');
    assert.ok(H.ACTION_DEFS.backflip.cooldownSec >= 15, 'backflip is well spaced');
});

test('cooldown lifecycle on an injected clock (explicit bypass still marks)', () => {
    const cd = H.createActionCooldowns();
    assert.equal(H.tryAcquireAction(cd, 'clap', 100, 10, false), true);
    assert.equal(H.tryAcquireAction(cd, 'clap', 105, 10, false), false, 'emotion spam blocked');
    assert.equal(H.tryAcquireAction(cd, 'jump', 105, 6, false), true, 'other actions unaffected');
    assert.equal(H.tryAcquireAction(cd, 'clap', 109.9, 10, false), false);
    assert.equal(H.tryAcquireAction(cd, 'clap', 110, 10, false), true, 'ready exactly at expiry');
    assert.equal(H.tryAcquireAction(cd, 'clap', 111, 10, true), true, 'explicit bypasses');
    assert.equal(H.tryAcquireAction(cd, 'clap', 115, 10, false), false, 'bypass re-arms the cooldown');
});

test('spin lands facing front; reduced motion is a small sway', () => {
    const root = { rotation: { y: 0 } };
    let prev = 0;
    for (let i = 0; i <= 69; i++) {
        const t = Math.min(i / 60, 1.15);
        const a = H.spinAngleAt(t, 1.15, false);
        assert.ok(a >= prev - 1e-12, 'spin never reverses');
        prev = a;
        root.rotation.y = a;
    }
    const turns = root.rotation.y / (Math.PI * 2);
    assert.ok(Math.abs(turns - 1) < 1e-9, 'exactly one full turn');
    assert.equal(H.spinAngleAt(1.15, 1.15, false) % (Math.PI * 2), 0, 'upright-equivalent at end');

    let peak = 0;
    for (let t = 0; t <= 1.15; t += 1 / 60) peak = Math.max(peak, H.spinAngleAt(t, 1.15, true));
    assert.ok(peak <= 0.35 + 1e-9, `reduced spin peaks small (got ${peak})`);
    assert.ok(Math.abs(H.spinAngleAt(1.15, 1.15, true)) < 1e-12);
});

test('backflip rotates a full turn inside its window and lands upright', () => {
    const start = 0.45, dur = 1.15;
    assert.equal(H.backflipPitchAt(0, start, dur), 0);
    assert.equal(H.backflipPitchAt(start, start, dur), 0);
    let prev = 0;
    for (let t = start; t <= start + dur; t += 1 / 60) {
        const p = H.backflipPitchAt(t, start, dur);
        assert.ok(p <= prev + 1e-12, 'pitch monotonic backward');
        prev = p;
    }
    assert.ok(Math.abs(H.backflipPitchAt(start + dur / 2, start, dur) + Math.PI) < 1e-9, 'inverted mid-flip');
    assert.equal(H.backflipPitchAt(start + dur, start, dur), -Math.PI * 2);
    assert.equal(H.backflipPitchAt(start + dur + 10, start, dur), -Math.PI * 2, 'holds upright after');
    const landed = H.backflipPitchAt(start + dur, start, dur) % (Math.PI * 2);
    assert.ok(landed === 0, 'lands upright (mod 2π)');
});

test('hop/envelope/facing helpers start and end at exactly zero', () => {
    assert.equal(H.hopHeightAt(0, 0.85), 0);
    assert.ok(Math.abs(H.hopHeightAt(0.425, 0.85) - 1) < 1e-9);
    assert.ok(Math.abs(H.hopHeightAt(0.85, 0.85)) < 1e-12);
    assert.equal(H.smoothEnvelope(0, 1.7), 0);
    assert.ok(Math.abs(H.smoothEnvelope(1.7, 1.7)) < 1e-12);
    assert.equal(H.facingYawAt(0, 3.5, 0.55), 0);
    assert.ok(Math.abs(H.facingYawAt(1.75, 3.5, 0.55) - 0.55) < 1e-12, 'holds the turn mid-walk');
    assert.equal(H.facingYawAt(3.5, 3.5, 0.55), 0, 'ends facing the camera');
});

test('locomotion pose stays amplitude-capped with opposition over a full lifecycle', () => {
    const fakeBones = {
        leftUpperLeg: { rotation: { x: 0 } }, rightUpperLeg: { rotation: { x: 0 } },
        leftLowerLeg: { rotation: { x: 0 } }, rightLowerLeg: { rotation: { x: 0 } },
    };
    const out = {};
    let maxLegWalk = 0, maxLegRun = 0;
    const dur = 3.5;
    for (let i = 0; i <= 210; i++) {
        const t = Math.min(i / 60, dur);
        const phase = t * 7.5;
        const env = H.smoothEnvelope(t, dur);
        const pose = H.locomotionPoseAt(phase, false, out);
        fakeBones.leftUpperLeg.rotation.x = pose.leftLegPitch * env;
        fakeBones.rightUpperLeg.rotation.x = pose.rightLegPitch * env;
        fakeBones.leftLowerLeg.rotation.x = pose.leftKneePitch * env;
        fakeBones.rightLowerLeg.rotation.x = pose.rightKneePitch * env;
        maxLegWalk = Math.max(maxLegWalk, Math.abs(pose.leftLegPitch), Math.abs(pose.rightLegPitch));
        assert.ok(Math.abs(pose.bob) <= H.LOCOMOTION_WALK_BOB + 1e-12);
        assert.ok(pose.leftKneePitch >= 0 && pose.rightKneePitch >= 0, 'knees only bend backward');
    }
    const runPose = H.locomotionPoseAt(0, true, {});
    assert.ok(Math.abs(runPose.bob) >= 0);
    for (let p = 0; p < Math.PI * 2; p += 0.05) {
        const rp = H.locomotionPoseAt(p, true, out);
        maxLegRun = Math.max(maxLegRun, Math.abs(rp.leftLegPitch));
        assert.ok(Math.abs(rp.bob) <= H.LOCOMOTION_RUN_BOB + 1e-12);
    }
    assert.ok(maxLegWalk <= H.LOCOMOTION_WALK_LEG_SWING + 1e-12);
    assert.ok(maxLegRun <= H.LOCOMOTION_RUN_LEG_SWING + 1e-12);
    assert.ok(maxLegWalk > 0.3, 'walk swing is actually visible');
    // Final frame: envelope ~0 → every applied offset is ~0 (no pop).
    assert.ok(Math.abs(fakeBones.leftUpperLeg.rotation.x) < 1e-9);
    assert.ok(Math.abs(fakeBones.leftLowerLeg.rotation.x) < 1e-9);
    // Opposition: left forward exactly when right is back.
    const opp = H.locomotionPoseAt(Math.PI / 2, false, {});
    assert.ok(opp.leftLegPitch < 0 && opp.rightLegPitch > 0);
    assert.ok(opp.leftArmPitch > 0 && opp.rightArmPitch < 0, 'arms counter-swing');
});

test('character.js wiring: no dead presets written, backflip guarded, actions updated per frame', () => {
    for (const dead of ['blush', 'lookUp']) {
        assert.ok(!charSource.includes(`setValue('${dead}'`), `character.js still writes ${dead}`);
    }
    assert.ok(!/name:\s*'(blush|think|lookUp)'/.test(charSource), 'no unavailable names in combos');
    assert.ok(charSource.includes("canonical === 'backflip' && this.reducedMotion"), 'backflip reduced-motion guard');
    assert.ok(charSource.includes('_updateActions(delta)'), 'action manager runs in the frame loop');
    assert.ok(charSource.includes('availableExpressionNames(vrm.expressionManager)'), 'presets enumerated at load');
    assert.ok(charSource.includes('_beginArmSettle'), 'arms settle back to base (no pop)');
    assert.ok(appSource.includes('character.performAction(params.action'), 'companion.action still forwarded');
    assert.ok(appSource.includes('params.action') && appSource.includes("source: 'emotion'"), 'emotion.mai action read');
});
