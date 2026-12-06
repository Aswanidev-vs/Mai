package vrm

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// This file contains the glTF 2.0 core: the JSON schema subset VRM files use,
// buffer resolution and accessor decoding. Unknown JSON members are ignored;
// extension payloads are kept as raw JSON.

type gltfDoc struct {
	Asset struct {
		Version string `json:"version"`
	} `json:"asset"`
	Buffers     []gltfBuffer               `json:"buffers"`
	BufferViews []gltfBufferView           `json:"bufferViews"`
	Accessors   []gltfAccessor             `json:"accessors"`
	Meshes      []gltfMesh                 `json:"meshes"`
	Materials   []gltfMaterial             `json:"materials"`
	Textures    []gltfTexture              `json:"textures"`
	Samplers    []gltfSampler              `json:"samplers"`
	Images      []gltfImage                `json:"images"`
	Nodes       []gltfNode                 `json:"nodes"`
	Skins       []gltfSkin                 `json:"skins"`
	Animations  []gltfAnimation            `json:"animations"`
	Extensions  map[string]json.RawMessage `json:"extensions"`
}

type gltfBuffer struct {
	URI        string `json:"uri"`
	ByteLength int    `json:"byteLength"`
}

type gltfBufferView struct {
	Buffer     int `json:"buffer"`
	ByteOffset int `json:"byteOffset"`
	ByteLength int `json:"byteLength"`
	ByteStride int `json:"byteStride"`
}

type gltfAccessor struct {
	BufferView    *int            `json:"bufferView"`
	ByteOffset    int             `json:"byteOffset"`
	ComponentType int             `json:"componentType"`
	Normalized    bool            `json:"normalized"`
	Count         int             `json:"count"`
	Type          string          `json:"type"`
	Sparse        json.RawMessage `json:"sparse"`
}

type gltfMesh struct {
	Name       string          `json:"name"`
	Primitives []gltfPrimitive `json:"primitives"`
	Weights    []float32       `json:"weights"`
}

type gltfPrimitive struct {
	Attributes map[string]int   `json:"attributes"`
	Indices    *int             `json:"indices"`
	Material   *int             `json:"material"`
	Mode       *int             `json:"mode"`
	Targets    []map[string]int `json:"targets"`
}

type gltfMaterial struct {
	Name                 string `json:"name"`
	PBRMetallicRoughness *struct {
		BaseColorFactor  []float32 `json:"baseColorFactor"`
		BaseColorTexture *struct {
			Index int `json:"index"`
		} `json:"baseColorTexture"`
	} `json:"pbrMetallicRoughness"`
	AlphaMode   string                     `json:"alphaMode"`
	AlphaCutoff *float32                   `json:"alphaCutoff"`
	DoubleSided bool                       `json:"doubleSided"`
	Extensions  map[string]json.RawMessage `json:"extensions"`
}

type gltfTexture struct {
	Sampler *int `json:"sampler"`
	Source  *int `json:"source"`
}

type gltfSampler struct {
	MagFilter int `json:"magFilter"`
	MinFilter int `json:"minFilter"`
	WrapS     int `json:"wrapS"`
	WrapT     int `json:"wrapT"`
}

type gltfImage struct {
	Name       string `json:"name"`
	MimeType   string `json:"mimeType"`
	BufferView *int   `json:"bufferView"`
	URI        string `json:"uri"`
}

type gltfNode struct {
	Name        string    `json:"name"`
	Children    []int     `json:"children"`
	Mesh        *int      `json:"mesh"`
	Skin        *int      `json:"skin"`
	Translation []float32 `json:"translation"`
	Rotation    []float32 `json:"rotation"`
	Scale       []float32 `json:"scale"`
	Matrix      []float32 `json:"matrix"`
}

type gltfSkin struct {
	InverseBindMatrices *int  `json:"inverseBindMatrices"`
	Skeleton            *int  `json:"skeleton"`
	Joints              []int `json:"joints"`
}

// resolveBuffers turns glTF buffer declarations into byte slices: the GLB BIN
// chunk for buffer 0, data: URIs, or external files relative to the source.
func resolveBuffers(c *container, doc *gltfDoc) ([][]byte, error) {
	out := make([][]byte, len(doc.Buffers))
	for i, b := range doc.Buffers {
		if b.ByteLength < 0 {
			return nil, fmt.Errorf("vrm: buffer %d: negative byteLength %d", i, b.ByteLength)
		}
		var (
			data []byte
			err  error
		)
		switch {
		case b.URI == "":
			if i != 0 || len(c.bin) == 0 {
				return nil, fmt.Errorf("vrm: buffer %d: no URI and no GLB BIN chunk", i)
			}
			data = c.bin
		case strings.HasPrefix(b.URI, "data:"):
			data, err = decodeDataURI(b.URI)
		default:
			p := b.URI
			if unescaped, uerr := url.PathUnescape(p); uerr == nil {
				p = unescaped
			}
			p = filepath.FromSlash(p)
			if !filepath.IsAbs(p) {
				p = filepath.Join(c.dir, p)
			}
			data, err = os.ReadFile(p)
		}
		if err != nil {
			return nil, fmt.Errorf("vrm: buffer %d: %w", i, err)
		}
		if len(data) < b.ByteLength {
			return nil, fmt.Errorf("vrm: buffer %d: got %d bytes, need %d", i, len(data), b.ByteLength)
		}
		out[i] = data[:b.ByteLength]
	}
	return out, nil
}

// decodeDataURI decodes a data: URI, either base64 or percent-encoded.
func decodeDataURI(uri string) ([]byte, error) {
	comma := strings.IndexByte(uri, ',')
	if comma < len("data:") {
		return nil, fmt.Errorf("malformed data URI")
	}
	meta, payload := uri[len("data:"):comma], uri[comma+1:]
	if strings.HasSuffix(meta, ";base64") {
		if b, err := base64.StdEncoding.DecodeString(payload); err == nil {
			return b, nil
		}
		return base64.RawStdEncoding.DecodeString(payload)
	}
	decoded, err := url.PathUnescape(payload)
	if err != nil {
		return nil, err
	}
	return []byte(decoded), nil
}

// readURIBytes resolves an image URI (data: or a path relative to dir).
func readURIBytes(uri, dir string) ([]byte, error) {
	if strings.HasPrefix(uri, "data:") {
		return decodeDataURI(uri)
	}
	p := uri
	if unescaped, err := url.PathUnescape(p); err == nil {
		p = unescaped
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return os.ReadFile(p)
}

// glTF component types.
const (
	compByte          = 5120
	compUnsignedByte  = 5121
	compShort         = 5122
	compUnsignedShort = 5123
	compUnsignedInt   = 5125
	compFloat         = 5126
)

func componentSize(ct int) (int, bool) {
	switch ct {
	case compByte, compUnsignedByte:
		return 1, true
	case compShort, compUnsignedShort:
		return 2, true
	case compUnsignedInt, compFloat:
		return 4, true
	}
	return 0, false
}

func typeComponents(typ string) (int, bool) {
	switch typ {
	case "SCALAR":
		return 1, true
	case "VEC2":
		return 2, true
	case "VEC3":
		return 3, true
	case "VEC4", "MAT2":
		return 4, true
	case "MAT3":
		return 9, true
	case "MAT4":
		return 16, true
	}
	return 0, false
}

// accessor is a validated view over one glTF accessor. data is nil for an
// accessor without a bufferView, which the spec defines as all zeros.
type accessor struct {
	index      int
	def        gltfAccessor
	data       []byte
	stride     int
	comps      int
	compSize   int
	compType   int
	normalized bool
	count      int
}

func newAccessor(doc *gltfDoc, buffers [][]byte, index int) (*accessor, error) {
	if index < 0 || index >= len(doc.Accessors) {
		return nil, fmt.Errorf("vrm: accessor %d out of range (%d accessors)", index, len(doc.Accessors))
	}
	def := doc.Accessors[index]
	cs, ok := componentSize(def.ComponentType)
	if !ok {
		return nil, fmt.Errorf("vrm: accessor %d: unknown componentType %d", index, def.ComponentType)
	}
	nc, ok := typeComponents(def.Type)
	if !ok {
		return nil, fmt.Errorf("vrm: accessor %d: unknown type %q", index, def.Type)
	}
	if def.Count < 0 {
		return nil, fmt.Errorf("vrm: accessor %d: negative count %d", index, def.Count)
	}
	if len(def.Sparse) > 0 && string(def.Sparse) != "null" {
		return nil, fmt.Errorf("vrm: accessor %d: sparse accessors are not supported", index)
	}
	a := &accessor{
		index:      index,
		def:        def,
		comps:      nc,
		compSize:   cs,
		compType:   def.ComponentType,
		normalized: def.Normalized,
		count:      def.Count,
	}
	if def.BufferView == nil {
		// No bufferView: every component reads as zero.
		return a, nil
	}
	vi := *def.BufferView
	if vi < 0 || vi >= len(doc.BufferViews) {
		return nil, fmt.Errorf("vrm: accessor %d: bufferView %d out of range", index, vi)
	}
	view := doc.BufferViews[vi]
	if view.Buffer < 0 || view.Buffer >= len(buffers) {
		return nil, fmt.Errorf("vrm: accessor %d: bufferView %d references buffer %d out of range", index, vi, view.Buffer)
	}
	buf := buffers[view.Buffer]
	if view.ByteOffset < 0 || view.ByteLength < 0 || view.ByteOffset > len(buf) || view.ByteLength > len(buf)-view.ByteOffset {
		return nil, fmt.Errorf("vrm: accessor %d: bufferView %d [%d,%d) outside buffer %d (%d bytes)",
			index, vi, view.ByteOffset, view.ByteOffset+view.ByteLength, view.Buffer, len(buf))
	}
	elemSize := nc * cs
	stride := view.ByteStride
	if stride == 0 {
		stride = elemSize
	} else if stride < elemSize {
		return nil, fmt.Errorf("vrm: accessor %d: byteStride %d smaller than element size %d", index, stride, elemSize)
	}
	if def.ByteOffset < 0 {
		return nil, fmt.Errorf("vrm: accessor %d: negative byteOffset %d", index, def.ByteOffset)
	}
	start := view.ByteOffset + def.ByteOffset
	if start > view.ByteOffset+view.ByteLength {
		return nil, fmt.Errorf("vrm: accessor %d: byteOffset %d outside bufferView %d", index, def.ByteOffset, vi)
	}
	if def.Count > 0 {
		end := int64(start) + int64(stride)*int64(def.Count-1) + int64(elemSize)
		limit := int64(view.ByteOffset + view.ByteLength)
		if end > limit {
			return nil, fmt.Errorf("vrm: accessor %d: needs %d bytes from offset %d but bufferView %d ends at %d",
				index, end-int64(start), start, vi, limit)
		}
	}
	a.data = buf[start:]
	a.stride = stride
	return a, nil
}

func (a *accessor) offset(elem, comp int) int {
	return elem*a.stride + comp*a.compSize
}

// rawInt returns the unnormalized integer value of a component. It is used for
// indices and joint indices; FLOAT accessors convert by truncation (callers
// reject FLOAT where it is invalid).
func (a *accessor) rawInt(elem, comp int) int64 {
	if a.data == nil {
		return 0
	}
	o := a.offset(elem, comp)
	switch a.compType {
	case compByte:
		return int64(int8(a.data[o]))
	case compUnsignedByte:
		return int64(a.data[o])
	case compShort:
		return int64(int16(binary.LittleEndian.Uint16(a.data[o:])))
	case compUnsignedShort:
		return int64(binary.LittleEndian.Uint16(a.data[o:]))
	case compUnsignedInt:
		return int64(binary.LittleEndian.Uint32(a.data[o:]))
	case compFloat:
		return int64(math.Float32frombits(binary.LittleEndian.Uint32(a.data[o:])))
	}
	return 0
}

// float returns a component converted to float32, applying the glTF
// normalization rules for integer accessors marked normalized.
func (a *accessor) float(elem, comp int) float32 {
	if a.data == nil {
		return 0
	}
	o := a.offset(elem, comp)
	switch a.compType {
	case compFloat:
		return math.Float32frombits(binary.LittleEndian.Uint32(a.data[o:]))
	case compByte:
		v := int8(a.data[o])
		if a.normalized {
			return clampNorm(float32(v) / 127)
		}
		return float32(v)
	case compUnsignedByte:
		v := a.data[o]
		if a.normalized {
			return float32(v) / 255
		}
		return float32(v)
	case compShort:
		v := int16(binary.LittleEndian.Uint16(a.data[o:]))
		if a.normalized {
			return clampNorm(float32(v) / 32767)
		}
		return float32(v)
	case compUnsignedShort:
		v := binary.LittleEndian.Uint16(a.data[o:])
		if a.normalized {
			return float32(v) / 65535
		}
		return float32(v)
	case compUnsignedInt:
		v := binary.LittleEndian.Uint32(a.data[o:])
		if a.normalized {
			return float32(v) / 4294967295
		}
		return float32(v)
	}
	return 0
}

func clampNorm(v float32) float32 {
	if v < -1 {
		return -1
	}
	if v > 1 {
		return 1
	}
	return v
}

// floats decodes every element into a flat []float32 with wantComps components
// per element.
func (a *accessor) floats(wantComps int) ([]float32, error) {
	if a.comps != wantComps {
		return nil, fmt.Errorf("vrm: accessor %d: expected %d components, got %d (%s)", a.index, wantComps, a.comps, a.def.Type)
	}
	out := make([]float32, a.count*a.comps)
	for i := 0; i < a.count; i++ {
		for c := 0; c < a.comps; c++ {
			out[i*a.comps+c] = a.float(i, c)
		}
	}
	return out, nil
}

// indices decodes a SCALAR accessor of any integer component type to uint32.
func (a *accessor) indices() ([]uint32, error) {
	if a.comps != 1 {
		return nil, fmt.Errorf("vrm: accessor %d: index accessor must be SCALAR, got %s", a.index, a.def.Type)
	}
	if a.compType == compFloat {
		return nil, fmt.Errorf("vrm: accessor %d: index accessor must use an integer component type, got FLOAT", a.index)
	}
	out := make([]uint32, a.count)
	for i := range out {
		v := a.rawInt(i, 0)
		if v < 0 || v > math.MaxUint32 {
			return nil, fmt.Errorf("vrm: accessor %d: index %d out of uint32 range: %d", a.index, i, v)
		}
		out[i] = uint32(v)
	}
	return out, nil
}

// joints decodes JOINTS_0 (VEC4 unsigned integers) to uint16.
func (a *accessor) joints() ([]uint16, error) {
	if a.comps != 4 {
		return nil, fmt.Errorf("vrm: accessor %d: JOINTS_0 must be VEC4, got %s", a.index, a.def.Type)
	}
	switch a.compType {
	case compUnsignedByte, compUnsignedShort, compUnsignedInt:
	default:
		return nil, fmt.Errorf("vrm: accessor %d: JOINTS_0 must use an unsigned integer component type, got %d", a.index, a.compType)
	}
	out := make([]uint16, a.count*4)
	for i := range out {
		v := a.rawInt(i/4, i%4)
		if v < 0 || v > math.MaxUint16 {
			return nil, fmt.Errorf("vrm: accessor %d: JOINTS_0 value %d out of uint16 range", a.index, v)
		}
		out[i] = uint16(v)
	}
	return out, nil
}
