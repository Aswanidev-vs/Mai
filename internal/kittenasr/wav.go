package kittenasr

import (
	"encoding/binary"
	"fmt"
	"os"
)

// ReadWav reads a 16-bit PCM RIFF wav and returns mono float32 samples.
// Exported for reuse by other packages (e.g. tinyasr tests).
func ReadWav(path string) ([]float32, error) { return readWav(path) }

// readWav reads a 16-bit PCM RIFF wav and returns mono float32 samples.
func readWav(path string) ([]float32, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("%s: not a RIFF/WAVE file", path)
	}
	channels, bits := 0, 0
	var samples []float32
	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		body := data[off+8:]
		if size > len(body) {
			size = len(body)
		}
		switch id {
		case "fmt ":
			if size >= 16 {
				channels = int(binary.LittleEndian.Uint16(body[2:4]))
				bits = int(binary.LittleEndian.Uint16(body[14:16]))
			}
		case "data":
			if bits != 16 || channels == 0 {
				return nil, fmt.Errorf("%s: need 16-bit PCM, got %d-bit/%d channels", path, bits, channels)
			}
			for i := 0; i+1 < size; i += 2 * channels {
				var sum int32
				for ch := 0; ch < channels; ch++ {
					sum += int32(int16(binary.LittleEndian.Uint16(body[i+2*ch : i+2*ch+2])))
				}
				samples = append(samples, float32(sum)/float32(channels)/32768)
			}
		}
		off += 8 + size + size&1
	}
	return samples, nil
}
