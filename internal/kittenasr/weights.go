package kittenasr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/user/mai/internal/safetensors"
)

// Model dimensions from the checkpoint config (thinker_config).
const (
	audioModelDim   = 896
	audioLayers     = 18
	audioHeads      = 14
	audioFFN        = 3584
	audioDownsample = 480 // conv channels / hidden
	audioOutDim     = 1024
	convChunk       = 100 // mel frames per conv-frontend chunk (n_window*2)
	tokensPerChunk  = 13  // conv output tokens per chunk
	windowAfterCNN  = 104 // encoder attention block size in tokens

	textHidden   = 1024
	textLayers   = 28
	textHeads    = 16
	textKVHeads  = 8
	textHeadDim  = 128
	textFFN      = 3072
	vocabSize    = 151936
	rmsEps       = 1e-6
	layerNormEps = 1e-5
	ropeTheta    = 1e6
	audioTokID   = 151676 // <|audio_pad|>
)

type encLayerW struct {
	ln1W, ln1B []float32
	qW, qB     []float32
	kW, kB     []float32
	vW, vB     []float32
	oW, oB     []float32
	ln2W, ln2B []float32
	fc1W, fc1B []float32
	fc2W, fc2B []float32
}

type decLayerW struct {
	inLnW   []float32
	qW      []float32 // [2048,1024]
	kW      []float32 // [1024,1024]
	vW      []float32 // [1024,1024]
	oW      []float32 // [1024,2048]
	qNormW  []float32
	kNormW  []float32
	postLnW []float32
	gateW   []float32 // [3072,1024]
	upW     []float32
	downW   []float32 // [1024,3072]
}

type weights struct {
	conv1W, conv1B   []float32
	conv2W, conv2B   []float32
	conv3W, conv3B   []float32
	convOutW         []float32 // [896, 7680]
	lnPostW, lnPostB []float32
	proj1W, proj1B   []float32
	proj2W, proj2B   []float32
	enc              []encLayerW

	embed []float32 // [vocab, 1024], also lm_head (tied)
	normW []float32
	dec   []decLayerW
}

// loadWeights reads a safetensors checkpoint into typed float32 weight slices.
// If a quant_meta.json sits beside the checkpoint (KittenML packed int4/int8
// build), listed tensors are dequantized exactly as the reference loader does:
// MSB-first packed values along each row, per-group fp16 (q - zero) * scale.
func loadWeights(path string) (*weights, error) {
	f, err := safetensors.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	quant, err := loadQuantMeta(filepath.Join(filepath.Dir(path), "quant_meta.json"))
	if err != nil {
		return nil, err
	}
	get := func(name string) ([]float32, error) {
		if entry, ok := quant[name]; ok {
			return dequantize(f, name, entry)
		}
		t := f.Get(name)
		if t == nil {
			return nil, fmt.Errorf("kittenasr: checkpoint missing tensor %q", name)
		}
		return t.Float32(), nil
	}
	w := &weights{}
	ap := "thinker.audio_tower."
	mp := "thinker.model."
	for _, g := range []struct {
		dst  *[]float32
		name string
	}{
		{&w.conv1W, ap + "conv2d1.weight"}, {&w.conv1B, ap + "conv2d1.bias"},
		{&w.conv2W, ap + "conv2d2.weight"}, {&w.conv2B, ap + "conv2d2.bias"},
		{&w.conv3W, ap + "conv2d3.weight"}, {&w.conv3B, ap + "conv2d3.bias"},
		{&w.convOutW, ap + "conv_out.weight"},
		{&w.lnPostW, ap + "ln_post.weight"}, {&w.lnPostB, ap + "ln_post.bias"},
		{&w.proj1W, ap + "proj1.weight"}, {&w.proj1B, ap + "proj1.bias"},
		{&w.proj2W, ap + "proj2.weight"}, {&w.proj2B, ap + "proj2.bias"},
		{&w.embed, mp + "embed_tokens.weight"}, {&w.normW, mp + "norm.weight"},
	} {
		if *g.dst, err = get(g.name); err != nil {
			return nil, err
		}
	}
	for i := 0; i < audioLayers; i++ {
		p := fmt.Sprintf("%slayers.%d.", ap, i)
		var L encLayerW
		for _, g := range []struct {
			dst  *[]float32
			name string
		}{
			{&L.ln1W, p + "self_attn_layer_norm.weight"}, {&L.ln1B, p + "self_attn_layer_norm.bias"},
			{&L.qW, p + "self_attn.q_proj.weight"}, {&L.qB, p + "self_attn.q_proj.bias"},
			{&L.kW, p + "self_attn.k_proj.weight"}, {&L.kB, p + "self_attn.k_proj.bias"},
			{&L.vW, p + "self_attn.v_proj.weight"}, {&L.vB, p + "self_attn.v_proj.bias"},
			{&L.oW, p + "self_attn.out_proj.weight"}, {&L.oB, p + "self_attn.out_proj.bias"},
			{&L.ln2W, p + "final_layer_norm.weight"}, {&L.ln2B, p + "final_layer_norm.bias"},
			{&L.fc1W, p + "fc1.weight"}, {&L.fc1B, p + "fc1.bias"},
			{&L.fc2W, p + "fc2.weight"}, {&L.fc2B, p + "fc2.bias"},
		} {
			if *g.dst, err = get(g.name); err != nil {
				return nil, err
			}
		}
		w.enc = append(w.enc, L)
	}
	for i := 0; i < textLayers; i++ {
		p := fmt.Sprintf("%slayers.%d.", mp, i)
		var L decLayerW
		for _, g := range []struct {
			dst  *[]float32
			name string
		}{
			{&L.inLnW, p + "input_layernorm.weight"},
			{&L.qW, p + "self_attn.q_proj.weight"}, {&L.kW, p + "self_attn.k_proj.weight"},
			{&L.vW, p + "self_attn.v_proj.weight"}, {&L.oW, p + "self_attn.o_proj.weight"},
			{&L.qNormW, p + "self_attn.q_norm.weight"}, {&L.kNormW, p + "self_attn.k_norm.weight"},
			{&L.postLnW, p + "post_attention_layernorm.weight"},
			{&L.gateW, p + "mlp.gate_proj.weight"}, {&L.upW, p + "mlp.up_proj.weight"},
			{&L.downW, p + "mlp.down_proj.weight"},
		} {
			if *g.dst, err = get(g.name); err != nil {
				return nil, err
			}
		}
		w.dec = append(w.dec, L)
	}
	return w, nil
}

// quantEntry is one tensor's entry in KittenML's quant_meta.json.
type quantEntry struct {
	Bits  int   `json:"bits"`
	Group int   `json:"group"`
	Cols  int   `json:"cols"`
	Shape []int `json:"shape"`
}

// loadQuantMeta reads quant_meta.json if present; absent means full precision.
func loadQuantMeta(path string) (map[string]quantEntry, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var meta struct {
		Tensors map[string]quantEntry `json:"tensors"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("kittenasr: bad quant_meta.json: %w", err)
	}
	return meta.Tensors, nil
}

// dequantize rebuilds one packed tensor: values are MSB-first packed along
// each row; w[r,c] = (q[r,c] - zero[r,c/group]) * scale[r,c/group].
func dequantize(f *safetensors.File, name string, e quantEntry) ([]float32, error) {
	qt := f.Get(name + ".q")
	st := f.Get(name + ".scale")
	zt := f.Get(name + ".zero")
	if qt == nil || st == nil || zt == nil {
		return nil, fmt.Errorf("kittenasr: quantized tensor %q missing .q/.scale/.zero", name)
	}
	if len(qt.Shape) != 2 {
		return nil, fmt.Errorf("kittenasr: tensor %q .q shape %v, want [rows, packedCols]", name, qt.Shape)
	}
	if 8%e.Bits != 0 {
		return nil, fmt.Errorf("kittenasr: tensor %q: unsupported bits %d", name, e.Bits)
	}
	rows, packedCols := qt.Shape[0], qt.Shape[1]
	groups := e.Cols / e.Group
	if e.Cols%e.Group != 0 {
		groups++
	}
	scale, zero := st.Float32(), zt.Float32()
	raw := qt.Raw()
	perByte := 8 / e.Bits
	mask := byte((1 << e.Bits) - 1)
	out := make([]float32, rows*e.Cols)
	parallel(rows, func(r int) {
		rowRaw := raw[r*packedCols : (r+1)*packedCols]
		rowOut := out[r*e.Cols : (r+1)*e.Cols]
		sRow := scale[r*groups : (r+1)*groups]
		zRow := zero[r*groups : (r+1)*groups]
		for c := 0; c < e.Cols; c++ {
			b := rowRaw[c/perByte]
			shift := uint(8 - e.Bits*((c%perByte)+1))
			qv := float32((b >> shift) & mask)
			g := c / e.Group
			rowOut[c] = (qv - zRow[g]) * sRow[g]
		}
	})
	// Drop the File's caches (packed .q bytes plus the .scale/.zero f32
	// conversions) so they are GC-eligible now instead of accumulating in
	// the File map for the rest of loadWeights. parallel has joined, so
	// no worker still reads raw/scale/zero.
	qt.Release()
	st.Release()
	zt.Release()
	return out, nil
}
