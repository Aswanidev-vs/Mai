package kittenasr

import (
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// PureConfig selects the safetensors checkpoint and prompting options for
// the pure-Go engine (no ONNX Runtime, no sherpa-onnx).
type PureConfig struct {
	WeightsPath  string // model.safetensors
	TokenizerDir string // default: <weights dir>/tokenizer, else <weights dir>
	Reference    string // reference transcript conditioning ("" = audio only)
	Language     string // force "language X<asr_text>" scaffold; "" = auto-detect
	Accent       string // set the enriched [Accent='...'] tag (e.g. "indian-english"); "" = model's own
	MaxNewTokens int    // default 448
	Debug        bool
}

// Pure is the pure-Go Kitten-ASR engine over safetensors weights.
type Pure struct {
	w            *weights
	tok          *tokenizer
	ids          promptIDs
	reference    string
	language     string
	accent       string
	maxNewTokens int
	debug        bool
}

// LoadPure loads the safetensors checkpoint and tokenizer.
func LoadPure(cfg PureConfig) (*Pure, error) {
	if cfg.WeightsPath == "" {
		return nil, fmt.Errorf("kittenasr: WeightsPath is empty")
	}
	w, err := loadWeights(cfg.WeightsPath)
	if err != nil {
		return nil, err
	}
	tokDir := cfg.TokenizerDir
	if tokDir == "" {
		base := filepath.Dir(cfg.WeightsPath)
		if _, err := os.Stat(filepath.Join(base, "tokenizer", "vocab.json")); err == nil {
			tokDir = filepath.Join(base, "tokenizer")
		} else {
			tokDir = base
		}
	}
	tok, err := loadTokenizer(tokDir)
	if err != nil {
		return nil, err
	}
	p := &Pure{w: w, tok: tok, reference: cfg.Reference, language: cfg.Language, accent: cfg.Accent,
		maxNewTokens: cfg.MaxNewTokens, debug: cfg.Debug}
	if p.maxNewTokens <= 0 {
		p.maxNewTokens = 448
	}
	if err := p.resolveIDs(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Pure) resolveIDs() error {
	lookup := func(name, tok string) (int, error) {
		id := p.tok.id(tok)
		if id < 0 {
			return 0, fmt.Errorf("token %q (%s) not in the vocabulary", tok, name)
		}
		return id, nil
	}
	var err error
	for _, it := range []struct {
		dst  *int
		name string
		tok  string
	}{
		{&p.ids.imStart, "im_start", "<|im_start|>"},
		{&p.ids.imEnd, "im_end", "<|im_end|>"},
		{&p.ids.user, "user", "user"},
		{&p.ids.assistant, "assistant", "assistant"},
		{&p.ids.newline, "newline", "Ċ"},
		{&p.ids.audioStart, "audio_start", "<|audio_start|>"},
		{&p.ids.audioEnd, "audio_end", "<|audio_end|>"},
		{&p.ids.audioPad, "audio_pad", "<|audio_pad|>"},
		{&p.ids.asrText, "asr_text", "<asr_text>"},
	} {
		if *it.dst, err = lookup(it.name, it.tok); err != nil {
			return err
		}
	}
	return nil
}

// systemPrompt builds the enriched-checkpoint system message.
func (p *Pure) systemPrompt() string {
	return "Reference Transcript: " + strings.TrimSpace(p.reference) + "\nEnriched Transcript:"
}

// Transcribe recognizes one utterance and returns plain text (markup stripped).
func (p *Pure) Transcribe(samples []float32) (string, error) {
	enriched, err := p.TranscribeEnriched(samples)
	if err != nil {
		return "", err
	}
	return StripMarkup(enriched), nil
}

// TranscribeEnriched recognizes one utterance and returns the enriched
// transcript (inline tags kept, language scaffold removed). Audio longer
// than 30 s is split at quiet points near each 30 s boundary (like kittenml)
// and the results joined with a space.
func (p *Pure) TranscribeEnriched(samples []float32) (string, error) {
	var parts []string
	for _, chunk := range splitLongAudio(samples) {
		text, err := p.transcribeChunk(chunk)
		if err != nil {
			return "", err
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " "), nil
}

// splitLongAudio splits audio into <=30 s chunks at the quietest 200 ms
// window within the 5 s before each 30 s boundary, so cuts land in pauses
// rather than mid-word.
func splitLongAudio(samples []float32) [][]float32 {
	const maxChunk = 480000 // 30 s at 16 kHz
	if len(samples) <= maxChunk {
		return [][]float32{samples}
	}
	const frame = 160 // 10 ms
	nFrames := len(samples) / frame
	energy := make([]float64, nFrames+1)
	for i := 0; i < nFrames; i++ {
		var s float64
		for _, v := range samples[i*frame : (i+1)*frame] {
			s += float64(v) * float64(v)
		}
		energy[i+1] = energy[i] + s
	}
	const win = 20 // 200 ms
	target := maxChunk / frame
	lo := maxInt(1, target-500)
	hi := minInt(nFrames-win, target)
	best, bestE := target, math.Inf(1)
	for f := lo; f <= hi; f++ {
		if e := energy[f+win] - energy[f]; e < bestE {
			bestE, best = e, f
		}
	}
	split := minInt(maxInt(best*frame, 1), len(samples)-1)
	out := splitLongAudio(samples[:split])
	return append(out, splitLongAudio(samples[split:])...)
}

func (p *Pure) transcribeChunk(samples []float32) (string, error) {
	tStart := time.Now()
	mel := logMel(samples)
	if len(mel) == 0 {
		return "", nil
	}
	audio := p.w.audioFeatures(mel)
	audioLen := len(audio) / audioOutDim
	if p.debug {
		log.Printf("kittenasr(pure): mel=%d audioTokens=%d audioAbsMax=%g encoder=%s", len(mel), audioLen, absMax(audio), time.Since(tStart).Round(time.Millisecond))
	}

	before := p.tok.encode("<|im_start|>system\n" + p.systemPrompt() +
		"<|im_end|>\n<|im_start|>user\n<|audio_start|>")
	after := p.tok.encode("<|audio_end|><|im_end|>\n<|im_start|>assistant\n")
	if p.language != "" {
		after = append(after, p.tok.encode("language "+p.language)...)
		after = append(after, p.ids.asrText)
	}
	prompt := make([]int, 0, len(before)+audioLen+len(after))
	prompt = append(prompt, before...)
	for i := 0; i < audioLen; i++ {
		prompt = append(prompt, p.ids.audioPad)
	}
	prompt = append(prompt, after...)

	dec := newDecoder(p.w, len(prompt)+p.maxNewTokens+1)
	emb := make([]float32, textHidden)
	embs := make([]float32, len(prompt)*textHidden)
	audioRow := 0
	for pos, tokID := range prompt {
		row := embs[pos*textHidden : (pos+1)*textHidden]
		if tokID == p.ids.audioPad {
			copy(row, audio[audioRow*audioOutDim:(audioRow+1)*audioOutDim])
			audioRow++
		} else {
			copy(row, p.w.embed[tokID*textHidden:(tokID+1)*textHidden])
		}
	}
	dec.prefill(embs, len(prompt))
	tPrefill := time.Since(tStart)
	hidden := embs[(len(prompt)-1)*textHidden:]
	next := argmaxLogits(p.w.embed, hidden)
	var generated []int
	for len(generated) < p.maxNewTokens {
		if next == p.ids.imEnd {
			break
		}
		generated = append(generated, next)
		if p.debug && len(generated) <= 20 {
			log.Printf("kittenasr(pure): step=%d tok=%d %q", len(generated)-1, next, p.tok.decode([]int{next}))
		}
		copy(emb, p.w.embed[next*textHidden:(next+1)*textHidden])
		hidden = dec.step(emb, len(prompt)+len(generated)-1)
		next = argmaxLogits(p.w.embed, hidden)
	}
	if p.debug {
		genDur := time.Since(tStart) - tPrefill
		tps := 0.0
		if genDur > 0 {
			tps = float64(len(generated)) / genDur.Seconds()
		}
		log.Printf("kittenasr(pure): prefill=%s generate=%s tokens=%d (%.1f tok/s) total=%s", tPrefill.Round(time.Millisecond), genDur.Round(time.Millisecond), len(generated), tps, time.Since(tStart).Round(time.Millisecond))
	}
	raw := p.tok.decode(generated)
	return applyAccent(ParseASROutput(raw), p.accent), nil
}

var accentTagRe = regexp.MustCompile(`(?i)\[Accent\s*=\s*('[^']*'|"[^"]*"|[^\]]*)\]`)

// applyAccent sets the enriched transcript's accent tag to accent (e.g.
// "indian-english"), replacing the model's own tag or appending one when
// absent. Empty accent leaves the text unchanged. This relabels metadata
// only; it does not change recognition.
func applyAccent(s, accent string) string {
	if accent == "" {
		return s
	}
	tag := "[Accent='" + accent + "']"
	if accentTagRe.MatchString(s) {
		return accentTagRe.ReplaceAllString(s, tag)
	}
	return strings.TrimSpace(s) + " " + tag
}

// ParseASROutput strips the model's language scaffold
// ("language X<asr_text>" or "language X\n") from raw generated text.
func ParseASROutput(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "<asr_text>"); i >= 0 {
		return strings.TrimSpace(s[i+len("<asr_text>"):])
	}
	if nl := strings.Index(s, "\nlanguage "); nl >= 0 {
		rest := s[nl+1:]
		if nl2 := strings.Index(rest, "\n"); nl2 >= 0 {
			return strings.TrimSpace(rest[nl2+1:])
		}
	}
	return s
}

var (
	tagRe        = regexp.MustCompile(`\[/?[^\[\]=]+(=[^\]]*)?\]`)
	emphasisRe   = regexp.MustCompile(`\({1,3}|\){1,3}`)
	spacePunctRe = regexp.MustCompile(`\s+([,.;:!?])`)
	spaceRunRe   = regexp.MustCompile(`\s+`)
)

// StripMarkup removes Kitten enriched markup, keeping the spoken words:
// emotion/delivery span tags vanish, pause/non-verbal/accent tags become a
// space, emphasis parentheses are removed.
func StripMarkup(s string) string {
	s = tagRe.ReplaceAllStringFunc(s, func(tag string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(tag, "["), "]")
		inner = strings.TrimPrefix(inner, "/")
		name := strings.ToLower(strings.TrimSpace(inner))
		if strings.Contains(inner, "=") || strings.HasPrefix(name, "pause") {
			return " "
		}
		switch name {
		case "breath", "chuckle", "cough", "cry", "gasp", "groan", "hmm", "laugh",
			"other_vocalization", "sigh", "sniff", "sob", "throat_clear", "ugh", "yawn":
			return " "
		}
		return ""
	})
	s = emphasisRe.ReplaceAllString(s, "")
	s = spacePunctRe.ReplaceAllString(s, "$1")
	s = spaceRunRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}
