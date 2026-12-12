package kittenasr

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/user/mai/internal/safetensors"
)

// TestDequantizeExact checks MSB-first nibble unpacking and per-group
// (q - zero) * scale against hand-computed values.
func TestDequantizeExact(t *testing.T) {
	// w.q rows (cols=6, bits=4): row0 [0..5], row1 [15..10]
	qbytes := []byte{0x01, 0x23, 0x45, 0xFE, 0xDC, 0xBA}
	scale := []float32{0.5, 2, 1, 0.25} // [2 rows, 2 groups]
	zero := []float32{0, 1, 2, 0}
	var body []byte
	body = append(body, qbytes...)
	off := len(body)
	put32s := func(vals []float32) {
		for _, v := range vals {
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], math.Float32bits(v))
			body = append(body, b[:]...)
		}
	}
	put32s(scale)
	scaleOff := off
	off = len(body)
	put32s(zero)
	header := map[string]any{
		"w.q":     map[string]any{"dtype": "U8", "shape": []int{2, 3}, "data_offsets": []int{0, len(qbytes)}},
		"w.scale": map[string]any{"dtype": "F32", "shape": []int{2, 2}, "data_offsets": []int{scaleOff, off}},
		"w.zero":  map[string]any{"dtype": "F32", "shape": []int{2, 2}, "data_offsets": []int{off, len(body)}},
	}
	hdr, _ := json.Marshal(header)
	path := filepath.Join(t.TempDir(), "q.safetensors")
	var buf []byte
	var lb [8]byte
	binary.LittleEndian.PutUint64(lb[:], uint64(len(hdr)))
	buf = append(buf, lb[:]...)
	buf = append(buf, hdr...)
	buf = append(buf, body...)
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := safetensors.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	got, err := dequantize(f, "w", quantEntry{Bits: 4, Group: 3, Cols: 6, Shape: []int{2, 6}})
	if err != nil {
		t.Fatal(err)
	}
	want := []float32{0, 0.5, 1, 4, 6, 8, 13, 12, 11, 3, 2.75, 2.5}
	if len(got) != len(want) {
		t.Fatalf("len %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d]=%v want %v (all: %v)", i, got[i], want[i], got)
		}
	}
}
