package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"

	"webaifree.local/v2/internal/portable"
)

const DefaultDeepSeekWasmURL = "https://fe-static.deepseek.com/chat/static/sha3_wasm_bg.7b9ca65ddd.wasm"

// PowChallenge matches /api/v0/chat/create_pow_challenge response payload.
type PowChallenge struct {
	Algorithm  string  `json:"algorithm"`
	Challenge  string  `json:"challenge"`
	Salt       string  `json:"salt"`
	Difficulty float64 `json:"difficulty"`
	ExpireAt   int64   `json:"expire_at"`
	Signature  string  `json:"signature"`
}

// PowSolver runs DeepSeekHashV1 Proof-of-Work inside pure-Go wazero (zero CGO).
// Failed WASM fetches are never cached, allowing clean retries.
type PowSolver struct {
	stateDir string
	wasmURL  string
	client   *http.Client

	mu       sync.Mutex
	rt       wazero.Runtime
	compiled wazero.CompiledModule
}

// NewPowSolver creates a PoW solver using stateDir/cache/deepseek_pow.wasm when available.
func NewPowSolver(stateDir, wasmURL string, client *http.Client) *PowSolver {
	if wasmURL == "" {
		wasmURL = DefaultDeepSeekWasmURL
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &PowSolver{
		stateDir: stateDir,
		wasmURL:  wasmURL,
		client:   client,
	}
}

func (p *PowSolver) cachePath() string {
	if p.stateDir == "" {
		return ""
	}
	return filepath.Join(p.stateDir, "cache", "deepseek_pow.wasm")
}

func (p *PowSolver) loadCompiled(ctx context.Context) (wazero.Runtime, wazero.CompiledModule, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.compiled != nil && p.rt != nil {
		return p.rt, p.compiled, nil
	}

	var wasmBytes []byte
	cacheFile := p.cachePath()
	if cacheFile != "" {
		if raw, err := os.ReadFile(cacheFile); err == nil && bytes.HasPrefix(raw, []byte("\x00asm")) {
			wasmBytes = raw
		}
	}

	if len(wasmBytes) == 0 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.wasmURL, nil)
		if err != nil {
			return nil, nil, err
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("fetch PoW WASM: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, nil, fmt.Errorf("fetch PoW WASM: HTTP %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		if err != nil {
			return nil, nil, fmt.Errorf("read PoW WASM: %w", err)
		}
		if !bytes.HasPrefix(raw, []byte("\x00asm")) {
			return nil, nil, errors.New("downloaded PoW asset is not a valid WASM binary")
		}
		wasmBytes = raw
		if cacheFile != "" {
			_ = portable.WriteFileAtomic(cacheFile, wasmBytes, 0600)
		}
	}

	rt := wazero.NewRuntime(context.Background())
	if _, err := rt.NewHostModuleBuilder("wbg").Instantiate(ctx); err != nil {
		_ = rt.Close(context.Background())
		return nil, nil, err
	}
	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		_ = rt.Close(context.Background())
		if cacheFile != "" {
			_ = os.Remove(cacheFile)
		}
		return nil, nil, fmt.Errorf("compile PoW WASM: %w", err)
	}
	p.rt = rt
	p.compiled = compiled
	return p.rt, p.compiled, nil
}

// Solve computes the integer DeepSeekHashV1 PoW answer.
func (p *PowSolver) Solve(ctx context.Context, ch PowChallenge) (int64, error) {
	if ch.Algorithm != "DeepSeekHashV1" {
		return 0, fmt.Errorf("unsupported PoW algorithm: %s", ch.Algorithm)
	}
	if ch.ExpireAt <= 0 {
		return 0, errors.New("PoW challenge missing expire_at")
	}

	rt, compiled, err := p.loadCompiled(ctx)
	if err != nil {
		return 0, err
	}

	mod, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return 0, fmt.Errorf("instantiate PoW WASM: %w", err)
	}
	defer mod.Close(ctx)

	mem := mod.Memory()
	addSP := mod.ExportedFunction("__wbindgen_add_to_stack_pointer")
	alloc := mod.ExportedFunction("__wbindgen_export_0")
	solveFn := mod.ExportedFunction("wasm_solve")
	if mem == nil || addSP == nil || alloc == nil || solveFn == nil {
		return 0, errors.New("PoW WASM module missing required wasm-bindgen exports")
	}

	neg16 := int32(-16)
	spRes, err := addSP.Call(ctx, uint64(uint32(neg16)))
	if err != nil || len(spRes) == 0 {
		return 0, fmt.Errorf("stack pointer alloc failed: %w", err)
	}
	retptr := uint32(spRes[0])
	defer func() {
		_, _ = addSP.Call(context.Background(), 16)
	}()

	writeUTF8 := func(s string) (uint32, uint32, error) {
		b := []byte(s)
		size := uint64(len(b))
		if size == 0 {
			size = 1
		}
		res, err := alloc.Call(ctx, size, 1)
		if err != nil || len(res) == 0 {
			return 0, 0, fmt.Errorf("WASM alloc failed: %w", err)
		}
		ptr := uint32(res[0])
		if len(b) > 0 && !mem.Write(ptr, b) {
			return 0, 0, errors.New("WASM memory write out of range")
		}
		return ptr, uint32(len(b)), nil
	}

	ptr0, len0, err := writeUTF8(ch.Challenge)
	if err != nil {
		return 0, err
	}
	prefix := fmt.Sprintf("%s_%d_", ch.Salt, ch.ExpireAt)
	ptr1, len1, err := writeUTF8(prefix)
	if err != nil {
		return 0, err
	}

	if _, err := solveFn.Call(
		ctx,
		uint64(retptr),
		uint64(ptr0),
		uint64(len0),
		uint64(ptr1),
		uint64(len1),
		math.Float64bits(ch.Difficulty),
	); err != nil {
		return 0, fmt.Errorf("wasm_solve call failed: %w", err)
	}

	status, ok := mem.ReadUint32Le(retptr)
	if !ok {
		return 0, errors.New("failed to read PoW status from WASM memory")
	}
	if status == 0 {
		return 0, errors.New("PoW solver failed to find solution")
	}
	valBits, ok := mem.ReadUint64Le(retptr + 8)
	if !ok {
		return 0, errors.New("failed to read PoW value from WASM memory")
	}
	answer := math.Float64frombits(valBits)
	if math.IsNaN(answer) || math.IsInf(answer, 0) || math.Trunc(answer) != answer {
		return 0, errors.New("PoW solver returned non-integer answer")
	}
	return int64(answer), nil
}

// Close releases the underlying wazero runtime.
func (p *PowSolver) Close() error {
	p.mu.Lock()
	rt := p.rt
	p.rt = nil
	p.compiled = nil
	p.mu.Unlock()
	if rt != nil {
		return rt.Close(context.Background())
	}
	return nil
}
