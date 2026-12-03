package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/providers"
	"webaifree.local/v2/internal/security"
	"webaifree.local/v2/internal/vault"
)

type mockCompleter struct {
	block chan struct{}
	reply string
}

func (m *mockCompleter) Complete(ctx context.Context, req providers.ChatRequest, onDelta func(string)) (providers.ChatResult, error) {
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return providers.ChatResult{}, ctx.Err()
		}
	}
	text := m.reply
	if text == "" {
		text = "reply:" + req.Provider + ":" + req.Model
	}
	if onDelta != nil {
		mid := len(text) / 2
		onDelta(text[:mid])
		onDelta(text[mid:])
	}
	return providers.ChatResult{Text: text, Model: req.Model}, nil
}

func TestAPIServerDialectsAndSecurity(t *testing.T) {
	if _, err := StartAPIServer("0.0.0.0:0", "", true, &mockCompleter{}, nil); err == nil {
		t.Fatalf("expected BindAllInterfaces without API key to be refused")
	}

	key, _ := security.GenerateAPIKey()
	srv, err := StartAPIServer("127.0.0.1:0", key, false, &mockCompleter{}, portable.NewEventLog())
	if err != nil {
		t.Fatalf("StartAPIServer: %v", err)
	}
	defer srv.Close()
	baseURL := "http://" + srv.Addr()

	// 1. Wrong API key rejected with 401.
	reqWrong, _ := http.NewRequest("GET", baseURL+"/v1/models", nil)
	reqWrong.Header.Set("Authorization", "Bearer wrong")
	respWrong, err := http.DefaultClient.Do(reqWrong)
	if err != nil || respWrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong key, got resp=%v err=%v", respWrong, err)
	}
	respWrong.Body.Close()

	// 2. /v1/models returns all 7 providers including Gemini & Claude.
	reqMod, _ := http.NewRequest("GET", baseURL+"/v1/models", nil)
	reqMod.Header.Set("Authorization", "Bearer "+key)
	respMod, err := http.DefaultClient.Do(reqMod)
	if err != nil || respMod.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/models failed: %v %v", respMod, err)
	}
	var modPayload struct {
		Data []providers.OpenAIModelEntry `json:"data"`
	}
	_ = json.NewDecoder(respMod.Body).Decode(&modPayload)
	respMod.Body.Close()
	seenOwners := map[string]bool{}
	for _, m := range modPayload.Data {
		seenOwners[m.OwnedBy] = true
	}
	for _, id := range []string{"deepseek", "qwen", "chatgpt", "claude", "gemini", "grok", "mistral"} {
		if !seenOwners[id] {
			t.Fatalf("missing provider %q in /v1/models", id)
		}
	}

	// 3. /v1/chat/completions streaming emits finish_reason: null on deltas + stop on final + [DONE].
	reqChat, _ := http.NewRequest("POST", baseURL+"/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	reqChat.Header.Set("Authorization", "Bearer "+key)
	reqChat.Header.Set("Content-Type", "application/json")
	respChat, err := http.DefaultClient.Do(reqChat)
	if err != nil || respChat.StatusCode != http.StatusOK {
		t.Fatalf("chat stream failed: %v %v", respChat, err)
	}
	rawSSE, _ := io.ReadAll(respChat.Body)
	respChat.Body.Close()
	sseText := string(rawSSE)
	if !strings.Contains(sseText, `"finish_reason":null`) || !strings.Contains(sseText, `"finish_reason":"stop"`) || !strings.Contains(sseText, `data: [DONE]`) {
		t.Fatalf("invalid OpenAI SSE payload:\n%s", sseText)
	}

	// 4. /v1/messages works for Claude (was Unknown provider: claude in v1!).
	reqAnthropic, _ := http.NewRequest("POST", baseURL+"/v1/messages", strings.NewReader(`{"model":"claude-3-7-sonnet","messages":[{"role":"user","content":"hi"}]}`))
	reqAnthropic.Header.Set("x-api-key", key)
	reqAnthropic.Header.Set("Content-Type", "application/json")
	respAnt, err := http.DefaultClient.Do(reqAnthropic)
	if err != nil || respAnt.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/messages for Claude failed: %v %v", respAnt, err)
	}
	antBytes, _ := io.ReadAll(respAnt.Body)
	respAnt.Body.Close()
	if !strings.Contains(string(antBytes), "reply:claude:claude-3-7-sonnet") {
		t.Fatalf("unexpected Anthropic response: %s", string(antBytes))
	}

	// 5. /v1/responses non-stream works for Gemini.
	reqResp, _ := http.NewRequest("POST", baseURL+"/v1/responses", strings.NewReader(`{"model":"gemini-2.5-pro","input":"ping"}`))
	reqResp.Header.Set("Authorization", "Bearer "+key)
	reqResp.Header.Set("Content-Type", "application/json")
	respResp, err := http.DefaultClient.Do(reqResp)
	if err != nil || respResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/responses failed: %v %v", respResp, err)
	}
	respBytes, _ := io.ReadAll(respResp.Body)
	respResp.Body.Close()
	if !strings.Contains(string(respBytes), "reply:gemini:gemini-2.5-pro") {
		t.Fatalf("unexpected Responses API payload: %s", string(respBytes))
	}
}

func TestAPIServerSaturation503AndRecovery(t *testing.T) {
	blocker := make(chan struct{})
	srv, err := StartAPIServer("127.0.0.1:0", "k", false, &mockCompleter{block: blocker}, nil)
	if err != nil {
		t.Fatalf("StartAPIServer: %v", err)
	}
	defer srv.Close()
	baseURL := "http://" + srv.Addr()

	var wg sync.WaitGroup
	for i := 0; i < maxAPIConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("POST", baseURL+"/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hold"}]}`))
			req.Header.Set("Authorization", "Bearer k")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}

	// Wait until all 64 slots are occupied.
	deadline := time.Now().Add(3 * time.Second)
	got503 := false
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest("GET", baseURL+"/v1/models", nil)
		req.Header.Set("Authorization", "Bearer k")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			code := resp.StatusCode
			resp.Body.Close()
			if code == http.StatusServiceUnavailable {
				got503 = true
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	close(blocker)
	wg.Wait()

	if !got503 {
		t.Fatalf("expected 503 Service Unavailable at 64 concurrent slots")
	}

	// Verify 0 leaked slots after completion.
	reqAfter, _ := http.NewRequest("GET", baseURL+"/v1/models", nil)
	reqAfter.Header.Set("Authorization", "Bearer k")
	respAfter, err := http.DefaultClient.Do(reqAfter)
	if err != nil || respAfter.StatusCode != http.StatusOK {
		t.Fatalf("expected recovery to 200 OK after saturation, got %v %v", respAfter, err)
	}
	respAfter.Body.Close()
}

func TestControlServerIsolationAndAuth(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := NewController(dir, vault.NewMemoryStore())
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	token, _ := security.GenerateControlToken()
	cs, err := StartControlServer("127.0.0.1:0", token, ctrl, nil)
	if err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}
	defer cs.Close()
	baseURL := "http://" + cs.Addr()

	// Unauthenticated -> 401
	r1, err := http.Get(baseURL + "/control/health")
	if err != nil || r1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %v %v", r1, err)
	}
	r1.Body.Close()

	// Bad Host (DNS rebinding) -> 403
	reqHost, _ := http.NewRequest("GET", baseURL+"/control/health", nil)
	reqHost.Host = "evil.attacker.com:4317"
	reqHost.Header.Set("Authorization", "Bearer "+token)
	rHost, err := http.DefaultClient.Do(reqHost)
	if err != nil || rHost.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on bad Host header, got %v %v", rHost, err)
	}
	rHost.Body.Close()

	// Wrong Content-Type on POST/PUT -> 415
	reqCT, _ := http.NewRequest("POST", baseURL+"/control/recovery", bytes.NewBufferString("{}"))
	reqCT.Header.Set("Authorization", "Bearer "+token)
	reqCT.Header.Set("Content-Type", "text/plain")
	rCT, err := http.DefaultClient.Do(reqCT)
	if err != nil || rCT.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-JSON Content-Type, got %v %v", rCT, err)
	}
	rCT.Body.Close()

	// Valid authenticated snapshot -> 200 + zero CORS headers
	reqSnap, _ := http.NewRequest("GET", baseURL+"/control/snapshot", nil)
	reqSnap.Header.Set("Authorization", "Bearer "+token)
	rSnap, err := http.DefaultClient.Do(reqSnap)
	if err != nil || rSnap.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authenticated snapshot, got %v %v", rSnap, err)
	}
	if rSnap.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("control server must never emit CORS headers")
	}
	rSnap.Body.Close()
}
