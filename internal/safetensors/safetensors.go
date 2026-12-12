// Package safetensors reads Hugging Face safetensors files: an 8-byte
// little-endian header length, a JSON header mapping tensor names to
// dtype/shape/data offsets, then raw little-endian tensor bytes. It is a
// minimal, dependency-free reader (the format is designed to be trivial to
// parse); tensors are returned as float32 slices, converting BF16/F16
// elements on demand and caching the result.
//
// The file itself is never loaded into memory: Open keeps an *os.File and
// each Tensor records only its absolute offset and byte length. Tensor
// bytes are read with ReadAt on demand (a fresh buffer per tensor), so
// peak memory during conversion is the converted weights plus at most one
// tensor's raw bytes, not the whole checkpoint. Callers should Close the
// File when done.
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

	file   *os.File // shared handle owned by File (closed by File.Close)
	offset int64    // absolute offset of the tensor's first byte in the file
	nbytes int      // byte length of the tensor's data

	raw []byte    // cached on-demand element bytes; nil until Raw/Float32 reads them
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

// readRaw returns the tensor's bytes, reading them from the backing file on
// first use and caching them on the Tensor (until Float32 or Release drops
// the cache). It panics on read failure, matching the error-free signatures
// of the public API.
func (t *Tensor) readRaw() []byte {
	if t.raw != nil {
		return t.raw
	}
	if t.file == nil {
		panic("safetensors: tensor has no backing file")
	}
	buf := make([]byte, t.nbytes)
	if t.nbytes > 0 {
		if _, err := t.file.ReadAt(buf, t.offset); err != nil {
			panic(fmt.Sprintf("safetensors: reading %d bytes at offset %d: %v", t.nbytes, t.offset, err))
		}
	}
	t.raw = buf
	return buf
}

// Float32 returns the tensor data converted to float32 (cached). The
// tensor's raw bytes are read into a fresh buffer for the conversion and
// released afterwards: once Float32 returns, only the float32 cache is
// retained. Calling Float32 again returns the cached slice.
func (t *Tensor) Float32() []float32 {
	if t.f32 != nil {
		return t.f32
	}
	switch t.Dtype {
	case "F32", "BF16", "F16":
	default:
		panic("safetensors: unsupported dtype " + t.Dtype)
	}
	raw := t.readRaw()
	n := t.Numel()
	out := make([]float32, n)
	switch t.Dtype {
	case "F32":
		for i := range out {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
		}
	case "BF16":
		for i := range out {
			out[i] = math.Float32frombits(uint32(binary.LittleEndian.Uint16(raw[i*2:])) << 16)
		}
	case "F16":
		for i := range out {
			out[i] = float16To32(binary.LittleEndian.Uint16(raw[i*2:]))
		}
	}
	t.f32 = out
	// The float32 copy is authoritative now; drop the raw bytes so they
	// can be freed as soon as any caller-held slice goes out of scope.
	t.raw = nil
	return out
}

// At returns element i converted to float32 without caching a full copy
// (after Float32 has been called it reads the cached conversion). Before
// that it reads just the one element from the file (or from the raw cache
// if Raw was called first). It panics on an unsupported dtype or a failed
// read.
func (t *Tensor) At(i int) float32 {
	if t.f32 != nil {
		return t.f32[i]
	}
	elemSize := 0
	switch t.Dtype {
	case "F32":
		elemSize = 4
	case "BF16", "F16":
		elemSize = 2
	default:
		panic("safetensors: unsupported dtype " + t.Dtype)
	}
	var single [4]byte
	var elem []byte
	if t.raw != nil {
		elem = t.raw[i*elemSize:]
	} else {
		if t.file == nil {
			panic("safetensors: tensor has no backing file")
		}
		off := t.offset + int64(i)*int64(elemSize)
		if _, err := t.file.ReadAt(single[:elemSize], off); err != nil {
			panic(fmt.Sprintf("safetensors: reading element %d at offset %d: %v", i, off, err))
		}
		elem = single[:]
	}
	switch t.Dtype {
	case "F32":
		return math.Float32frombits(binary.LittleEndian.Uint32(elem))
	case "BF16":
		return math.Float32frombits(uint32(binary.LittleEndian.Uint16(elem)) << 16)
	case "F16":
		return float16To32(binary.LittleEndian.Uint16(elem))
	}
	panic("safetensors: unsupported dtype " + t.Dtype)
}

// Raw returns the tensor's little-endian element bytes, reading them from
// the backing file on demand and caching them on the Tensor. The returned
// slice is shared with the cache: do not mutate it. Release (or Float32)
// drops the Tensor's reference so the bytes become GC-eligible once
// caller-held slices are gone. It panics on a failed read.
func (t *Tensor) Raw() []byte { return t.readRaw() }

// Release drops the Tensor's cached raw bytes and float32 conversion, so
// the memory can be freed once caller-held slices (e.g. a dequantized
// copy) are the only references left. A later Raw/Float32/At re-reads the
// tensor from the backing file (which must still be open).
func (t *Tensor) Release() {
	if t == nil {
		return
	}
	t.raw = nil
	t.f32 = nil
}

// File is an open safetensors file. It holds only the file handle and the
// header: tensor bytes stay on disk until a Tensor reads them. Close it
// when done loading.
type File struct {
	file    *os.File
	base    int64 // absolute offset where tensor data starts (8 + header length)
	tensors map[string]*Tensor
	names   []string
}

type headerEntry struct {
	Dtype       string `json:"dtype"`
	Shape       []int  `json:"shape"`
	DataOffsets [2]int `json:"data_offsets"`
}

// Open opens a safetensors file without loading it into memory: only the
// JSON header is read, and each Tensor records its file offset and byte
// length for on-demand ReadAt reads.
func Open(path string) (*File, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = fh.Close()
		}
	}()
	info, err := fh.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size < 8 {
		return nil, fmt.Errorf("safetensors: %s: file too small", path)
	}
	var lenBuf [8]byte
	if _, err := fh.ReadAt(lenBuf[:], 0); err != nil {
		return nil, fmt.Errorf("safetensors: %s: reading header length: %w", path, err)
	}
	headerLen := binary.LittleEndian.Uint64(lenBuf[:])
	if headerLen > uint64(size-8) {
		return nil, fmt.Errorf("safetensors: %s: header length %d exceeds file", path, headerLen)
	}
	headerBytes := make([]byte, headerLen)
	if headerLen > 0 {
		if _, err := fh.ReadAt(headerBytes, 8); err != nil {
			return nil, fmt.Errorf("safetensors: %s: reading header: %w", path, err)
		}
	}
	var header map[string]headerEntry
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("safetensors: %s: bad header: %w", path, err)
	}
	base := int64(8) + int64(headerLen)
	f := &File{file: fh, base: base, tensors: make(map[string]*Tensor, len(header))}
	for name, e := range header {
		if name == "__metadata__" {
			continue
		}
		startRel, endRel := int64(e.DataOffsets[0]), int64(e.DataOffsets[1])
		start, end := base+startRel, base+endRel
		if startRel < 0 || end < start || end > size {
			return nil, fmt.Errorf("safetensors: %s: tensor %q offsets out of range", path, name)
		}
		f.tensors[name] = &Tensor{
			Dtype:  e.Dtype,
			Shape:  e.Shape,
			file:   fh,
			offset: start,
			nbytes: int(end - start),
		}
		f.names = append(f.names, name)
	}
	sort.Strings(f.names)
	ok = true
	return f, nil
}

// Close closes the backing file handle. It is idempotent. Slices already
// obtained via Float32 or Raw remain usable, but a later read that needs
// the disk (Raw/Float32/At on an uncached tensor) will panic. Close must
// not run concurrently with tensor reads.
func (f *File) Close() error {
	if f == nil || f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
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
