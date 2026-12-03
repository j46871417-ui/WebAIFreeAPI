package providers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/cdp"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/vault"
)

const qwenVaultKey = "provider:qwen"

// QwenAuth stores Qwen session cookies and JWT inside the OS vault.
type QwenAuth struct {
	Token     string       `json:"token"`
	Cookies   []cdp.Cookie `json:"cookies"`
	UserAgent string       `json:"userAgent,omitempty"`
	SavedAt   string       `json:"savedAt"`
}

// QwenProvider drives chat.qwen.ai via browser-proxied fetch over raw stealth CDP (so Alibaba bx-ua signing runs natively).
type QwenProvider struct {
	stateDir    string
	vault       vault.Store
	events      *portable.EventLog
	queue       *SerializedTurnQueue
	mu          sync.Mutex
	proc        *cdp.BrowserProcess
	browserPref string
}

// NewQwenProvider constructs a Qwen CDP provider.
func NewQwenProvider(stateDir string, store vault.Store, events *portable.EventLog, browserPref string) *QwenProvider {
	return &QwenProvider{
		stateDir:    stateDir,
		vault:       store,
		events:      events,
		queue:       &SerializedTurnQueue{},
		browserPref: browserPref,
	}
}

func (q *QwenProvider) profileDir() string {
	return filepath.Join(q.stateDir, "profiles", "qwen")
}

// SetBrowserPreference updates the preferred Chromium browser ID.
func (q *QwenProvider) SetBrowserPreference(pref string) {
	q.mu.Lock()
	q.browserPref = pref
	q.mu.Unlock()
}

// HasAuth checks whether a non-empty Qwen token exists in the vault.
func (q *QwenProvider) HasAuth() bool {
	auth, err := q.loadAuth()
	return err == nil && strings.TrimSpace(auth.Token) != ""
}

func (q *QwenProvider) loadAuth() (QwenAuth, error) {
	raw, err := q.vault.Get(qwenVaultKey)
	if err != nil {
		return QwenAuth{}, NewError(ErrAuthRequired, err)
	}
	var auth QwenAuth
	if err := json.Unmarshal(raw, &auth); err != nil || strings.TrimSpace(auth.Token) == "" {
		return QwenAuth{}, NewError(ErrAuthRequired, errors.New("missing Qwen token"))
	}
	return auth, nil
}

// Logout closes Qwen's browser session and deletes stored credentials.
func (q *QwenProvider) Logout() error {
	_ = q.Close()
	return q.vault.Delete(qwenVaultKey)
}

// Close closes Qwen's isolated CDP browser process.
func (q *QwenProvider) Close() error {
	q.mu.Lock()
	proc := q.proc
	q.proc = nil
	q.mu.Unlock()
	if proc != nil {
		return proc.Close()
	}
	return nil
}

// Login opens chat.qwen.ai in an isolated app profile until a JWT token + cookies are captured.
func (q *QwenProvider) Login(ctx context.Context, browserPref string, clearSession bool) error {
	_ = q.Close()
	proc, err := cdp.LaunchBrowser(ctx, cdp.LaunchOptions{
		BrowserPreference: browserPref,
		ProfileDir:        q.profileDir(),
		InitialURL:        "https://chat.qwen.ai/",
		Logf: func(format string, args ...any) {
			if q.events != nil {
				q.events.Infof("cdp", format, args...)
			}
		},
	})
	if err != nil {
		return err
	}
	defer proc.Close()

	if _, sid, err := proc.Session.AttachFirstPage(ctx); err == nil {
		proc.Session.SetDefaultSession(sid)
	}

	if clearSession {
		// Wait until origin is loaded before calling localStorage.removeItem (fixes v1 about:blank SecurityError!).
		_ = proc.Session.ClearBrowserCookies(ctx)
		_ = proc.Session.Navigate(ctx, "https://chat.qwen.ai/")
		_ = sleepCtx(ctx, 1500*time.Millisecond)
		_ = proc.Session.Evaluate(ctx, `try { localStorage.removeItem("token"); } catch {}`, false, nil)
		_ = proc.Session.Navigate(ctx, "https://chat.qwen.ai/")
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-proc.Done():
			return NewError(ErrAuthRequired, errors.New("окно входа Qwen закрыто до завершения входа"))
		case <-ticker.C:
			var token string
			_ = proc.Session.Evaluate(ctx, `(() => { try { return (localStorage.getItem("token") || "").trim(); } catch { return ""; } })()`, false, &token)
			if token == "" {
				continue
			}
			cookies, err := proc.Session.GetCookies(ctx, []string{"https://chat.qwen.ai"})
			if err != nil {
				continue
			}
			var ua string
			_ = proc.Session.Evaluate(ctx, `navigator.userAgent`, false, &ua)
			raw, err := json.Marshal(QwenAuth{
				Token:     token,
				Cookies:   cookies,
				UserAgent: ua,
				SavedAt:   time.Now().UTC().Format(time.RFC3339),
			})
			if err != nil {
				return err
			}
			return q.vault.Set(qwenVaultKey, raw)
		}
	}
}

func (q *QwenProvider) ensureSession(ctx context.Context) (*cdp.Session, QwenAuth, error) {
	auth, err := q.loadAuth()
	if err != nil {
		return nil, QwenAuth{}, err
	}

	q.mu.Lock()
	if q.proc != nil {
		select {
		case <-q.proc.Done():
			q.proc = nil
		default:
			sess := q.proc.Session
			q.mu.Unlock()
			return sess, auth, nil
		}
	}
	pref := q.browserPref
	q.mu.Unlock()

	proc, err := cdp.LaunchBrowser(ctx, cdp.LaunchOptions{
		BrowserPreference: pref,
		ProfileDir:        q.profileDir(),
		Headless:          true,
		InitialURL:        "about:blank",
		Logf: func(format string, args ...any) {
			if q.events != nil {
				q.events.Infof("cdp", format, args...)
			}
		},
	})
	if err != nil {
		return nil, QwenAuth{}, err
	}
	if _, sid, err := proc.Session.AttachFirstPage(ctx); err == nil {
		proc.Session.SetDefaultSession(sid)
	}
	_ = proc.Session.SetCookies(ctx, auth.Cookies)
	if err := proc.Session.Navigate(ctx, "https://chat.qwen.ai/"); err != nil {
		_ = proc.Close()
		return nil, QwenAuth{}, err
	}
	_ = sleepCtx(ctx, 1200*time.Millisecond)
	tokJSON, _ := json.Marshal(auth.Token)
	_ = proc.Session.Evaluate(ctx, fmt.Sprintf(`try { localStorage.setItem("token", %s); } catch {}`, string(tokJSON)), false, nil)

	q.mu.Lock()
	q.proc = proc
	q.mu.Unlock()
	return proc.Session, auth, nil
}

// Complete sends a Qwen completion through the browser page's fetch interceptor with per-request unique callback IDs.
func (q *QwenProvider) Complete(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	release, err := q.queue.Acquire(ctx)
	if err != nil {
		return ChatResult{}, err
	}
	defer release()

	sess, auth, err := q.ensureSession(ctx)
	if err != nil {
		return ChatResult{}, err
	}

	model := req.Model
	if model == "" || model == "qwen" {
		model = "qwen3.7-plus"
	}

	var randBuf [8]byte
	_, _ = rand.Read(randBuf[:])
	reqID := hex.EncodeToString(randBuf[:])
	bindingName := "__wafa_qwen_" + reqID

	streamCh := make(chan string, 64)
	unsub, err := sess.AddBinding(ctx, bindingName, func(payload string) {
		select {
		case streamCh <- payload:
		default:
		}
	})
	if err != nil {
		return ChatResult{}, err
	}
	defer unsub()

	// Note: Also support polling fallback on window.__wafaQueues[reqID] if Runtime.bindingCalled
	// is suppressed because Runtime.enable is intentionally not invoked!
	payloadJSON, _ := json.Marshal(map[string]any{
		"reqId":    reqID,
		"binding":  bindingName,
		"token":    auth.Token,
		"model":    model,
		"prompt":   req.Prompt,
		"thinking": req.Thinking,
		"search":   req.Search,
		"chatId":   req.SessionID,
	})

	expr := fmt.Sprintf(`(async (cfg) => {
		window.__wafaQueues = window.__wafaQueues || {};
		const q = window.__wafaQueues[cfg.reqId] = { chunks: [], done: false, error: "" };
		const emit = (chunk) => {
			q.chunks.push(chunk);
			try { if (typeof window[cfg.binding] === "function") window[cfg.binding](chunk); } catch {}
		};
		try {
			// Fixed regex literal: single \s* instead of double \\s*
			const umidMatch = document.cookie.match(/(?:^|;\s*)lswusea=([^;]+)/);
			const headers = {
				"Content-Type": "application/json",
				"Authorization": "Bearer " + cfg.token,
				"source": "web"
			};
			if (umidMatch && umidMatch[1]) headers["bx-umidtoken"] = umidMatch[1];

			let chatId = cfg.chatId;
			if (!chatId) {
				const createRes = await fetch("https://chat.qwen.ai/api/v2/chats/new", {
					method: "POST",
					credentials: "include",
					headers,
					body: JSON.stringify({ title: "New Chat", models: [cfg.model], chat_mode: "normal", chat_type: "t2t" })
				});
				const createJson = await createRes.json();
				if (!createRes.ok || !createJson?.data?.id) {
					throw new Error("AUTH_REQUIRED: HTTP " + createRes.status);
				}
				chatId = createJson.data.id;
			}

			const body = {
				stream: true,
				version: "2.1",
				incremental_output: true,
				chat_id: chatId,
				chat_mode: "normal",
				model: cfg.model,
				messages: [{
					role: "user",
					content: cfg.prompt,
					user_action: "chat",
					files: [],
					models: [cfg.model],
					chat_type: "t2t",
					feature_config: {
						thinking_enabled: !!cfg.thinking,
						output_schema: "phase",
						auto_thinking: !!cfg.thinking,
						research_mode: "normal",
						auto_search: !!cfg.search
					},
					sub_chat_type: "t2t"
				}]
			};

			const compRes = await fetch("https://chat.qwen.ai/api/v2/chat/completions?chat_id=" + encodeURIComponent(chatId), {
				method: "POST",
				credentials: "include",
				headers,
				body: JSON.stringify(body)
			});
			if (compRes.status === 401 || compRes.status === 403) {
				throw new Error("AUTH_REQUIRED: HTTP " + compRes.status);
			}
			if (compRes.status === 429) {
				throw new Error("RATE_LIMITED: HTTP 429");
			}
			if (!compRes.ok || !compRes.body) {
				throw new Error("HTTP " + compRes.status);
			}
			const reader = compRes.body.getReader();
			const dec = new TextDecoder();
			while (true) {
				const { done, value } = await reader.read();
				if (done) break;
				emit(dec.decode(value, { stream: true }));
			}
			const tail = dec.decode();
			if (tail) emit(tail);
			q.done = true;
			return { chatId };
		} catch (e) {
			q.error = String(e && e.message || e);
			q.done = true;
			throw e;
		}
	})(%s)`, string(payloadJSON))

	// Run fetch asynchronously in browser while draining chunks safely via polling + binding.
	evalDone := make(chan error, 1)
	go func() {
		var out map[string]any
		evalDone <- sess.Evaluate(ctx, expr, true, &out)
	}()

	parser := NewQwenIncrementalParser(req.Thinking)
	var full strings.Builder
	pollTicker := time.NewTicker(40 * time.Millisecond)
	defer pollTicker.Stop()

	consumeRaw := func(raw string) {
		deltas := parser.Push(raw)
		for _, d := range deltas {
			if d != "" {
				full.WriteString(d)
				if onDelta != nil {
					onDelta(d)
				}
			}
		}
	}

	drainJS := fmt.Sprintf(`((id) => {
		const q = window.__wafaQueues && window.__wafaQueues[id];
		if (!q) return { chunks: [], done: true, error: "" };
		const chunks = q.chunks.splice(0, q.chunks.length);
		return { chunks, done: q.done, error: q.error };
	})(%q)`, reqID)

	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = sess.Evaluate(cleanCtx, fmt.Sprintf(`try { delete window.__wafaQueues[%q]; } catch {}`, reqID), false, nil)
		cancel()
	}()

	for {
		select {
		case <-ctx.Done():
			return ChatResult{}, ctx.Err()
		case chunk := <-streamCh:
			consumeRaw(chunk)
		case err := <-evalDone:
			var finalBatch struct {
				Chunks []string `json:"chunks"`
				Done   bool     `json:"done"`
				Error  string   `json:"error"`
			}
			_ = sess.Evaluate(ctx, drainJS, false, &finalBatch)
			for _, c := range finalBatch.Chunks {
				consumeRaw(c)
			}
			if tail := parser.Flush(); tail != "" {
				full.WriteString(tail)
				if onDelta != nil {
					onDelta(tail)
				}
			}
			if err != nil {
				msg := err.Error()
				switch {
				case strings.Contains(msg, "AUTH_REQUIRED"):
					return ChatResult{}, NewError(ErrAuthRequired, err)
				case strings.Contains(msg, "RATE_LIMITED"):
					return ChatResult{}, NewError(ErrRateLimited, err)
				default:
					return ChatResult{}, NewError(ErrUpstreamFailure, err)
				}
			}
			if full.Len() == 0 {
				return ChatResult{}, NewError(ErrEmptyResponse, nil)
			}
			return ChatResult{Text: full.String(), Model: model, SessionID: req.SessionID}, nil
		case <-pollTicker.C:
			var batch struct {
				Chunks []string `json:"chunks"`
				Done   bool     `json:"done"`
				Error  string   `json:"error"`
			}
			if err := sess.Evaluate(ctx, drainJS, false, &batch); err == nil {
				for _, c := range batch.Chunks {
					consumeRaw(c)
				}
			}
		}
	}
}

// QwenIncrementalParser handles both \r\n\r\n and \n\n SSE framing and phase separation.
type QwenIncrementalParser struct {
	thinkingEnabled bool
	thinkStarted    bool
	thinkEnded      bool
	buf             string
}

// NewQwenIncrementalParser creates an incremental SSE parser for Qwen streams.
func NewQwenIncrementalParser(thinkingEnabled bool) *QwenIncrementalParser {
	return &QwenIncrementalParser{thinkingEnabled: thinkingEnabled}
}

// Push feeds raw SSE bytes and emits clean assistant text deltas.
func (p *QwenIncrementalParser) Push(chunk string) []string {
	p.buf += chunk
	var deltas []string
	for {
		idx, sepLen := findSSEBoundary(p.buf)
		if idx < 0 {
			break
		}
		frame := p.buf[:idx]
		p.buf = p.buf[idx+sepLen:]
		if d := p.parseFrame(frame); d != "" {
			deltas = append(deltas, d)
		}
	}
	return deltas
}

// Flush closes any open <think> block at stream completion.
func (p *QwenIncrementalParser) Flush() string {
	var out strings.Builder
	if rem := strings.TrimSpace(p.buf); rem != "" {
		p.buf = ""
		out.WriteString(p.parseFrame(rem))
	}
	if p.thinkStarted && !p.thinkEnded {
		p.thinkEnded = true
		out.WriteString("\n</think>\n\n")
	}
	return out.String()
}

func (p *QwenIncrementalParser) parseFrame(frame string) string {
	_, data := parseRawSSEEvent(frame)
	if data == "" || data == "[DONE]" {
		return ""
	}
	var obj struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
				Phase   string `json:"phase"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(data), &obj); err != nil || len(obj.Choices) == 0 {
		return ""
	}
	d := obj.Choices[0].Delta
	if d.Content == "" {
		return ""
	}
	var out strings.Builder
	if d.Phase == "think" {
		if !p.thinkingEnabled {
			return ""
		}
		if !p.thinkStarted {
			p.thinkStarted = true
			out.WriteString("<think>\n")
		}
		out.WriteString(d.Content)
		return out.String()
	}
	if p.thinkStarted && !p.thinkEnded {
		p.thinkEnded = true
		out.WriteString("\n</think>\n\n")
	}
	out.WriteString(d.Content)
	return out.String()
}

var reQwenShortSessionError = regexp.MustCompile(`(?i)\b(?:token|session)\s+(?:expired|invalid)\b`)

// IsQwenSessionExpiredText checks short error payloads only (never triggers on long assistant prose!).
func IsQwenSessionExpiredText(text string) bool {
	if len(text) > 300 {
		return false
	}
	return reQwenShortSessionError.MatchString(text)
}
