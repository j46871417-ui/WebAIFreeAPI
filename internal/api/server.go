package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/providers"
	"webaifree.local/v2/internal/security"
)

const (
	maxAPIConcurrency     = 64
	maxControlConcurrency = 32
	maxAPIBodyBytes       = 8 * 1024 * 1024
	maxControlBodyBytes   = 2 * 1024 * 1024
)

func randomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// APIServer serves /v1/models, /v1/chat/completions, /v1/responses, and /v1/messages.
type APIServer struct {
	ln          net.Listener
	srv         *http.Server
	completer   Completer
	events      *portable.EventLog
	bindAll     bool
	sem         chan struct{}
	keyMu       sync.RWMutex
	apiKey      string
}

// StartAPIServer starts the bounded OpenAI/Anthropic/Responses API HTTP server.
func StartAPIServer(addr, apiKey string, bindAll bool, completer Completer, events *portable.EventLog) (*APIServer, error) {
	if bindAll && strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("refusing to bind API server to 0.0.0.0 without a configured API key")
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	s := &APIServer{
		ln:        ln,
		completer: completer,
		events:    events,
		bindAll:   bindAll,
		apiKey:    strings.TrimSpace(apiKey),
		sem:       make(chan struct{}, maxAPIConcurrency),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", s.handleModels)
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/v1/responses", s.handleResponses)
	mux.HandleFunc("/v1/messages", s.handleAnthropicMessages)

	s.srv = &http.Server{
		Handler:           s.wrapMiddleware(mux),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

// Addr returns the bound TCP address (host:port).
func (s *APIServer) Addr() string {
	return s.ln.Addr().String()
}

// SetAPIKey updates the active API key atomically.
func (s *APIServer) SetAPIKey(key string) {
	s.keyMu.Lock()
	s.apiKey = strings.TrimSpace(key)
	s.keyMu.Unlock()
}

func (s *APIServer) getAPIKey() string {
	s.keyMu.RLock()
	k := s.apiKey
	s.keyMu.RUnlock()
	return k
}

// Close shuts down the API server gracefully.
func (s *APIServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

func writeAPIError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": security.Redact(msg),
			"type":    errType,
		},
	})
}

func (s *APIServer) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.bindAll {
			if !security.ValidateLocalHost(r.Host) {
				writeAPIError(w, http.StatusForbidden, "forbidden", "invalid local Host header")
				return
			}
		}

		expectedKey := s.getAPIKey()
		providedKey := security.ExtractBearerOrAPIKey(r)
		if s.bindAll {
			if expectedKey == "" || !security.ConstantTimeEqual(providedKey, expectedKey) {
				writeAPIError(w, http.StatusUnauthorized, "authentication_error", "missing or invalid API key")
				return
			}
		} else {
			if expectedKey != "" && providedKey != "" {
				if !security.ConstantTimeEqual(providedKey, expectedKey) {
					writeAPIError(w, http.StatusUnauthorized, "authentication_error", "invalid API key")
					return
				}
			} else {
				// Without an API key header, require same OS-account loopback ownership AND disallow untrusted browser Origins.
				origin := strings.TrimSpace(r.Header.Get("Origin"))
				if origin != "" {
					writeAPIError(w, http.StatusForbidden, "forbidden", "cross-origin requests require an API key")
					return
				}
				if !security.IsCurrentUserLoopback(r.RemoteAddr, s.ln.Addr().String()) {
					writeAPIError(w, http.StatusUnauthorized, "authentication_error", "loopback peer verification failed or API key required")
					return
				}
			}
		}

		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		default:
			writeAPIError(w, http.StatusServiceUnavailable, "rate_limit_error", "server concurrency limit reached")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (s *APIServer) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   providers.ListOpenAIModels(),
	})
}

type chatMessageInput struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func flattenMessageContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if txt, ok := m["text"].(string); ok {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func buildPromptFromMessages(systemText string, messages []chatMessageInput, tools []ToolDef) string {
	var b strings.Builder
	if toolInstr := BuildToolSystemPrompt(tools); toolInstr != "" {
		b.WriteString("[SYSTEM]\n")
		b.WriteString(toolInstr)
		b.WriteString("\n")
	}
	if strings.TrimSpace(systemText) != "" {
		b.WriteString("[SYSTEM]\n")
		b.WriteString(strings.TrimSpace(systemText))
		b.WriteString("\n\n")
	}
	for _, msg := range messages {
		txt := flattenMessageContent(msg.Content)
		if strings.TrimSpace(txt) == "" {
			continue
		}
		role := strings.ToUpper(strings.TrimSpace(msg.Role))
		if role == "" {
			role = "USER"
		}
		fmt.Fprintf(&b, "[%s]\n%s\n\n", role, txt)
	}
	return strings.TrimSpace(b.String())
}

func writeSSEEvent(w http.ResponseWriter, eventName string, payload any) {
	data, _ := json.Marshal(payload)
	if eventName != "" {
		fmt.Fprintf(w, "event: %s\n", eventName)
	}
	fmt.Fprintf(w, "data: %s\n\n", string(data))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *APIServer) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAPIBodyBytes)
	var body struct {
		Model    string             `json:"model"`
		Messages []chatMessageInput `json:"messages"`
		Stream   bool               `json:"stream"`
		Tools    []ToolDef          `json:"tools"`
		Thinking bool               `json:"thinking"`
		Search   bool               `json:"search"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
		return
	}
	provSpec, modelSpec, ok := providers.FindProviderModel(body.Model)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("unknown model: %q", body.Model))
		return
	}
	prompt := buildPromptFromMessages("", body.Messages, body.Tools)
	if prompt == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "messages must contain non-empty text")
		return
	}

	req := providers.ChatRequest{
		Provider: provSpec.ID,
		Model:    modelSpec.ID,
		Prompt:   prompt,
		Thinking: body.Thinking || modelSpec.Reasoning,
		Search:   body.Search,
	}

	if !body.Stream {
		res, err := s.completer.Complete(r.Context(), req, nil)
		if err != nil {
			writeAPIError(w, providers.HTTPStatus(err), "provider_error", err.Error())
			return
		}
		cleanText, calls := ParseToolCalls(res.Text, body.Tools)
		finishReason := "stop"
		msg := map[string]any{"role": "assistant", "content": cleanText}
		if len(calls) > 0 {
			finishReason = "tool_calls"
			msg["tool_calls"] = calls
			if cleanText == "" {
				msg["content"] = nil
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      randomID("chatcmpl-"),
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   modelSpec.ID,
			"choices": []map[string]any{
				{"index": 0, "message": msg, "finish_reason": finishReason},
			},
			"usage": map[string]int{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
		})
		return
	}

	if len(body.Tools) > 0 {
		// Buffer tool responses before committing SSE stream so tool_calls extract cleanly.
		res, err := s.completer.Complete(r.Context(), req, nil)
		if err != nil {
			writeAPIError(w, providers.HTTPStatus(err), "provider_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		id := randomID("chatcmpl-")
		created := time.Now().Unix()
		cleanText, calls := ParseToolCalls(res.Text, body.Tools)
		if len(calls) > 0 {
			for idx, c := range calls {
				writeSSEEvent(w, "", map[string]any{
					"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{{
								"index":    idx,
								"id":       c.ID,
								"type":     "function",
								"function": c.Function,
							}},
						},
						"finish_reason": nil,
					}},
				})
			}
			writeSSEEvent(w, "", map[string]any{
				"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
			})
		} else {
			writeSSEEvent(w, "", map[string]any{
				"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": cleanText}, "finish_reason": nil}},
			})
			writeSSEEvent(w, "", map[string]any{
				"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}

	id := randomID("chatcmpl-")
	created := time.Now().Unix()
	headersSent := false
	ensureHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		writeSSEEvent(w, "", map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil}},
		})
	}

	_, err := s.completer.Complete(r.Context(), req, func(delta string) {
		if delta == "" {
			return
		}
		ensureHeaders()
		writeSSEEvent(w, "", map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": delta}, "finish_reason": nil}},
		})
	})
	if err != nil {
		if !headersSent {
			writeAPIError(w, providers.HTTPStatus(err), "provider_error", err.Error())
			return
		}
		writeSSEEvent(w, "", map[string]any{"error": map[string]any{"message": security.Redact(err.Error())}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	ensureHeaders()
	writeSSEEvent(w, "", map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": modelSpec.ID,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
	})
	fmt.Fprint(w, "data: [DONE]\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *APIServer) handleResponses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAPIBodyBytes)
	var body struct {
		Model        string `json:"model"`
		Input        any    `json:"input"`
		Instructions string `json:"instructions"`
		Stream       bool   `json:"stream"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
		return
	}
	provSpec, modelSpec, ok := providers.FindProviderModel(body.Model)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("unknown model: %q", body.Model))
		return
	}
	var msgs []chatMessageInput
	switch v := body.Input.(type) {
	case string:
		msgs = []chatMessageInput{{Role: "user", Content: v}}
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				role, _ := m["role"].(string)
				msgs = append(msgs, chatMessageInput{Role: role, Content: m["content"]})
			}
		}
	}
	prompt := buildPromptFromMessages(body.Instructions, msgs, nil)
	if prompt == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "input must be non-empty")
		return
	}
	req := providers.ChatRequest{
		Provider: provSpec.ID,
		Model:    modelSpec.ID,
		Prompt:   prompt,
		Thinking: modelSpec.Reasoning,
	}

	respID := randomID("resp_")
	if !body.Stream {
		res, err := s.completer.Complete(r.Context(), req, nil)
		if err != nil {
			writeAPIError(w, providers.HTTPStatus(err), "provider_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     respID,
			"object": "response",
			"status": "completed",
			"model":  modelSpec.ID,
			"output": []map[string]any{{
				"id":     randomID("msg_"),
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"content": []map[string]any{{
					"type": "output_text",
					"text": res.Text,
				}},
			}},
		})
		return
	}

	headersSent := false
	var full strings.Builder
	ensureHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		writeSSEEvent(w, "response.created", map[string]any{
			"type":     "response.created",
			"response": map[string]any{"id": respID, "object": "response", "status": "in_progress", "model": modelSpec.ID},
		})
	}
	res, err := s.completer.Complete(r.Context(), req, func(delta string) {
		if delta == "" {
			return
		}
		ensureHeaders()
		full.WriteString(delta)
		writeSSEEvent(w, "response.output_text.delta", map[string]any{
			"type":         "response.output_text.delta",
			"response_id":  respID,
			"output_index": 0,
			"content_index": 0,
			"delta":        delta,
		})
	})
	if err != nil {
		if !headersSent {
			writeAPIError(w, providers.HTTPStatus(err), "provider_error", err.Error())
			return
		}
		writeSSEEvent(w, "error", map[string]any{"type": "error", "message": security.Redact(err.Error())})
		return
	}
	ensureHeaders()
	finalText := res.Text
	if finalText == "" {
		finalText = full.String()
	}
	writeSSEEvent(w, "response.completed", map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id": respID, "object": "response", "status": "completed", "model": modelSpec.ID,
			"output": []map[string]any{{
				"type": "message", "role": "assistant",
				"content": []map[string]any{{"type": "output_text", "text": finalText}},
			}},
		},
	})
}

func (s *APIServer) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAPIBodyBytes)
	var body struct {
		Model    string             `json:"model"`
		System   any                `json:"system"`
		Messages []chatMessageInput `json:"messages"`
		Stream   bool               `json:"stream"`
		Tools    []ToolDef          `json:"tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
		return
	}
	provSpec, modelSpec, ok := providers.FindProviderModel(body.Model)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("unknown model: %q", body.Model))
		return
	}
	prompt := buildPromptFromMessages(flattenMessageContent(body.System), body.Messages, body.Tools)
	if prompt == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request_error", "messages must contain non-empty text")
		return
	}

	req := providers.ChatRequest{
		Provider: provSpec.ID,
		Model:    modelSpec.ID,
		Prompt:   prompt,
		Thinking: modelSpec.Reasoning,
	}

	msgID := randomID("msg_")
	if !body.Stream {
		res, err := s.completer.Complete(r.Context(), req, nil)
		if err != nil {
			writeAPIError(w, providers.HTTPStatus(err), "api_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          msgID,
			"type":        "message",
			"role":        "assistant",
			"model":       modelSpec.ID,
			"content":     []map[string]any{{"type": "text", "text": res.Text}},
			"stop_reason": "end_turn",
			"usage":       map[string]int{"input_tokens": 0, "output_tokens": 0},
		})
		return
	}

	headersSent := false
	ensureHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		writeSSEEvent(w, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id": msgID, "type": "message", "role": "assistant", "model": modelSpec.ID,
				"content": []any{}, "stop_reason": nil,
				"usage": map[string]int{"input_tokens": 0, "output_tokens": 0},
			},
		})
		writeSSEEvent(w, "content_block_start", map[string]any{
			"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""},
		})
	}
	_, err := s.completer.Complete(r.Context(), req, func(delta string) {
		if delta == "" {
			return
		}
		ensureHeaders()
		writeSSEEvent(w, "content_block_delta", map[string]any{
			"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": delta},
		})
	})
	if err != nil {
		if !headersSent {
			writeAPIError(w, providers.HTTPStatus(err), "api_error", err.Error())
			return
		}
		writeSSEEvent(w, "error", map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": security.Redact(err.Error())}})
		return
	}
	ensureHeaders()
	writeSSEEvent(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	writeSSEEvent(w, "message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 0}})
	writeSSEEvent(w, "message_stop", map[string]any{"type": "message_stop"})
}

// ControlServer serves authenticated loopback-only GUI <-> Core control endpoints (ZERO CORS!).
type ControlServer struct {
	ln         net.Listener
	srv        *http.Server
	ctrl       *Controller
	token      string
	sem        chan struct{}
	onShutdown func()
}

// StartControlServer binds strictly on 127.0.0.1 and enforces Host, OS loopback peer owner, Bearer token, and Content-Type.
func StartControlServer(addr, token string, ctrl *Controller, onShutdown func()) (*ControlServer, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("control token must not be empty")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return nil, errors.New("control server may bind only to 127.0.0.1")
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	cs := &ControlServer{
		ln:         ln,
		ctrl:       ctrl,
		token:      token,
		sem:        make(chan struct{}, maxControlConcurrency),
		onShutdown: onShutdown,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/control/health", cs.handleHealth)
	mux.HandleFunc("/control/snapshot", cs.handleSnapshot)
	mux.HandleFunc("/control/doctor", cs.handleDoctor)
	mux.HandleFunc("/control/providers/", cs.handleProviderAction)
	mux.HandleFunc("/control/chat", cs.handleChat)
	mux.HandleFunc("/control/api/start", cs.handleAPIStart)
	mux.HandleFunc("/control/api/stop", cs.handleAPIStop)
	mux.HandleFunc("/control/settings", cs.handleSettings)
	mux.HandleFunc("/control/keys/regenerate", cs.handleRegenerateKey)
	mux.HandleFunc("/control/recovery", cs.handleRecovery)
	mux.HandleFunc("/control/shutdown", cs.handleShutdown)

	cs.srv = &http.Server{
		Handler:           cs.middleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = cs.srv.Serve(ln)
	}()
	return cs, nil
}

// Addr returns the bound loopback address (127.0.0.1:port).
func (cs *ControlServer) Addr() string {
	return cs.ln.Addr().String()
}

// Close shuts down the control server gracefully.
func (cs *ControlServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return cs.srv.Shutdown(ctx)
}

func (cs *ControlServer) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !security.ValidateLocalHost(r.Host) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "invalid Host header")
			return
		}
		if !security.IsCurrentUserLoopback(r.RemoteAddr, cs.ln.Addr().String()) {
			writeAPIError(w, http.StatusForbidden, "forbidden", "OS peer user mismatch")
			return
		}
		if !security.ConstantTimeEqual(security.ExtractBearerOrAPIKey(r), cs.token) {
			writeAPIError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid control token")
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if !strings.HasPrefix(ct, "application/json") {
				writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
				return
			}
		}
		select {
		case cs.sem <- struct{}{}:
			defer func() { <-cs.sem }()
		default:
			writeAPIError(w, http.StatusServiceUnavailable, "busy", "control server busy")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeControlJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (cs *ControlServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (cs *ControlServer) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
		return
	}
	writeControlJSON(w, http.StatusOK, cs.ctrl.Snapshot())
}

func (cs *ControlServer) handleDoctor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required")
		return
	}
	writeControlJSON(w, http.StatusOK, cs.ctrl.Doctor())
}

func (cs *ControlServer) handleProviderAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/control/providers/")
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || parts[0] == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "invalid provider action path")
		return
	}
	providerID, action := parts[0], parts[1]
	switch action {
	case "login":
		if err := cs.ctrl.LoginProvider(r.Context(), providerID); err != nil {
			writeControlJSON(w, providers.HTTPStatus(err), map[string]any{"ok": false, "error": security.Redact(err.Error())})
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "verify":
		res, err := cs.ctrl.VerifyProvider(r.Context(), providerID)
		if err != nil {
			writeControlJSON(w, providers.HTTPStatus(err), map[string]any{"ok": false, "error": security.Redact(err.Error())})
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "text": res.Text, "model": res.Model})
	case "logout":
		if err := cs.ctrl.LogoutProvider(providerID); err != nil {
			writeControlJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": security.Redact(err.Error())})
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeAPIError(w, http.StatusNotFound, "not_found", "unknown action")
	}
}

func (cs *ControlServer) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var body struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Prompt   string `json:"prompt"`
		Thinking bool   `json:"thinking"`
		Search   bool   `json:"search"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "prompt is required")
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	writeLine := func(v any) {
		line, _ := json.Marshal(v)
		_, _ = w.Write(append(line, '\n'))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}

	res, err := cs.ctrl.Providers().Complete(r.Context(), providers.ChatRequest{
		Provider: body.Provider,
		Model:    body.Model,
		Prompt:   body.Prompt,
		Thinking: body.Thinking,
		Search:   body.Search,
	}, func(delta string) {
		if delta != "" {
			writeLine(map[string]any{"type": "delta", "text": delta})
		}
	})
	if err != nil {
		code := string(providers.ErrUpstreamFailure)
		var pe *providers.ProviderError
		if errors.As(err, &pe) {
			code = string(pe.Code)
		}
		writeLine(map[string]any{"type": "error", "code": code, "message": security.Redact(err.Error())})
		return
	}
	writeLine(map[string]any{"type": "done", "text": res.Text, "model": res.Model})
}

func (cs *ControlServer) handleAPIStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	if err := cs.ctrl.StartAPI(); err != nil {
		writeControlJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": security.Redact(err.Error())})
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": cs.ctrl.Snapshot()})
}

func (cs *ControlServer) handleAPIStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	if err := cs.ctrl.StopAPI(); err != nil {
		writeControlJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": security.Redact(err.Error())})
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": cs.ctrl.Snapshot()})
}

func (cs *ControlServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "PUT required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var next portable.Settings
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_request", "invalid JSON")
		return
	}
	if err := cs.ctrl.UpdateSettings(next); err != nil {
		writeControlJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": security.Redact(err.Error())})
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": cs.ctrl.Snapshot()})
}

func (cs *ControlServer) handleRegenerateKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	key, err := cs.ctrl.RegenerateAPIKey()
	if err != nil {
		writeControlJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": security.Redact(err.Error())})
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true, "apiKey": key})
}

func (cs *ControlServer) handleRecovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBodyBytes)
	var opts portable.RecoveryOptions
	_ = json.NewDecoder(r.Body).Decode(&opts)
	report := cs.ctrl.RunRecovery(opts)
	writeControlJSON(w, http.StatusOK, report)
}

func (cs *ControlServer) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]any{"ok": true})
	if cs.onShutdown != nil {
		go cs.onShutdown()
	}
}
