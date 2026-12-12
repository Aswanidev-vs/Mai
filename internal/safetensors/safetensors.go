// Package safetensors reads Hugging Face safetensors files: an 8-byte
// little-endian header length, a JSON header mapping tensor names to
// dtype/shape/data offsets, then raw little-endian tensor bytes. It is a
// minimal, dependency-free reader (the format is designed to be trivial to
// parse); tensors are returned as float32 slices, converting BF16/F16
// elements on demand and caching the result.
package safetensors

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
)

// Tensor is one named tensor in a safetensors file.
type Tensor struct {
	Dtype string
	Shape []int

	raw []byte    // little-endian element bytes (view into the file data)
	f32 []float32 // cached float32 conversion; nil until Float32 is called
}

// Numel returns the total number of elements.
func (t *Tensor) Numel() int {
	n := 1
	for _, d := range t.Shape {
		n *= d
	}
	if len(t.Shape) == 0 {
		return 1
	}
	return n
}

// Float32 returns the tensor data converted to float32 (cached).
func (t *Tensor) Float32() []float32 {
	if t.f32 != nil {
		return t.f32
	}
	n := t.Numel()
	out := make([]float32, n)
	switch t.Dtype {
	case "F32":
		for i := range out {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(t.raw[i*4:]))
		}
	case "BF16":
		for i := range out {
			out[i] = math.Float32frombits(uint32(binary.LittleEndian.Uint16(t.raw[i*2:])) << 16)
		}
	case "F16":
		for i := range out {
			out[i] = float16To32(binary.LittleEndian.Uint16(t.raw[i*2:]))
		}
	default:
		panic("safetensors: unsupported dtype " + t.Dtype)
	}
	t.f32 = out
	// The float32 copy is authoritative now; drop the raw view so the
	// backing file buffer can be freed once every tensor is converted.
	t.raw = nil
	return out
}

// At returns element i converted to float32 without caching a full copy
// (after Float32 has been called it reads the cached conversion).
func (t *Tensor) At(i int) float32 {
	if t.f32 != nil {
		return t.f32[i]
	}
	switch t.Dtype {
	case "F32":
		return math.Float32frombits(binary.LittleEndian.Uint32(t.raw[i*4:]))
	case "BF16":
		return math.Float32frombits(uint32(binary.LittleEndian.Uint16(t.raw[i*2:])) << 16)
	case "F16":
		return float16To32(binary.LittleEndian.Uint16(t.raw[i*2:]))
	default:
		panic("safetensors: unsupported dtype " + t.Dtype)
	}
}

// Raw returns the underlying little-endian element bytes.
func (t *Tensor) Raw() []byte { return t.raw }

// File is a loaded safetensors file.
type File struct {
	tensors map[string]*Tensor
	names   []string
}

type headerEntry struct {
	Dtype       string `json:"dtype"`
	Shape       []int  `json:"shape"`
	DataOffsets [2]int `json:"data_offsets"`
}

// Open loads a safetensors file. The whole file is read into memory; tensor
// data are views into that buffer (no per-tensor copies until Float32).
func Open(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 8 {
		return nil, fmt.Errorf("safetensors: %s: file too small", path)
	}
	headerLen := binary.LittleEndian.Uint64(data[:8])
	if headerLen > uint64(len(data))-8 {
		return nil, fmt.Errorf("safetensors: %s: header length %d exceeds file", path, headerLen)
	}
	var header map[string]headerEntry
	if err := json.Unmarshal(data[8:8+headerLen], &header); err != nil {
		return nil, fmt.Errorf("safetensors: %s: bad header: %w", path, err)
	}
	base := 8 + int(headerLen)
	f := &File{tensors: make(map[string]*Tensor, len(header))}
	for name, e := range header {
		if name == "__metadata__" {
			continue
		}
		start, end := base+e.DataOffsets[0], base+e.DataOffsets[1]
		if start < base || end > len(data) || end < start {
			return nil, fmt.Errorf("safetensors: %s: tensor %q offsets out of range", path, name)
		}
		f.tensors[name] = &Tensor{Dtype: e.Dtype, Shape: e.Shape, raw: data[start:end]}
		f.names = append(f.names, name)
	}
	sort.Strings(f.names)
	return f, nil
}

// Names returns all tensor names in sorted order.
func (f *File) Names() []string { return f.names }

// Get returns the named tensor, or nil if absent.
func (f *File) Get(name string) *Tensor { return f.tensors[name] }

// MustGet returns the named tensor or panics (for weight loading, where a
// missing tensor is a programming error against a known checkpoint layout).
func (f *File) MustGet(name string) *Tensor {
	t := f.tensors[name]
	if t == nil {
		panic("safetensors: missing tensor " + name)
	}
	return t
}

func float16To32(h uint16) float32 {
	sign := uint32(h>>15) & 1
	exp := int32((h >> 10) & 0x1f)
	frac := uint32(h & 0x3ff)
	switch {
	case exp == 0:
		if frac == 0 {
			return math.Float32frombits(sign << 31)
		}
		// Subnormal: normalize.
		e := int32(-14)
		for frac&0x400 == 0 {
			frac <<= 1
			e--
		}
		frac &= 0x3ff
		bits := sign<<31 | uint32(e+127)<<23 | frac<<13
		return math.Float32frombits(bits)
	case exp == 31:
		return math.Float32frombits(sign<<31 | 0xff<<23 | frac<<13)
	default:
		bits := sign<<31 | uint32(exp-15+127)<<23 | frac<<13
		return math.Float32frombits(bits)
	}
}
