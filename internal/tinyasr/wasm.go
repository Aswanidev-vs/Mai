package tinyasr

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Runtime wraps a single wazero module instance that hosts the TinyASR C API
// (tinyasr + tinylid). One instance can hold several loaded models.
type Runtime struct {
	ctx  context.Context
	rt   wazero.Runtime
	mod  api.Module
	mem  api.Memory
}

// NewRuntime loads and instantiates the prebuilt WASM module. The module is
// the native TinyASR runtime compiled for wasm32 (SIMD128), not a separate
// engine, so behavior matches the Rust implementation exactly.
func NewRuntime(wasmPath string) (*Runtime, error) {
	data, err := os.ReadFile(wasmPath)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	rt := wazero.NewRuntime(ctx)
	// Host import: env.now() -> seconds (monotonic enough for re-decode timing).
	b := rt.NewHostModuleBuilder("env")
	b.NewFunctionBuilder().WithFunc(func() float64 {
		return float64(time.Now().UnixNano()) / 1e9
	}).Export("now")
	if _, err := b.Instantiate(ctx); err != nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("tinyasr: instantiate env host module: %w", err)
	}
	compiled, err := rt.CompileModule(ctx, data)
	if err != nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("tinyasr: compile wasm: %w", err)
	}
	instance, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig())
	if err != nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("tinyasr: instantiate module: %w", err)
	}
	return &Runtime{ctx: ctx, rt: rt, mod: instance, mem: instance.Memory()}, nil
}

func (r *Runtime) Close() {
	if r != nil && r.rt != nil {
		r.rt.Close(r.ctx)
	}
}

// alloc allocates n bytes in WASM linear memory and returns its pointer.
func (r *Runtime) alloc(n int) (uint32, error) {
	if n <= 0 {
		n = 1
	}
	fn := r.mod.ExportedFunction("tinyasr_alloc")
	res, err := fn.Call(r.ctx, uint64(n))
	if err != nil {
		return 0, err
	}
	return uint32(res[0]), nil
}

func (r *Runtime) dealloc(ptr uint32, n int) {
	if ptr == 0 {
		return
	}
	if n <= 0 {
		n = 1
	}
	r.mod.ExportedFunction("tinyasr_dealloc").Call(r.ctx, uint64(ptr), uint64(n))
}

func (r *Runtime) writeBytes(ptr uint32, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	ok := r.mem.Write(ptr, data)
	if !ok {
		return fmt.Errorf("tinyasr: memory write failed at %d", ptr)
	}
	return nil
}

func (r *Runtime) writeString(ptr uint32, s string) {
	b := append([]byte(s), 0)
	r.mem.Write(ptr, b)
}

func (r *Runtime) writeFloat32s(ptr uint32, samples []float32) {
	buf := make([]byte, len(samples)*4)
	for i, v := range samples {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	r.mem.Write(ptr, buf)
}

func (r *Runtime) readCString(ptr uint32) string {
	if ptr == 0 {
		return ""
	}
	var out []byte
	for {
		b, ok := r.mem.ReadByte(ptr + uint32(len(out)))
		if !ok || b == 0 {
			break
		}
		out = append(out, b)
		if len(out) > 1<<20 {
			break
		}
	}
	return string(out)
}

func (r *Runtime) call(name string, args ...uint64) ([]uint64, error) {
	fn := r.mod.ExportedFunction(name)
	if fn == nil {
		return nil, fmt.Errorf("tinyasr: missing export %q", name)
	}
	return fn.Call(r.ctx, args...)
}

func (r *Runtime) callI32(name string, args ...uint64) int32 {
	res, err := r.call(name, args...)
	if err != nil || len(res) == 0 {
		return -1
	}
	return int32(res[0])
}

func (r *Runtime) callU32(name string, args ...uint64) uint32 {
	res, err := r.call(name, args...)
	if err != nil || len(res) == 0 {
		return 0
	}
	return uint32(res[0])
}

func (r *Runtime) callPtr(name string, args ...uint64) uint32 {
	return r.callU32(name, args...)
}
