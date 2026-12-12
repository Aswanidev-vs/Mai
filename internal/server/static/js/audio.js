// Audio playback with overlap-add smooth streaming and lip-sync hooks

class AudioPlayer {
    constructor() {
        this.audioContext = null;
        this.analyser = null;
        this.queue = [];
        this.playing = false;
        this.onSpeakingStart = null;
        this.onSpeakingEnd = null;
        this.onChunkScheduled = null;
        this._draining = false;
        this._generation = 0;

        // Playback clock for viseme-accurate lip sync. The schedule total is
        // the sum of scheduled chunk durations (samples/sampleRate), tracked
        // against AudioContext.currentTime at each chunk's startTime — never
        // wall-clock arrival. `_knownDuration` is that sum for the utterance.
        this._utteranceStartCtx = null;
        this._knownDuration = 0;
        this._scheduledSamples = 0;

        // Sentence segments on the AudioContext timeline. PCM is scheduled far
        // ahead of playback, so each scheduled sentence keeps its own viseme
        // schedule instead of sharing one global "latest wins" value.
        this._segments = [];
        this._visemeSchedules = [];   // { segments, segment } waiting to bind

        // Back-to-back scheduling
        this._nextStartTime = 0;       // AudioContext time when next chunk should start
        this._activeSources = [];      // Track active sources for cleanup
        this._pcmWindows = [];         // Decoded PCM scheduled on the timeline (for getLevel)
        this._lastSourceEnd = null;    // Resolves when the last scheduled source ends

        // TTS delivery counters surfaced in the F3 HUD.
        this.stats = { chunks: 0, samples: 0, seconds: 0, done: 0, gaps: 0 };
    }

    init() {
        try {
            this.audioContext = new (window.AudioContext || window.webkitAudioContext)();
            this.analyser = this.audioContext.createAnalyser();
            this.analyser.fftSize = 512;
            this.analyser.smoothingTimeConstant = 0.7;
            // NOTE: deliberately NOT connected to the destination. The
            // analyser is a pass-through node, so wiring it here used to make
            // everything fed to it audible on its own — which blocked muted
            // (lip-sync-only) audio mirroring. Audible output is routed
            // through the playback gain nodes in _playSmooth instead.
            // Resume on any user gesture (click, key, touch)
            const resumeCtx = () => {
                if (this.audioContext && this.audioContext.state === 'suspended') {
                    this.audioContext.resume();
                }
            };
            for (const evt of ['click', 'keydown', 'touchstart']) {
                document.addEventListener(evt, resumeCtx, { once: false, passive: true });
            }
        } catch (e) {
            console.warn('[Audio] Web Audio API not available:', e);
        }
    }

    async resume() {
        if (this.audioContext && this.audioContext.state === 'suspended') {
            try {
                await this.audioContext.resume();
            } catch (e) {
                console.warn('[Audio] Failed to resume AudioContext:', e);
            }
        }
    }

    // Accepts either base64 PCM (legacy JSON clients) or an Int16Array from a
    // binary WS frame. Decoding happens once, when the chunk is actually played.
    _decodePCM(source) {
        if (!source) return null;
        if (typeof source !== 'string') {
            return source instanceof Int16Array ? source : new Int16Array(source);
        }
        const binary = atob(source);
        if (!binary.length) return null;
        const bytes = new Uint8Array(binary.length);
        for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
        return new Int16Array(bytes.buffer);
    }

    // Queue a chunk for smooth sequential playback. `muted` marks mirrored
    // audio from local-speaker mode: it is scheduled and analysed exactly like
    // audible audio, but output at zero gain so the tab never doubles the
    // sound while its lip-sync clock still follows the real voice.
    // Queue in arrival order before resuming. Resuming first yields to the
    // event loop, allowing bursty WebSocket chunks to enter the queue out of order.
    queueChunk(pcmSource, sampleRate, done, muted, durationSeconds = 0) {
        if (!this.audioContext) this.init();
        // Delivery counters for the F3 HUD: chunks that actually arrived,
        // approximate audio seconds, `done` markers, and gaps where a chunk
        // arrived after the queue had already run dry mid-utterance (the
        // audible symptom of a dropped frame).
        const samples = typeof pcmSource === 'string'
            ? Math.floor(pcmSource.length * 0.75) / 2
            : (pcmSource ? pcmSource.length : 0);
        this.stats.chunks++;
        this.stats.samples += samples;
        this.stats.seconds += samples / (sampleRate || 24000);
        if (done) this.stats.done++;
        if (this.playing && this.queue.length === 0) this.stats.gaps++;
        this.queue.push({ pcmSource, sampleRate, done, muted: !!muted, durationSeconds: Number(durationSeconds) || 0 });
        if (!this._draining) {
            this._drainQueue();
        }
        this.resume();
    }

    async _drainQueue() {
        if (this._draining) return;
        this._draining = true;
        const generation = this._generation;
        let chunkIndex = 0;
        let emptySince = performance.now();

        // Signal speaking start
        if (!this.playing && this.queue.length > 0) {
            this.playing = true;
            if (this.audioContext) {
                this._utteranceStartCtx = null;
                this._nextStartTime = this.audioContext.currentTime;
            }
            // New utterance: restart the viseme clock so getKnownDuration()
            // matches only what this utterance will play (it used to grow
            // forever across turns, desyncing lip sync after the first reply).
            this._knownDuration = 0;
            this._scheduledSamples = 0;
            if (this.onSpeakingStart) this.onSpeakingStart();
        }

        // `done` is the only end-of-turn signal. WebSocket chunks can arrive
        // with real-time gaps while the next sentence is synthesized, so an
        // empty queue must not close the mouth between chunks.
        while (generation === this._generation) {
            if (this.queue.length === 0) {
                // Bound only the gap between chunks. Normal TTS gaps are short;
                // a dropped/lost done marker must not leave the renderer speaking.
                if (performance.now() - emptySince > 5000) break;
                await new Promise(r => setTimeout(r, 10));
                continue;
            }
            const chunk = this.queue.shift();
            try {
                // The drain loop no longer waits for playback: each chunk is
                // placed on the AudioContext timeline at the previous chunk's
                // end, so a burst of WebSocket chunks schedules gap-free.
                await this._playSmooth(chunk.pcmSource, chunk.sampleRate, chunkIndex > 0, chunk.muted, chunk.durationSeconds);
            } catch (e) {
                console.error('[Audio] Chunk play error:', e);
            }
            chunkIndex++;
            emptySince = performance.now();
            if (chunk.done) break;
        }

        // `done` must not cut the tail off: the last scheduled source may
        // still be playing. Only close the turn once it has actually ended.
        const lastEnd = this._lastSourceEnd;
        if (lastEnd) {
            try { await lastEnd; } catch (e) { /* source already cleaned up */ }
        }

        if (generation === this._generation) {
            this.playing = false;
            this._draining = false;
            this._utteranceStartCtx = null;
            this._nextStartTime = 0;
            this._lastSourceEnd = null;
            this._segments = [];
            this._visemeSchedules = [];
            if (this.onSpeakingEnd) this.onSpeakingEnd();
            // A chunk queued while we waited for the tail belongs to the next
            // utterance; nothing else will start a drain for it.
            if (this.queue.length > 0) this._drainQueue();
        }
    }

    // Schedule one chunk on the AudioContext timeline. Resolves as soon as the
    // source starts (not when it ends) so _drainQueue can line up the following
    // chunks back-to-back; cleanup still happens in onended. `declick` only
    // adds a few-millisecond ramp between chunks — it never shortens the
    // spacing, so the realized timeline matches duration_seconds.
    // With `muted`, the chunk is analysed but silent: local speakers own the
    // sound, the tab only mirrors the timeline for lip sync.
    _playSmooth(pcmSource, sampleRate, declick, muted, durationSeconds = 0) {
        return new Promise((resolve, reject) => {
            try {
                const int16Array = this._decodePCM(pcmSource);
                // Zero-length chunk = done marker; resolve immediately.
                if (!int16Array || int16Array.length === 0) {
                    resolve();
                    return;
                }
                const float32Array = new Float32Array(int16Array.length);
                let sumSquares = 0;
                for (let i = 0; i < int16Array.length; i++) {
                    const v = int16Array[i] / 32768.0;
                    float32Array[i] = v;
                    sumSquares += v * v;
                }
                // Per-chunk RMS envelope level, computed once from the PCM we
                // already received and stored on the window. getLevel() reads
                // the exact samples under the playhead; this whole-chunk
                // level is the coarse envelope for the chunk as scheduled.
                const chunkRms = Math.min(1, Math.sqrt(sumSquares / int16Array.length));

                const sr = sampleRate || 24000;
                const audioBuffer = this.audioContext.createBuffer(1, float32Array.length, sr);
                audioBuffer.getChannelData(0).set(float32Array);
                const source = this.audioContext.createBufferSource();
                source.buffer = audioBuffer;

                // Gain node for the mute switch (and the de-click ramp)
                const gainNode = this.audioContext.createGain();
                source.connect(gainNode);

                // Analyse the source before the mute gain so local-speaker mirrors
                // still drive the mouth. Only the destination path is muted.
                source.connect(this.analyser);
                gainNode.connect(this.audioContext.destination);
                gainNode.gain.value = muted ? 0 : 1;

                // Schedule start time: either now or at the previously planned end
                const now = this.audioContext.currentTime;
                const startTime = Math.max(this._nextStartTime, now);
                const chunkDuration = float32Array.length / sr;

                // The next chunk starts exactly where this one ends. The old
                // 40ms early start made the realized audio shorter than the
                // reported duration, so the playhead drifted ahead of the sound.
                this._nextStartTime = startTime + chunkDuration;

                // Group this chunk into its sentence segment and bind the
                // transcript's viseme schedule to it. The backend repeats the
                // complete sentence duration on every PCM chunk, so a duration
                // change marks a new sentence even when it was scheduled while
                // the previous one was still playing.
                this._noteScheduledChunk(startTime, chunkDuration, durationSeconds, muted);
                // The schedule total equals the sum of chunk durations actually
                // scheduled (samples/sampleRate). The backend's per-sentence
                // duration_seconds is only a segmentation hint now: in the
                // streaming path it is a growing cumulative value, and using
                // the latest reported value as the total made the phase drift
                // ahead of the audible PCM.
                this._scheduledSamples += float32Array.length;
                this._knownDuration += chunkDuration;
                if (this.onChunkScheduled) this.onChunkScheduled(this._knownDuration);

                if (muted) {
                    // Silent mirror: keep the exact chunk timing (viseme
                    // positions depend on it) but skip the gain ramp.
                    gainNode.gain.setValueAtTime(0, startTime);
                } else if (declick) {
                    // Soften the joint between chunks without moving samples.
                    const ramp = Math.min(0.004, chunkDuration * 0.25);
                    gainNode.gain.setValueAtTime(0, startTime);
                    gainNode.gain.linearRampToValueAtTime(1, startTime + ramp);
                } else {
                    // First chunk of the utterance: play at full volume.
                    gainNode.gain.setValueAtTime(1, startTime);
                }

                // Keep the decoded samples around so getLevel() can read the
                // chunk actually under the playhead even when scheduled ahead.
                const pcmWindow = {
                    pcm: float32Array,
                    startTime,
                    sampleRate: sr,
                    endTime: startTime + chunkDuration,
                    rms: chunkRms,
                };
                this._pcmWindows.push(pcmWindow);

                let resolveEnded;
                const ended = new Promise((r) => { resolveEnded = r; });
                this._lastSourceEnd = ended;

                // Track for cleanup
                const srcInfo = { source, gainNode };
                this._activeSources.push(srcInfo);

                source.onended = () => {
                    // Clean up
                    const idx = this._activeSources.indexOf(srcInfo);
                    if (idx >= 0) this._activeSources.splice(idx, 1);
                    const w = this._pcmWindows.indexOf(pcmWindow);
                    if (w >= 0) this._pcmWindows.splice(w, 1);
                    try { gainNode.disconnect(); } catch (e) { /* already disconnected */ }
                    resolveEnded();
                };

                source.start(startTime);
                resolve();
            } catch (e) {
                reject(e);
            }
        });
    }

    async _waitForLastSource() {
        // Wait up to 500ms for the last active source to finish
        const deadline = performance.now() + 500;
        while (this._activeSources.length > 0 && performance.now() < deadline) {
            await new Promise(r => setTimeout(r, 10));
        }
    }

    // Legacy: direct play without queue (for backwards compat)
    async playChunk(pcmSource, sampleRate) {
        if (!this.audioContext) this.init();
        this.resume();

        try {
            const int16Array = this._decodePCM(pcmSource);
            if (!int16Array) return;
            const float32Array = new Float32Array(int16Array.length);
            for (let i = 0; i < int16Array.length; i++) {
                float32Array[i] = int16Array[i] / 32768.0;
            }

            const audioBuffer = this.audioContext.createBuffer(1, float32Array.length, sampleRate || 24000);
            audioBuffer.getChannelData(0).set(float32Array);

            const source = this.audioContext.createBufferSource();
            source.buffer = audioBuffer;
            // Analyser alone is silent now; audible legacy playback routes
            // through the destination explicitly.
            source.connect(this.analyser);
            source.connect(this.audioContext.destination);

            return new Promise((resolve) => {
                source.onended = resolve;
                source.start();
            });
        } catch (e) {
            console.error('[Audio] Play error:', e);
        }
    }

    getFrequencyData() {
        if (!this.analyser) return new Uint8Array(0);
        const data = new Uint8Array(this.analyser.frequencyBinCount);
        this.analyser.getByteFrequencyData(data);
        return data;
    }

    stop() {
        this._generation++;
        this.queue = [];
        // Stop all active sources
        for (const src of this._activeSources) {
            try { src.source.stop(); } catch (e) { /* already stopped */ }
            try { src.gainNode.disconnect(); } catch (e) { /* already disconnected */ }
        }
        this._activeSources = [];
        this._pcmWindows = [];
        this._lastSourceEnd = null;
        this._segments = [];
        this._visemeSchedules = [];
        this.playing = false;
        this._draining = false;
        this._utteranceStartCtx = null;
        this._knownDuration = 0;
        this._scheduledSamples = 0;
        this._nextStartTime = 0;
        if (this.onSpeakingEnd) this.onSpeakingEnd();
    }

    // Register the viseme schedule for one spoken sentence. Schedules are
    // bound in arrival order to the sentence segments as their PCM is
    // scheduled, so a schedule that arrives before (or after) its audio still
    // lands on the right sentence.
    queueVisemeSchedule(segments) {
        if (!segments || segments.length === 0) return;
        this._visemeSchedules.push({ segments, segment: null });
        this._bindVisemeSchedules();
    }

    _bindVisemeSchedules() {
        const now = this.audioContext ? this.audioContext.currentTime : 0;
        for (const entry of this._visemeSchedules) {
            if (entry.segment !== null) continue;
            // Earliest live unbound segment: a schedule that arrives late must
            // not steal the next sentence's segment from a finished one.
            const seg = this._segments.find((s) => s.schedule === null && s.endTime > now - 0.05);
            if (!seg) break;
            seg.schedule = entry.segments;
            entry.segment = seg;
        }
        this._visemeSchedules = this._visemeSchedules.filter((e) => e.segment === null);
    }

    // Sentence boundaries from the backend's duration_seconds, in both forms
    // the server sends it: pre-rendered sentences repeat one constant total
    // on every chunk, streamed sentences report a growing cumulative total
    // (previous value + previous chunk). Treating the cumulative form as a
    // new sentence per chunk used to orphan every viseme schedule after the
    // first chunk. A queued schedule is a third signal, so two sentences
    // with an identical duration still split correctly. The segment's own
    // `duration` (the viseme phase denominator) is always the summed PCM
    // duration on the AudioContext timeline, so phase cannot drift from the
    // audible samples even when the reported durations disagree with them.
    _noteScheduledChunk(startTime, chunkDuration, durationSeconds, muted) {
        const duration = durationSeconds > 0 ? durationSeconds : 0;
        const last = this._segments[this._segments.length - 1];
        const pendingSchedule = this._visemeSchedules.length > 0;
        const cumulativeContinuation = !!(last && duration > 0 && last.reportedDuration > 0
            && last.lastChunkDuration > 0
            && Math.abs(duration - (last.reportedDuration + last.lastChunkDuration)) <= 0.05);
        const durationChanged = !!(last && duration > 0 && last.reportedDuration > 0
            && !cumulativeContinuation
            && Math.abs(last.reportedDuration - duration) > 0.05);
        // Constant-form sentence whose PCM sum has reached its reported total.
        // A cumulative continuation also satisfies this trivially (its report
        // IS the sum so far), so it must never split.
        const reportedComplete = !!(last && last.reportedDuration > 0 && !last.cumulative
            && !cumulativeContinuation
            && (last.endTime - last.startTime) >= last.reportedDuration - 0.05);
        const startsNew = !last
            || durationChanged
            || reportedComplete
            || (pendingSchedule && !!last.schedule && startTime >= last.endTime - 0.05);
        if (startsNew) {
            const seg = {
                startTime,
                endTime: startTime + chunkDuration,
                duration: chunkDuration,
                reportedDuration: duration,
                cumulative: false,
                lastChunkDuration: chunkDuration,
                muted: !!muted,
                schedule: null,
            };
            this._segments.push(seg);
            if (this._utteranceStartCtx === null) this._utteranceStartCtx = startTime;
            this._bindVisemeSchedules();
            return;
        }
        last.endTime = startTime + chunkDuration;
        last.duration = last.endTime - last.startTime;
        if (cumulativeContinuation) last.cumulative = true;
        if (duration > 0) last.reportedDuration = duration;
        last.lastChunkDuration = chunkDuration;
    }

    _segmentAt(t) {
        for (const seg of this._segments) {
            if (t >= seg.startTime && t < seg.endTime) return seg;
        }
        return null;
    }

    // The time the user is actually hearing. AudioContext.currentTime is the
    // render clock; the sound reaches the output device outputLatency later
    // (Web Audio spec). A muted mirror follows the host speakers instead, so
    // the browser's output latency does not apply there.
    _audibleTime() {
        if (!this.audioContext) return 0;
        const raw = this.audioContext.currentTime;
        const atRaw = this._segmentAt(raw);
        const latency = atRaw && !atRaw.muted
            ? (this.audioContext.outputLatency || this.audioContext.baseLatency || 0)
            : 0;
        return Math.max(0, raw - latency);
    }

    // ── Lip-sync playback clock ──
    // Viseme schedule and phase for the sentence audible right now, or null
    // between sentences. Renderers must use this instead of a global schedule:
    // chunks are scheduled ahead of playback, so the newest transcript can
    // already describe a later sentence.
    getVisemeState() {
        const at = this._audibleTime();
        const seg = this._segmentAt(at);
        if (!seg || !seg.schedule || !(seg.duration > 0)) return null;
        const elapsedSeconds = Math.max(0, at - seg.startTime);
        return {
            segments: seg.schedule,
            phase: Math.max(0, Math.min(1, elapsedSeconds / seg.duration)),
            duration: seg.duration,
            elapsedSeconds,
            audioTime: at,
        };
    }

    getPlayhead() {
        if (this._utteranceStartCtx === null || !this.audioContext) return 0;
        return Math.max(0, this._audibleTime() - this._utteranceStartCtx);
    }

    // 0..1 RMS of the decoded PCM actually under the playhead. The analyser
    // mirrors audible output only; this reads the scheduled window directly, so
    // it stays sample-accurate for muted (local-speaker) mirrors too. Returns 0
    // when no chunk is playing so callers can fall back to the analyser.
    getLevel() {
        // A suspended context is not advancing the playhead, so nothing is
        // actually playing: let the caller fall back to the analyser.
        if (!this.audioContext || this.audioContext.state !== 'running' || this._pcmWindows.length === 0) return 0;
        const now = this._audibleTime();
        let win = null;
        for (const w of this._pcmWindows) {
            if (now >= w.startTime && now < w.endTime) { win = w; break; }
        }
        if (!win) return 0;

        const sr = win.sampleRate || 24000;
        const pos = Math.floor((now - win.startTime) * sr);
        // ~20ms window around the playhead; small and allocation-free.
        const half = Math.max(1, Math.floor(sr * 0.01));
        const from = Math.max(0, pos - half);
        const to = Math.min(win.pcm.length, pos + half);
        if (to <= from) return 0;

        let sum = 0;
        for (let i = from; i < to; i++) {
            const v = win.pcm[i];
            sum += v * v;
        }
        return Math.min(1, Math.sqrt(sum / (to - from)));
    }

    getKnownDuration() {
        return this._knownDuration;
    }
}
