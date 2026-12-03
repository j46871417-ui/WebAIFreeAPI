package providers

import (
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func uleb128(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			break
		}
	}
	return out
}

func sleb128(v int32) []byte {
	var out []byte
	more := true
	for more {
		b := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && (b&0x40) == 0) || (v == -1 && (b&0x40) != 0) {
			more = false
		} else {
			b |= 0x80
		}
		out = append(out, b)
	}
	return out
}

func wasmSection(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, uleb128(uint32(len(payload)))...)
	return append(out, payload...)
}

func wasmStr(s string) []byte {
	out := uleb128(uint32(len(s)))
	return append(out, []byte(s)...)
}

// buildMockDeepSeekWasm emits a valid WebAssembly 1.0 binary exporting the exact wasm-bindgen ABI.
func buildMockDeepSeekWasm() []byte {
	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}

	// Section 1: Types
	// 0: (i32) -> (i32)
	// 1: (i32, i32) -> (i32)
	// 2: (i32, i32, i32, i32) -> (i32)
	// 3: (i32, i32, i32, i32, i32, f64) -> ()
	typePayload := []byte{0x04,
		0x60, 0x01, 0x7f, 0x01, 0x7f,
		0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7f,
		0x60, 0x04, 0x7f, 0x7f, 0x7f, 0x7f, 0x01, 0x7f,
		0x60, 0x06, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7c, 0x00,
	}
	out = append(out, wasmSection(1, typePayload)...)

	// Section 3: Functions [0, 1, 2, 3]
	out = append(out, wasmSection(3, []byte{0x04, 0x00, 0x01, 0x02, 0x03})...)

	// Section 5: Memory (1 page)
	out = append(out, wasmSection(5, []byte{0x01, 0x00, 0x01})...)

	// Section 6: Globals: global 0 = sp (65536), global 1 = heap (64)
	globPayload := []byte{0x02, 0x7f, 0x01, 0x41}
	globPayload = append(globPayload, sleb128(65536)...)
	globPayload = append(globPayload, 0x0b, 0x7f, 0x01, 0x41)
	globPayload = append(globPayload, sleb128(64)...)
	globPayload = append(globPayload, 0x0b)
	out = append(out, wasmSection(6, globPayload)...)

	// Section 7: Exports
	var expPayload []byte
	expPayload = append(expPayload, 0x05)
	expPayload = append(expPayload, wasmStr("memory")...)
	expPayload = append(expPayload, 0x02, 0x00)
	expPayload = append(expPayload, wasmStr("__wbindgen_add_to_stack_pointer")...)
	expPayload = append(expPayload, 0x00, 0x00)
	expPayload = append(expPayload, wasmStr("__wbindgen_export_0")...)
	expPayload = append(expPayload, 0x00, 0x01)
	expPayload = append(expPayload, wasmStr("__wbindgen_export_1")...)
	expPayload = append(expPayload, 0x00, 0x02)
	expPayload = append(expPayload, wasmStr("wasm_solve")...)
	expPayload = append(expPayload, 0x00, 0x03)
	out = append(out, wasmSection(7, expPayload)...)

	// Section 10: Code
	body0 := []byte{0x00, 0x23, 0x00, 0x20, 0x00, 0x6a, 0x24, 0x00, 0x23, 0x00, 0x0b}
	body1 := []byte{0x00, 0x23, 0x01, 0x23, 0x01, 0x20, 0x00, 0x6a, 0x24, 0x01, 0x0b}
	body2 := []byte{0x00, 0x20, 0x00, 0x0b}
	var f64Bytes [8]byte
	binary.LittleEndian.PutUint64(f64Bytes[:], math.Float64bits(42.0))
	body3 := []byte{
		0x00,
		0x20, 0x00, 0x41, 0x01, 0x36, 0x02, 0x00, // retptr[0] = i32(1)
		0x20, 0x00, 0x44, // f64.const 42.0
	}
	body3 = append(body3, f64Bytes[:]...)
	body3 = append(body3, 0x39, 0x03, 0x08, 0x0b) // retptr[8] = f64(42.0)

	var codePayload []byte
	codePayload = append(codePayload, 0x04)
	for _, b := range [][]byte{body0, body1, body2, body3} {
		codePayload = append(codePayload, uleb128(uint32(len(b)))...)
		codePayload = append(codePayload, b...)
	}
	return append(out, wasmSection(10, codePayload)...)
}

func TestPowSolverRetriesAfterFailureAndCachesWasm(t *testing.T) {
	wasmBytes := buildMockDeepSeekWasm()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/wasm")
		_, _ = w.Write(wasmBytes)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	solver := NewPowSolver(stateDir, srv.URL+"/sha3.wasm", srv.Client())
	defer solver.Close()

	ch := PowChallenge{
		Algorithm:  "DeepSeekHashV1",
		Challenge:  "abc",
		Salt:       "salt",
		Difficulty: 144000,
		ExpireAt:   1700000000,
	}

	if _, err := solver.Solve(context.Background(), ch); err == nil {
		t.Fatalf("expected first call to fail on HTTP 500")
	}
	ans, err := solver.Solve(context.Background(), ch)
	if err != nil {
		t.Fatalf("expected second call to retry and succeed, got: %v", err)
	}
	if ans != 42 {
		t.Fatalf("expected answer 42, got %d", ans)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "cache", "deepseek_pow.wasm")); err != nil {
		t.Fatalf("expected wasm cached to disk: %v", err)
	}
	// Third call must hit cached runtime without hitting server again.
	ans2, err := solver.Solve(context.Background(), ch)
	if err != nil || ans2 != 42 {
		t.Fatalf("cached solve mismatch: %d %v", ans2, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 HTTP requests, got %d", calls.Load())
	}
}
