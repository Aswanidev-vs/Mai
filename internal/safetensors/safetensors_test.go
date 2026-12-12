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
	defer func() { _ = f.Close() }()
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

// TestOnDemandReads covers the streaming paths: At before any conversion
// (single-element ReadAt), Raw read on demand, Float32 releasing the raw
// bytes, Release dropping both caches (a later Float32 re-reads), and
// Close being idempotent while cached conversions stay usable.
func TestOnDemandReads(t *testing.T) {
	f, err := Open(writeTestFile(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := f.MustGet("a") // BF16 [2,2] = [1, -2, 0.5, 3]
	if got := a.At(1); got != -2 {
		t.Errorf("At(1) before Float32 = %v, want -2", got)
	}
	if a.raw != nil || a.f32 != nil {
		t.Fatalf("At cached raw/f32 (raw=%v f32=%v), want neither", a.raw, a.f32)
	}
	if raw := a.Raw(); len(raw) != 8 {
		t.Errorf("Raw len = %d, want 8", len(raw))
	}
	if got := a.At(2); got != 0.5 { // from the raw cache
		t.Errorf("At(2) from raw = %v, want 0.5", got)
	}
	if got := a.Float32()[3]; got != 3 {
		t.Errorf("Float32()[3] = %v, want 3", got)
	}
	if a.raw != nil {
		t.Error("Float32 retained raw bytes, want released")
	}
	a.Release()
	if a.raw != nil || a.f32 != nil {
		t.Fatalf("Release kept caches (raw=%v f32=%v), want both nil", a.raw, a.f32)
	}
	if got := a.Float32()[0]; got != 1 { // re-reads from the file
		t.Errorf("Float32 after Release [0] = %v, want 1", got)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil { // idempotent
		t.Fatalf("second Close: %v", err)
	}
	if got := a.At(0); got != 1 { // cached conversion survives Close
		t.Errorf("At(0) after Close = %v, want 1", got)
	}
}
