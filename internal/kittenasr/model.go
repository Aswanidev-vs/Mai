package kittenasr

import (
	"fmt"
	"log"
	"math"
	"path/filepath"
	"strings"

	ort "github.com/yalue/onnxruntime_go"
)

// Config selects the model files and runtime options.
type Config struct {
	ModelDir      string
	ConvFrontend  string // default conv_frontend.onnx
	Encoder       string // default encoder.int8.onnx
	Decoder       string // default decoder.int8.onnx
	Tokenizer     string // default tokenizer
	NumThreads    int
	Provider      string // "cpu" (default), "cuda", ...
	SharedLibrary string // onnxruntime DLL, when the process has not loaded it

	// SystemPrompt is the system message; the enhanced checkpoints expect
	// "Reference Transcript: \nEnriched Transcript:" by default.
	SystemPrompt string
	// Language (e.g. "English") appends a Qwen3-style
	// "language <Language><asr_text>" scaffold. Kitten's own chat template
	// has none, so it is off unless set here.
	Language     string
	MaxNewTokens int // default 384
	MaxTotalLen  int // default 1024 (the export's cache length)
	Debug        bool
}

// Decoder dimensions, fixed by the export.
const (
	numLayers  = 28
	numKVHeads = 8
	headDim    = 128
	eosToken   = 151645 // <|im_end|>
	melChunk   = 100    // mel frames per conv-frontend chunk (sherpa kQwen3ChunkSize)
	melBins    = 128
)

// promptIDs are the special tokens the prompt is built from.
type promptIDs struct {
	imStart, imEnd, user, assistant, newline int
	audioStart, audioEnd, audioPad, asrText  int
}

// Model holds the three ONNX sessions and the tokenizer.
type Model struct {
	frontend *ort.DynamicAdvancedSession
	encoder  *ort.DynamicAdvancedSession
	decoder  *ort.DynamicAdvancedSession
	tok      *tokenizer
	ids      promptIDs
	ownsEnv  bool

	systemPrompt string
	language     string
	maxNewTokens int
	maxTotalLen  int
	debug        bool
}

// Load opens the model files. onnxruntime is initialized if the process has
// not already done it; Close releases it only in that case.
func Load(cfg Config) (*Model, error) {
	m := &Model{
		systemPrompt: orDefault(cfg.SystemPrompt, "Reference Transcript: \nEnriched Transcript:"),
		language:     cfg.Language,
		maxNewTokens: cfg.MaxNewTokens,
		maxTotalLen:  cfg.MaxTotalLen,
		debug:        cfg.Debug,
	}
	if m.maxNewTokens <= 0 {
		m.maxNewTokens = 384
	}
	if m.maxTotalLen <= 0 {
		m.maxTotalLen = maxCacheLen
	}
	if m.maxTotalLen > maxCacheLen {
		m.maxTotalLen = maxCacheLen
	}
	if !ort.IsInitialized() {
		if cfg.SharedLibrary != "" {
			ort.SetSharedLibraryPath(cfg.SharedLibrary)
		}
		if err := ort.InitializeEnvironment(); err != nil {
			return nil, fmt.Errorf("initialize onnxruntime: %w", err)
		}
		m.ownsEnv = true
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		m.Close()
		return nil, err
	}
	threads := cfg.NumThreads
	if threads < 1 {
		threads = 1
	}
	if err := opts.SetIntraOpNumThreads(threads); err != nil {
		m.Close()
		return nil, err
	}
	if p := cfg.Provider; p != "" && p != "cpu" {
		if err := opts.AppendExecutionProvider(p, map[string]string{}); err != nil {
			m.Close()
			return nil, err
		}
	}
	frontend := resolve(cfg.ModelDir, orDefault(cfg.ConvFrontend, "conv_frontend.onnx"))
	encoder := resolve(cfg.ModelDir, orDefault(cfg.Encoder, "encoder.int8.onnx"))
	decoder := resolve(cfg.ModelDir, orDefault(cfg.Decoder, "decoder.int8.onnx"))
	if m.frontend, err = ort.NewDynamicAdvancedSession(frontend, []string{"input_features"}, []string{"conv_output"}, opts); err != nil {
		opts.Destroy()
		m.Close()
		return nil, err
	}
	if m.encoder, err = ort.NewDynamicAdvancedSession(encoder,
		[]string{"input_features", "feature_attention_mask"}, []string{"audio_features"}, opts); err != nil {
		opts.Destroy()
		m.Close()
		return nil, err
	}
	decIn := []string{"input_ids", "audio_features", "attention_mask", "cache_position"}
	decOut := []string{"logits"}
	for l := 0; l < numLayers; l++ {
		decIn = append(decIn, fmt.Sprintf("cache_key_%d", l), fmt.Sprintf("cache_value_%d", l))
		decOut = append(decOut, fmt.Sprintf("key_delta_%d", l), fmt.Sprintf("value_delta_%d", l))
	}
	if m.decoder, err = ort.NewDynamicAdvancedSession(decoder, decIn, decOut, opts); err != nil {
		opts.Destroy()
		m.Close()
		return nil, err
	}
	opts.Destroy()
	if m.tok, err = loadTokenizer(resolve(cfg.ModelDir, orDefault(cfg.Tokenizer, "tokenizer"))); err != nil {
		m.Close()
		return nil, err
	}
	if err := m.resolvePromptIDs(); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

// resolvePromptIDs looks up the prompt tokens in the vocabulary.
func (m *Model) resolvePromptIDs() error {
	lookup := func(name, tok string) (int, error) {
		id := m.tok.id(tok)
		if id < 0 {
			return 0, fmt.Errorf("token %q (%s) not in the vocabulary", tok, name)
		}
		return id, nil
	}
	var err error
	for _, p := range []struct {
		dst  *int
		name string
		tok  string
	}{
		{&m.ids.imStart, "im_start", "<|im_start|>"},
		{&m.ids.imEnd, "im_end", "<|im_end|>"},
		{&m.ids.user, "user", "user"},
		{&m.ids.assistant, "assistant", "assistant"},
		{&m.ids.newline, "newline", "Ċ"},
		{&m.ids.audioStart, "audio_start", "<|audio_start|>"},
		{&m.ids.audioEnd, "audio_end", "<|audio_end|>"},
		{&m.ids.audioPad, "audio_pad", "<|audio_pad|>"},
		{&m.ids.asrText, "asr_text", "<asr_text>"},
	} {
		if *p.dst, err = lookup(p.name, p.tok); err != nil {
			return err
		}
	}
	return nil
}

// Close releases the sessions and, if Load initialized it, onnxruntime.
func (m *Model) Close() {
	for _, s := range []**ort.DynamicAdvancedSession{&m.frontend, &m.encoder, &m.decoder} {
		if *s != nil {
			(*s).Destroy()
			*s = nil
		}
	}
	if m.ownsEnv && ort.IsInitialized() {
		ort.DestroyEnvironment()
		m.ownsEnv = false
	}
}

// Transcribe recognizes one utterance of mono 16 kHz audio.
func (m *Model) Transcribe(samples []float32) (string, error) {
	mel := logMel(samples)
	if len(mel) == 0 {
		return "", nil
	}
	frames, bins := len(mel), len(mel[0])
	feat := make([]float32, frames*bins)
	for i, row := range mel {
		copy(feat[i*bins:], row)
	}
	featT, err := ort.NewTensor(ort.NewShape(1, int64(frames), int64(bins)), feat)
	if err != nil {
		return "", err
	}
	defer featT.Destroy()
	convOut := []ort.Value{nil}
	if err := m.frontend.Run([]ort.Value{featT}, convOut); err != nil {
		return "", fmt.Errorf("conv frontend: %w", err)
	}
	conv, ok := convOut[0].(*ort.Tensor[float32])
	if !ok {
		return "", fmt.Errorf("conv frontend returned %T", convOut[0])
	}
	defer conv.Destroy()
	convShape := conv.GetShape()
	convLen := int(convShape[1])

	// The conv frontend pads the last mel chunk; only the first
	// featToAudioTokens(frames) conv frames are real audio.
	expected := featToAudioTokens(frames, melChunk)
	validFrames := minInt(expected, convLen)
	maskData := make([]bool, convLen)
	for i := 0; i < validFrames; i++ {
		maskData[i] = true
	}
	maskT, err := ort.NewTensor(ort.NewShape(1, convShape[1]), maskData)
	if err != nil {
		return "", err
	}
	defer maskT.Destroy()
	encOut := []ort.Value{nil}
	if err := m.encoder.Run([]ort.Value{conv, maskT}, encOut); err != nil {
		return "", fmt.Errorf("encoder: %w", err)
	}
	audio, ok := encOut[0].(*ort.Tensor[float32])
	if !ok {
		return "", fmt.Errorf("encoder returned %T", encOut[0])
	}
	defer audio.Destroy()

	// Drop trailing all-zero encoder rows (chunk padding), then cap the
	// audio length at the valid-frame count and the total-length budget.
	audioLen := trimAudioLen(audio.GetData(), int(audio.GetShape()[2]))
	audioLen = minInt(audioLen, validFrames)

	promptBefore := m.tok.encode("<|im_start|>system\n" + m.systemPrompt +
		"<|im_end|>\n<|im_start|>user\n<|audio_start|>")
	promptAfter := m.tok.encode("<|audio_end|><|im_end|>\n<|im_start|>assistant\n")
	if m.language != "" {
		promptAfter = append(promptAfter, m.tok.encode("language "+m.language)...)
		promptAfter = append(promptAfter, m.ids.asrText)
	}
	if room := m.maxTotalLen - len(promptBefore) - len(promptAfter); room >= 0 && audioLen > room {
		audioLen = room
	}
	if audioLen <= 0 {
		return "", nil
	}
	if int(audio.GetShape()[1]) != audioLen {
		trimmed, terr := sliceAudio(audio.GetData(), int(audio.GetShape()[2]), audioLen)
		if terr != nil {
			return "", terr
		}
		defer trimmed.Destroy()
		audio = trimmed
	}

	prompt := make([]int64, 0, len(promptBefore)+audioLen+len(promptAfter))
	for _, id := range promptBefore {
		prompt = append(prompt, int64(id))
	}
	for i := 0; i < audioLen; i++ {
		prompt = append(prompt, int64(m.ids.audioPad))
	}
	for _, id := range promptAfter {
		prompt = append(prompt, int64(id))
	}
	seqLen := len(prompt)
	if m.debug {
		log.Printf("kittenasr: mel=%d conv=%d expected=%d valid=%d enc=[%d %d] audioLen=%d prompt=%d", frames, convLen, expected, validFrames, audio.GetShape()[1], audio.GetShape()[2], audioLen, seqLen)
		ids := make([]int, len(promptBefore))
		copy(ids, promptBefore)
		log.Printf("kittenasr: mel[0][:4]=%v convAbsMax=%g encAbsMax=%g", feat[:4], absMax(conv.GetData()), absMax(audio.GetData()))
		log.Printf("kittenasr: promptBefore=%q", m.tok.decode(ids))
		idsAfter := make([]int, len(promptAfter))
		copy(idsAfter, promptAfter)
		log.Printf("kittenasr: promptAfter=%q padId=%d asrTextId=%d promptIds=%v", m.tok.decode(idsAfter), m.ids.audioPad, m.ids.asrText, prompt[:12])
	}

	caches := newCaches()
	var generated []int
	for step := 0; ; step++ {
		var ids []int64
		var pos []int64
		if step == 0 {
			ids = prompt
			for i := 0; i < seqLen; i++ {
				pos = append(pos, int64(i))
			}
		} else {
			ids = []int64{int64(generated[len(generated)-1])}
			pos = []int64{int64(seqLen + step - 1)}
		}
		mask := make([]int64, seqLen+step)
		for i := range mask {
			mask[i] = 1
		}
		out, err := m.decodeStep(ids, audio, mask, pos, caches)
		if err != nil {
			return "", err
		}
		next := argmax(out)
		if m.debug {
			log.Printf("kittenasr: step=%d tok=%d %q", step, next, m.tok.decode([]int{next}))
		}
		if next == eosToken || len(generated) >= m.maxNewTokens || seqLen+step >= maxCacheLen {
			break
		}
		generated = append(generated, next)
	}
	// The model may repeat the "language …<asr_text>" scaffold; strip a
	// leading one, mirroring the reference decoder.
	if asrIdx := indexOf(generated, m.ids.asrText, 16); asrIdx > 0 {
		prefix := m.tok.decode(generated[:asrIdx+1])
		if strings.HasPrefix(prefix, "language ") && strings.HasSuffix(prefix, "<asr_text>") {
			generated = generated[asrIdx+1:]
		}
	}
	return m.tok.decode(generated), nil
}

// maxCacheLen is the decoder's fixed KV-cache length (the exported cache
// tensors are [1, 1024, 8, 128]).
const maxCacheLen = 1024

// newCaches allocates the zeroed KV cache for every layer.
func newCaches() [][]float32 {
	c := make([][]float32, numLayers*2)
	for i := range c {
		c[i] = make([]float32, maxCacheLen*numKVHeads*headDim)
	}
	return c
}

// decodeStep runs one decoder pass, writing the returned KV deltas into the
// fixed-size caches at the current position, and returns the logits of the
// last position.
func (m *Model) decodeStep(ids []int64, audio ort.Value, mask, pos []int64, caches [][]float32) ([]float32, error) {
	idsT, err := ort.NewTensor(ort.NewShape(1, int64(len(ids))), ids)
	if err != nil {
		return nil, err
	}
	defer idsT.Destroy()
	maskT, err := ort.NewTensor(ort.NewShape(1, int64(len(mask))), mask)
	if err != nil {
		return nil, err
	}
	defer maskT.Destroy()
	posT, err := ort.NewTensor(ort.NewShape(int64(len(pos))), pos)
	if err != nil {
		return nil, err
	}
	defer posT.Destroy()

	inputs := make([]ort.Value, 0, 4+2*numLayers)
	inputs = append(inputs, idsT, audio, maskT, posT)
	cacheTensors := make([]*ort.Tensor[float32], 0, 2*numLayers)
	defer func() {
		for _, c := range cacheTensors {
			c.Destroy()
		}
	}()
	for l := 0; l < numLayers*2; l++ {
		t, err := ort.NewTensor(ort.NewShape(1, maxCacheLen, numKVHeads, headDim), caches[l])
		if err != nil {
			return nil, err
		}
		cacheTensors = append(cacheTensors, t)
		inputs = append(inputs, t)
	}
	outputs := make([]ort.Value, 1+2*numLayers)
	if err := m.decoder.Run(inputs, outputs); err != nil {
		return nil, fmt.Errorf("decoder: %w", err)
	}
	defer func() {
		for _, o := range outputs {
			if o != nil {
				o.Destroy()
			}
		}
	}()
	logitsT, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, fmt.Errorf("decoder logits are %T", outputs[0])
	}
	data := logitsT.GetData()
	vocab := int(logitsT.GetShape()[2])
	last := append([]float32(nil), data[len(data)-vocab:]...)
	for l := 0; l < numLayers*2; l++ {
		d, ok := outputs[1+l].(*ort.Tensor[float32])
		if !ok {
			return nil, fmt.Errorf("decoder cache %d is %T", l, outputs[1+l])
		}
		// The deltas cover the positions just decoded; write them into the
		// fixed cache at the first position of this pass.
		start := int(pos[0]) * numKVHeads * headDim
		copy(caches[l][start:], d.GetData())
	}
	return last, nil
}

// argmax returns the index of the largest value.
func argmax(v []float32) int {
	best := 0
	for i := 1; i < len(v); i++ {
		if v[i] > v[best] {
			best = i
		}
	}
	return best
}

// featToAudioTokens maps a mel frame count to the conv frontend's output
// (audio token) count, replicating sherpa's FeatToAudioTokensLen: full
// chunks of chunkSize frames go through three stride-2 stages, the tail
// chunk through three (n-1)/2+1 stages.
func featToAudioTokens(featLen, chunkSize int) int {
	if featLen <= 0 || chunkSize <= 0 {
		return 0
	}
	conv3 := func(n int) int {
		x := (n + 1) / 2
		x = (x + 1) / 2
		return (x + 1) / 2
	}
	afterCNN := func(x int) int {
		if x <= 0 {
			return 0
		}
		x = (x-1)/2 + 1
		x = (x-1)/2 + 1
		return (x-1)/2 + 1
	}
	out := (featLen / chunkSize) * conv3(chunkSize)
	if rem := featLen % chunkSize; rem > 0 {
		out += afterCNN(rem)
	}
	if out < 0 {
		return 0
	}
	return out
}

// trimAudioLen returns the number of leading encoder rows that are not
// all-zero (rows past the real audio come from chunk padding).
func trimAudioLen(data []float32, width int) int {
	if width <= 0 {
		return 0
	}
	for row := len(data)/width - 1; row >= 0; row-- {
		best := float32(0)
		for _, v := range data[row*width : (row+1)*width] {
			if a := float32(math.Abs(float64(v))); a > best {
				best = a
			}
		}
		if best > 1e-6 {
			return row + 1
		}
	}
	return 0
}

// sliceAudio copies the first rows rows of an [1, N, H] float tensor.
func sliceAudio(data []float32, width, rows int) (*ort.Tensor[float32], error) {
	return ort.NewTensor(ort.NewShape(1, int64(rows), int64(width)), data[:rows*width])
}

// absMax returns the largest absolute value in data.
func absMax(data []float32) float32 {
	best := float32(0)
	for _, v := range data {
		if a := float32(math.Abs(float64(v))); a > best {
			best = a
		}
	}
	return best
}

func indexOf(ids []int, want, limit int) int {
	for i, id := range ids {
		if i >= limit {
			break
		}
		if id == want {
			return i
		}
	}
	return -1
}

func resolve(dir, file string) string {
	if dir == "" {
		return file
	}
	if file == "" {
		return dir
	}
	return filepath.Join(dir, file)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
