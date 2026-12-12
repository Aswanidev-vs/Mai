// JS unit tests for Web Audio playback and lip-sync scheduling.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('./audio.js', import.meta.url), 'utf8');

function loadAudioPlayer({ autoEnd = true } = {}) {
    class FakeParam {
        constructor() { this.value = 0; this.events = []; }
        setValueAtTime(value, time) { this.value = value; this.events.push(['set', value, time]); }
        linearRampToValueAtTime(value, time) { this.value = value; this.events.push(['ramp', value, time]); }
    }
    class FakeNode {
        constructor() { this.connections = []; this.gain = new FakeParam(); }
        connect(node) { this.connections.push(node); }
        disconnect() { this.disconnected = true; }
    }
    class FakeSource extends FakeNode {
        constructor(context) { super(); this.context = context; this.onended = null; }
        start(time = 0) {
            this.startTime = time;
            this.context.currentTime = time;
            if (this.context.autoEnd) queueMicrotask(() => this.onended?.());
        }
        stop() {}
    }
    class FakeContext {
        constructor() {
            this.currentTime = 0;
            this.state = 'running';
            this.autoEnd = autoEnd;
            this.destination = new FakeNode();
            this.sources = [];
        }
        createAnalyser() { this.analyser = new FakeNode(); this.analyser.fftSize = 512; return this.analyser; }
        createGain() { return new FakeNode(); }
        createBuffer(channels, length, sampleRate) {
            const data = new Float32Array(length);
            return { length, sampleRate, data, getChannelData: () => data };
        }
        createBufferSource() { const source = new FakeSource(this); this.sources.push(source); return source; }
        resume() { this.state = 'running'; return Promise.resolve(); }
    }
    const context = { window: { AudioContext: FakeContext }, document: { addEventListener() {} }, performance, setTimeout, console, atob };
    vm.createContext(context);
    vm.runInContext(`${source}\nthis.AudioPlayer = AudioPlayer;`, context);
    const player = new context.AudioPlayer();
    player.audioContext = new FakeContext();
    player.analyser = player.audioContext.createAnalyser();
    return { player, FakeContext, AudioPlayer: context.AudioPlayer };
}

function pcmBase64(sampleCount) {
    return Buffer.alloc(sampleCount * 2).toString('base64');
}

test('audible chunks reach analyser and destination; muted chunks stay zero gain', () => {
    const { player } = loadAudioPlayer();
    return Promise.all([
        player._playSmooth(pcmBase64(441), 44100, false, false),
        player._playSmooth(pcmBase64(441), 44100, false, true),
    ]).then(() => {
        const [audible, muted] = player.audioContext.sources;
        const [audibleGain, mutedGain] = [audible.connections[0], muted.connections[0]];
        assert.ok(audible.connections.includes(player.analyser));
        assert.ok(muted.connections.includes(player.analyser));
        assert.ok(audibleGain.connections.includes(player.audioContext.destination));
        assert.ok(mutedGain.connections.includes(player.audioContext.destination));
        assert.equal(audibleGain.gain.value, 1);
        assert.equal(mutedGain.gain.value, 0);
    });
});

test('schedule total equals the sum of scheduled chunk durations', async () => {
    const { player } = loadAudioPlayer();
    const durations = [];
    player.onChunkScheduled = duration => durations.push(duration);
    // The reported 2.5 s is only a segmentation hint: the phase denominator
    // is the PCM actually scheduled (2205 samples @ 44.1 kHz = 0.05 s), so it
    // cannot drift from the audible samples when the two disagree.
    await player._playSmooth(pcmBase64(2205), 44100, false, true, 2.5);
    assert.deepEqual(durations, [0.05]);
    assert.equal(player.getKnownDuration(), 0.05);
    assert.equal(player._scheduledSamples, 2205);
    await player._playSmooth(pcmBase64(2205), 44100, false, true, 2.5);
    assert.deepEqual(durations, [0.05, 0.1]);
    assert.equal(player.getKnownDuration(), 0.1);
    // The fake source advances the context clock to each scheduled start.
    assert.ok(Math.abs(player.getPlayhead() - 0.05) < 1e-9);
});

test('binary Int16Array chunks play without base64 decoding', async () => {
    const { player } = loadAudioPlayer();
    const pcm = new Int16Array([0, 16384, -16384, 32767]);
    await player._playSmooth(pcm, 16000, false, true, 0.25);
    assert.equal(player.audioContext.sources.length, 1);
    assert.equal(player.audioContext.sources[0].buffer.length, 4);
    assert.equal(player.getKnownDuration(), 4 / 16000);
    assert.deepEqual([...player.audioContext.sources[0].buffer.data], [0, 0.5, -0.5, 32767 / 32768]);
});

test('queueChunk accepts binary frames end to end', async () => {
    const { player } = loadAudioPlayer();
    let started = 0;
    let ended = 0;
    player.onSpeakingStart = () => started++;
    player.onSpeakingEnd = () => ended++;
    player.queueChunk(new Int16Array([0, 1000, -1000]), 16000, true, false, 0.125);
    await new Promise(resolve => setTimeout(resolve, 20));
    assert.equal(started, 1);
    assert.equal(ended, 1);
    assert.equal(player.audioContext.sources.length, 1);
});

test('legacy base64 chunks still decode to the same samples', async () => {
    const { player } = loadAudioPlayer();
    const pcm = new Int16Array([0, 16384, -16384, 32767]);
    await player._playSmooth(Buffer.from(pcm.buffer).toString('base64'), 16000, false, false);
    assert.deepEqual([...player.audioContext.sources[0].buffer.data], [0, 0.5, -0.5, 32767 / 32768]);
});

test('done marker ends speaking and does not require audio', async () => {
    const { player } = loadAudioPlayer();
    let started = 0;
    let ended = 0;
    player.onSpeakingStart = () => started++;
    player.onSpeakingEnd = () => ended++;
    player.queueChunk('', 44100, true, false, 0);
    await new Promise(resolve => setTimeout(resolve, 20));
    assert.equal(started, 1);
    assert.equal(ended, 1);
    assert.equal(player.playing, false);
});

test('getLevel is 0 without a context and RMS of the active decoded chunk', async () => {
    const { AudioPlayer } = loadAudioPlayer();
    assert.equal(new AudioPlayer().getLevel(), 0);

    // The source does not end on its own, so the PCM window stays active.
    const { player } = loadAudioPlayer({ autoEnd: false });
    const samples = new Int16Array(160).fill(16384); // constant 0.5 amplitude
    await player._playSmooth(samples, 16000, false, true, 0.01);
    const level = player.getLevel();
    assert.ok(level > 0.45 && level < 0.55, `expected ~0.5, got ${level}`);
});

test('done waits for the last scheduled source to end', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    let ended = 0;
    player.onSpeakingEnd = () => ended++;
    player.queueChunk(new Int16Array([0, 16000, -16000]), 16000, true, false, 0.01);
    await new Promise(resolve => setTimeout(resolve, 20));
    // The done marker must not cut the tail off before the source ends.
    assert.equal(ended, 0);
    player.audioContext.sources[0].onended();
    await new Promise(resolve => setTimeout(resolve, 20));
    assert.equal(ended, 1);
});

// PCM is scheduled far ahead of playback (the Go player bursts a whole
// sentence), so the newest viseme schedule can describe a later sentence while
// an earlier one is still audible. Schedules must stay bound to their segment.
test('viseme schedules stay bound to their sentence when PCM is scheduled ahead', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    const first = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];
    const second = [{ t0: 0, t1: 1, viseme: 'ee', open: 1 }];

    player.queueVisemeSchedule(first);
    await player._playSmooth(new Int16Array(44100), 44100, false, true, 1.0);
    // The next sentence is scheduled while the first is still playing.
    player.queueVisemeSchedule(second);
    await player._playSmooth(new Int16Array(88200), 44100, false, true, 2.0);

    player.audioContext.currentTime = 0.25;
    let state = player.getVisemeState();
    assert.equal(state.segments, first);
    assert.ok(Math.abs(state.phase - 0.25) < 1e-9, `expected 0.25, got ${state.phase}`);
    assert.ok(Math.abs(state.elapsedSeconds - 0.25) < 1e-9);

    player.audioContext.currentTime = 1.75;
    state = player.getVisemeState();
    assert.equal(state.segments, second);
    assert.ok(Math.abs(state.phase - 0.375) < 1e-9, `expected 0.375, got ${state.phase}`);
});

test('a queued schedule splits sentences even when their durations match', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    const first = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];
    const second = [{ t0: 0, t1: 1, viseme: 'oh', open: 1 }];

    player.queueVisemeSchedule(first);
    await player._playSmooth(new Int16Array(22050), 44100, false, true, 1.0);
    player.queueVisemeSchedule(second);
    await player._playSmooth(new Int16Array(22050), 44100, false, true, 1.0);

    player.audioContext.currentTime = 0.75;
    assert.equal(player.getVisemeState().segments, second);
});

test('unmuted visemes follow the audible time; muted mirrors do not', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    player.audioContext.outputLatency = 0.1;
    const schedule = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];

    player.queueVisemeSchedule(schedule);
    await player._playSmooth(new Int16Array(88200), 44100, false, false, 2.0);
    player.audioContext.currentTime = 0.35;
    // Audible time is 0.25 after subtracting outputLatency.
    assert.ok(Math.abs(player.getVisemeState().phase - 0.125) < 1e-9);

    const { player: mirror } = loadAudioPlayer({ autoEnd: false });
    mirror.audioContext.outputLatency = 0.1;
    mirror.queueVisemeSchedule(schedule);
    await mirror._playSmooth(new Int16Array(88200), 44100, false, true, 2.0);
    mirror.audioContext.currentTime = 0.35;
    // The muted mirror follows the host speakers, not this context's output.
    assert.ok(Math.abs(mirror.getVisemeState().phase - 0.175) < 1e-9);
});

// The streaming server path reports a growing cumulative duration per chunk
// (0.2, 0.4, 0.6, ...), not one constant sentence total. That must stay ONE
// segment with the schedule bound to it — previously every chunk split.
test('cumulative reported durations stay one sentence segment', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    const schedule = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];
    player.queueVisemeSchedule(schedule);
    for (const reported of [0.2, 0.4, 0.6]) {
        await player._playSmooth(new Int16Array(8820), 44100, false, true, reported);
    }
    assert.equal(player._segments.length, 1);
    assert.equal(player._segments[0].cumulative, true);
    assert.ok(Math.abs(player._segments[0].duration - 0.6) < 1e-9);
    assert.ok(Math.abs(player.getKnownDuration() - 0.6) < 1e-9);

    player.audioContext.currentTime = 0.3;
    const state = player.getVisemeState();
    assert.equal(state.segments, schedule);
    assert.ok(Math.abs(state.phase - 0.5) < 1e-9, `expected 0.5, got ${state.phase}`);
    assert.ok(Math.abs(state.elapsedSeconds - 0.3) < 1e-9);
});

// Constant-form sentences split once their PCM sum reaches the reported
// total, even when the next sentence reports the identical duration.
test('constant-form sentence splits when its PCM sum reaches the reported total', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    const first = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];
    const second = [{ t0: 0, t1: 1, viseme: 'oh', open: 1 }];
    player.queueVisemeSchedule(first);
    await player._playSmooth(new Int16Array(44100), 44100, false, true, 1.0);
    player.queueVisemeSchedule(second);
    await player._playSmooth(new Int16Array(44100), 44100, false, true, 1.0);
    assert.equal(player._segments.length, 2);

    player.audioContext.currentTime = 1.25;
    const state = player.getVisemeState();
    assert.equal(state.segments, second);
    assert.ok(Math.abs(state.phase - 0.25) < 1e-9);
});

test('per-chunk RMS envelope is computed from the received PCM', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    await player._playSmooth(new Int16Array(160).fill(16384), 16000, false, true, 0);
    assert.ok(Math.abs(player._pcmWindows[0].rms - 0.5) < 1e-9);
    await player._playSmooth(new Int16Array(160), 16000, false, true, 0);
    // The second window is [0.01, 0.02); silence must read exactly 0 so the
    // mouth envelope can close at utterance end.
    assert.equal(player._pcmWindows[1].rms, 0);
});

test('getVisemeState is null between sentences so the mouth can close', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    const schedule = [{ t0: 0, t1: 1, viseme: 'aa', open: 1 }];
    player.queueVisemeSchedule(schedule);
    await player._playSmooth(new Int16Array(22050), 44100, false, true, 0.5);
    player.audioContext.currentTime = 0.6; // past the only segment
    assert.equal(player.getVisemeState(), null);
    assert.equal(player.getLevel(), 0);
});

test('stop resets the scheduled-sample clock for the next utterance', async () => {
    const { player } = loadAudioPlayer({ autoEnd: false });
    await player._playSmooth(new Int16Array(4410), 44100, false, true, 0);
    assert.ok(Math.abs(player.getKnownDuration() - 0.1) < 1e-9);
    player.stop();
    assert.equal(player.getKnownDuration(), 0);
    assert.equal(player._scheduledSamples, 0);
    await player._playSmooth(new Int16Array(4410), 44100, false, true, 0);
    assert.ok(Math.abs(player.getKnownDuration() - 0.1) < 1e-9);
});
