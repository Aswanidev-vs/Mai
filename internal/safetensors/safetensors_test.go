package safetensors

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T) string {
	t.Helper()
	// header: bf16 tensor "a" [2,2] = [1, -2, 0.5, 3], f32 tensor "b" [3] = [10, 20, 30]
	bf16 := func(f float32) uint16 { return uint16(math.Float32bits(f) >> 16) }
	var body []byte
	put16 := func(v uint16) { var b [2]byte; binary.LittleEndian.PutUint16(b[:], v); body = append(body, b[:]...) }
	put32 := func(v uint32) { var b [4]byte; binary.LittleEndian.PutUint32(b[:], v); body = append(body, b[:]...) }
	for _, v := range []float32{1, -2, 0.5, 3} {
		put16(bf16(v))
	}
	aEnd := len(body)
	for _, v := range []float32{10, 20, 30} {
		put32(math.Float32bits(v))
	}
	header := map[string]any{
		"__metadata__": map[string]string{"format": "pt"},
		"a":            map[string]any{"dtype": "BF16", "shape": []int{2, 2}, "data_offsets": []int{0, aEnd}},
		"b":            map[string]any{"dtype": "F32", "shape": []int{3}, "data_offsets": []int{aEnd, len(body)}},
	}
	hdr, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tiny.safetensors")
	var buf []byte
	var lb [8]byte
	binary.LittleEndian.PutUint64(lb[:], uint64(len(hdr)))
	buf = append(buf, lb[:]...)
	buf = append(buf, hdr...)
	buf = append(buf, body...)
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenAndConvert(t *testing.T) {
	f, err := Open(writeTestFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Names(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("names = %v", got)
	}
	a := f.MustGet("a")
	if a.Numel() != 4 || a.Dtype != "BF16" {
		t.Fatalf("a: numel=%d dtype=%s shape=%v", a.Numel(), a.Dtype, a.Shape)
	}
	wantA := []float32{1, -2, 0.5, 3}
	for i, w := range wantA {
		if got := a.Float32()[i]; got != w {
			t.Errorf("a[%d] = %v, want %v", i, got, w)
		}
		if got := a.At(i); got != w {
			t.Errorf("a.At(%d) = %v, want %v", i, got, w)
		}
	}
	b := f.MustGet("b")
	for i, w := range []float32{10, 20, 30} {
		if got := b.Float32()[i]; got != w {
			t.Errorf("b[%d] = %v, want %v", i, got, w)
		}
	}
	if f.Get("missing") != nil {
		t.Error("missing tensor should be nil")
	}
}
