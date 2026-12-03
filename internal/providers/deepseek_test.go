package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/vault"
)

func TestDeepSeekCompleteLoopbackNoDeadlock(t *testing.T) {
	wasmBytes := buildMockDeepSeekWasm()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sha3.wasm":
			w.Header().Set("Content-Type", "application/wasm")
			_, _ = w.Write(wasmBytes)
		case "/api/v0/chat_session/create":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"biz_data":{"chat_session":{"id":"sess-42"}}}}`))
		case "/api/v0/chat/create_pow_challenge":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"biz_data":{"challenge":{"algorithm":"DeepSeekHashV1","challenge":"ch","salt":"sl","difficulty":100,"expire_at":1700000000,"signature":"sig"}}}}`))
		case "/api/v0/chat/completion":
			if r.Header.Get("X-DS-PoW-Response") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"response_message_id\": 99}\n\n")
			fmt.Fprint(w, "data: {\"o\":\"APPEND\",\"p\":\"response/fragments/0/content\",\"v\":\"OK \"}\n\n")
			fmt.Fprint(w, "data: {\"o\":\"APPEND\",\"p\":\"response/fragments/0/content\",\"v\":\"v2\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := vault.NewMemoryStore()
	stateDir := t.TempDir()
	events := portable.NewEventLog()
	p := NewDeepSeekProvider(stateDir, store, events)
	defer p.Close()

	p.baseURL = srv.URL
	p.client = srv.Client()
	p.pow = NewPowSolver(stateDir, srv.URL+"/sha3.wasm", srv.Client())
	p.requestInterval = 0
	p.powSettle = 0

	authBytes, _ := json.Marshal(DeepSeekAuth{
		CookieHeader: "ds_session_id=test",
		UserToken:    "tok-test-1234567890",
	})
	if err := store.Set(deepSeekVaultKey, authBytes); err != nil {
		t.Fatalf("vault set: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var streamed strings.Builder
	res, err := p.Complete(ctx, ChatRequest{
		Provider: "deepseek",
		Model:    "deepseek-v4-flash",
		Prompt:   "Say OK v2",
	}, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("Complete failed (deadlock or error): %v", err)
	}
	if res.Text != "OK v2" || streamed.String() != "OK v2" || res.SessionID != "sess-42" {
		t.Fatalf("unexpected completion result: %+v streamed=%q", res, streamed.String())
	}
}

func TestIsValidDeepSeekToken(t *testing.T) {
	bad := []string{
		"",
		"short",
		`{"value":"","__version":"0"}`,
		`{"value":"abc"}`,
		"[1,2,3,4,5,6,7,8,9]",
		"token with spaces 123456",
	}
	for _, s := range bad {
		if isValidDeepSeekToken(s) {
			t.Fatalf("expected invalid token to be rejected: %q", s)
		}
	}
	if !isValidDeepSeekToken("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.valid") {
		t.Fatal("expected valid JWT-like token to be accepted")
	}
}
