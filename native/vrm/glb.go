package vrm

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

// GLB container constants.
const (
	glbMagic     = 0x46546C67 // "glTF"
	glbVersion   = 2
	glbChunkJSON = 0x4E4F534A // "JSON"
	glbChunkBIN  = 0x004E4942 // "BIN\0"
)

// container is a parsed glTF payload before buffers are resolved. For a GLB
// file bin holds the BIN chunk; for a plain .gltf file bin is nil and buffers
// come from data: or external URIs. dir is the directory of the source file,
// used to resolve relative external URIs.
type container struct {
	json []byte
	bin  []byte
	dir  string
}

// readContainer reads path and splits it into the glTF JSON and, when the file
// is a GLB, the binary chunk. Plain .gltf JSON files are accepted as well.
func readContainer(path string) (*container, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("vrm: read %s: %w", path, err)
	}
	c := &container{dir: filepath.Dir(path)}
	if len(data) < 4 || binary.LittleEndian.Uint32(data[:4]) != glbMagic {
		// Not a GLB: treat the file as plain glTF JSON.
		c.json = data
		return c, nil
	}
	if len(data) < 12 {
		return nil, fmt.Errorf("vrm: %s: truncated GLB header (%d bytes)", path, len(data))
	}
	if v := binary.LittleEndian.Uint32(data[4:8]); v != glbVersion {
		return nil, fmt.Errorf("vrm: %s: unsupported GLB version %d", path, v)
	}
	total := binary.LittleEndian.Uint32(data[8:12])
	if total < 12 || int(total) > len(data) {
		return nil, fmt.Errorf("vrm: %s: GLB declares %d bytes but file has %d", path, total, len(data))
	}
	data = data[:total]

	off := 12
	chunkIndex := 0
	for off < len(data) {
		if off+8 > len(data) {
			return nil, fmt.Errorf("vrm: %s: truncated GLB chunk header at offset %d", path, off)
		}
		length := int(binary.LittleEndian.Uint32(data[off : off+4]))
		typ := binary.LittleEndian.Uint32(data[off+4 : off+8])
		off += 8
		if length < 0 || off+length > len(data) {
			return nil, fmt.Errorf("vrm: %s: GLB chunk at offset %d overruns the file", path, off-8)
		}
		chunk := data[off : off+length]
		switch typ {
		case glbChunkJSON:
			if chunkIndex != 0 {
				return nil, fmt.Errorf("vrm: %s: GLB JSON chunk is not the first chunk", path)
			}
			if c.json != nil {
				return nil, fmt.Errorf("vrm: %s: duplicate GLB JSON chunk", path)
			}
			c.json = chunk
		case glbChunkBIN:
			c.bin = append(c.bin, chunk...)
		}
		off += length
		chunkIndex++
	}
	if c.json == nil {
		return nil, fmt.Errorf("vrm: %s: GLB has no JSON chunk", path)
	}
	return c, nil
}
