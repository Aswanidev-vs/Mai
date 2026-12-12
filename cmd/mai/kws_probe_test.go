package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/sherpa_onnx"
	"github.com/user/mai/pkg/models"
	"gopkg.in/yaml.v3"
)

// KWS measurement harness (diagnostic, not a unit suite): feeds wake-word
// clips through the production spotter config and reports detection latency
// and false alarms, so per-keyword "#" thresholds are tuned from data
// instead of guesses.
//
// Clips live in <repo>/testdata/kws_clips (or $MAI_KWS_CLIPS):
//
//	wake_*.wav — must trigger at least one keyword detection
//	neg_*.wav  — must trigger none (TV, fan noise, the word "my" in speech)
//
// 16 kHz mono WAVs. Record several takes at your normal distance/volume.
//
// Run with:
//
//	MAI_KWS_PROBE=1 go test ./cmd/mai -run TestProbeKWSWakeClips -v -timeout 10m .
func TestProbeKWSWakeClips(t *testing.T) {
	if os.Getenv("MAI_KWS_PROBE") == "" {
		t.Skip("KWS probe; set MAI_KWS_PROBE=1 and provide clips (see file header)")
	}
	root := probeRepoRoot()
	clipsDir := os.Getenv("MAI_KWS_CLIPS")
	if clipsDir == "" {
		clipsDir = filepath.Join(root, "testdata", "kws_clips")
	}
	entries, err := os.ReadDir(clipsDir)
	if err != nil {
		t.Skipf("no KWS clips at %s: %v", clipsDir, err)
	}
	var clips []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".wav") {
			clips = append(clips, filepath.Join(clipsDir, e.Name()))
		}
	}
	if len(clips) == 0 {
		t.Skipf("no .wav clips in %s", clipsDir)
	}
	sort.Strings(clips)

	data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Skipf("no config.yaml: %v", err)
	}
	var cfg models.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("config.yaml: %v", err)
	}
	abs := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(root, p)
	}
	kwsCfg := sherpa.KeywordSpotterConfig{}
	kwsCfg.ModelConfig.Transducer.Encoder = abs(join(cfg.KWS.ModelDir, cfg.KWS.Encoder))
	kwsCfg.ModelConfig.Transducer.Decoder = abs(join(cfg.KWS.ModelDir, cfg.KWS.Decoder))
	kwsCfg.ModelConfig.Transducer.Joiner = abs(join(cfg.KWS.ModelDir, cfg.KWS.Joiner))
	kwsCfg.ModelConfig.Tokens = abs(join(cfg.KWS.ModelDir, cfg.KWS.Tokens))
	kwsCfg.KeywordsBuf = strings.ReplaceAll(cfg.KWS.Keywords, ",", "\n")
	kwsCfg.KeywordsBufSize = len(kwsCfg.KeywordsBuf)
	kwsCfg.KeywordsThreshold = 0.25
	kwsCfg.ModelConfig.NumThreads = cfg.KWS.NumThreads
	kwsCfg.ModelConfig.Provider = cfg.KWS.Provider

	spotter := sherpa.NewKeywordSpotter(&kwsCfg)
	if spotter == nil {
		t.Fatal("failed to create keyword spotter (check model paths in config.yaml)")
	}
	defer sherpa.DeleteKeywordSpotter(spotter)

	for _, clip := range clips {
		name := filepath.Base(clip)
		wave := sherpa.ReadWave(clip)
		if wave == nil {
			t.Errorf("%s: cannot read wav", name)
			continue
		}
		if wave.SampleRate != 16000 {
			t.Errorf("%s: sample rate %d, want 16000", name, wave.SampleRate)
			continue
		}
		stream := sherpa.NewKeywordStream(spotter)
		if stream == nil {
			t.Fatalf("%s: nil stream", name)
		}
		type hit struct {
			keyword string
			atSec   float64
		}
		var hits []hit
		const chunk = 400 // 25 ms at 16 kHz, same as the live pipeline
		fed := 0
		for fed < len(wave.Samples) {
			end := fed + chunk
			if end > len(wave.Samples) {
				end = len(wave.Samples)
			}
			stream.AcceptWaveform(16000, wave.Samples[fed:end])
			fed = end
			for n := 0; spotter.IsReady(stream) && n < 64; n++ {
				spotter.Decode(stream)
				if kw := spotter.GetResult(stream).Keyword; kw != "" {
					hits = append(hits, hit{kw, float64(fed) / 16000})
					spotter.Reset(stream)
				}
			}
		}
		sherpa.DeleteOnlineStream(stream)

		detail := "none"
		if len(hits) > 0 {
			parts := make([]string, len(hits))
			for i, h := range hits {
				parts[i] = fmt.Sprintf("%s@%.2fs", h.keyword, h.atSec)
			}
			detail = strings.Join(parts, ", ")
		}
		t.Logf("%-28s dur=%.2fs detections=%d [%s]", name, float64(len(wave.Samples))/16000, len(hits), detail)
		switch {
		case strings.HasPrefix(name, "wake_"):
			if len(hits) == 0 {
				t.Errorf("%s: wake clip produced NO detection", name)
			}
		case strings.HasPrefix(name, "neg_"):
			if len(hits) > 0 {
				t.Errorf("%s: negative clip false-triggered %d time(s)", name, len(hits))
			}
		}
	}
}
