package providers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/cdp"
	"webaifree.local/v2/internal/netproxy"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/vault"
)

const deepSeekVaultKey = "provider:deepseek"

// DeepSeekAuth holds stored credentials inside OS vault.
type DeepSeekAuth struct {
	CookieHeader string `json:"cookieHeader"`
	UserToken    string `json:"userToken"`
	HifLeim      string `json:"hifLeim,omitempty"`
	UserAgent    string `json:"userAgent,omitempty"`
	SavedAt      string `json:"savedAt"`
}

// ChatRequest is a unified request across all 7 providers.
type ChatRequest struct {
	Provider        string
	Model           string
	Prompt          string
	SessionID       string
	ParentMessageID *int64
	Thinking        bool
	Search          bool
}

// ChatResult is a unified completion output.
type ChatResult struct {
	Text                   string
	Model                  string
	SessionID              string
	LastAssistantMessageID *int64
}

// DeepSeekProvider implements direct HTTPS+SSE+WASM PoW communication with chat.deepseek.com.
type DeepSeekProvider struct {
	baseURL         string
	vault           vault.Store
	pow             *PowSolver
	client          *http.Client
	events          *portable.EventLog
	requestInterval time.Duration
	powSettle       time.Duration
	chunkTimeout    time.Duration
	profileDir      string

	// Lock ordering invariant: turnMu -> throttleMu (never reversed!) eliminates v1's deadlock.
	turnMu     sync.Mutex
	throttleMu sync.Mutex
	lastReq    time.Time
}

// NewDeepSeekProvider creates a DeepSeek direct HTTP provider.
func NewDeepSeekProvider(stateDir string, store vault.Store, events *portable.EventLog) *DeepSeekProvider {
	httpClient := &http.Client{
		Timeout: 180 * time.Second,
		Transport: &http.Transport{
			Proxy:                 netproxy.NewDefaultResolver().HTTPProxyFunc(),
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 45 * time.Second,
		},
	}
	return &DeepSeekProvider{
		baseURL:         "https://chat.deepseek.com",
		vault:           store,
		pow:             NewPowSolver(stateDir, DefaultDeepSeekWasmURL, httpClient),
		client:          httpClient,
		events:          events,
		requestInterval: 2500 * time.Millisecond,
		powSettle:       300 * time.Millisecond,
		chunkTimeout:    90 * time.Second,
		profileDir:      stateDir,
	}
}

func isValidDeepSeekToken(tok string) bool {
	t := strings.TrimSpace(tok)
	if len(t) < 16 {
		return false
	}
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || strings.ContainsAny(t, " \r\n\t\"") {
		return false
	}
	return true
}

// HasAuth returns true if non-empty DeepSeek session cookies/token exist in the vault.
func (d *DeepSeekProvider) HasAuth() bool {
	auth, err := d.loadAuth()
	return err == nil && auth.CookieHeader != "" && isValidDeepSeekToken(auth.UserToken)
}

// Logout removes stored DeepSeek credentials from the vault.
func (d *DeepSeekProvider) Logout() error {
	return d.vault.Delete(deepSeekVaultKey)
}

func (d *DeepSeekProvider) loadAuth() (DeepSeekAuth, error) {
	raw, err := d.vault.Get(deepSeekVaultKey)
	if err != nil {
		return DeepSeekAuth{}, NewError(ErrAuthRequired, err)
	}
	var auth DeepSeekAuth
	if err := json.Unmarshal(raw, &auth); err != nil {
		return DeepSeekAuth{}, NewError(ErrAuthRequired, err)
	}
	if strings.TrimSpace(auth.CookieHeader) == "" || !isValidDeepSeekToken(auth.UserToken) {
		return DeepSeekAuth{}, NewError(ErrAuthRequired, errors.New("incomplete DeepSeek credentials"))
	}
	return auth, nil
}

func (d *DeepSeekProvider) saveAuth(auth DeepSeekAuth) error {
	raw, err := json.Marshal(auth)
	if err != nil {
		return err
	}
	return d.vault.Set(deepSeekVaultKey, raw)
}

func (d *DeepSeekProvider) throttleWait(ctx context.Context) error {
	if d.requestInterval <= 0 {
		return nil
	}
	d.throttleMu.Lock()
	until := d.lastReq.Add(d.requestInterval)
	now := time.Now()
	wait := until.Sub(now)
	d.throttleMu.Unlock()

	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	d.throttleMu.Lock()
	d.lastReq = time.Now()
	d.throttleMu.Unlock()
	return nil
}

func (d *DeepSeekProvider) headers(auth DeepSeekAuth) http.Header {
	ua := auth.UserAgent
	if ua == "" {
		ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
	}
	h := http.Header{}
	h.Set("User-Agent", ua)
	h.Set("Accept", "*/*")
	h.Set("Content-Type", "application/json")
	h.Set("Origin", d.baseURL)
	h.Set("Referer", d.baseURL+"/")
	h.Set("Cookie", auth.CookieHeader)
	h.Set("Authorization", "Bearer "+auth.UserToken)
	h.Set("x-client-platform", "web")
	h.Set("x-client-locale", "ru")
	if auth.HifLeim != "" {
		h.Set("x-hif-leim", auth.HifLeim)
	}
	return h
}

func (d *DeepSeekProvider) doJSON(ctx context.Context, auth DeepSeekAuth, path string, body any, out any) error {
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := d.throttleWait(ctx); err != nil {
			return err
		}
		var reader io.Reader
		if rawBody != nil {
			reader = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+path, reader)
		if err != nil {
			return err
		}
		req.Header = d.headers(auth)

		resp, err := d.client.Do(req)
		if err != nil {
			return err
		}
		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			return readErr
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = NewError(ErrRateLimited, fmt.Errorf("HTTP 429 at %s", path))
			backoff := time.Duration(attempt+1) * 1500 * time.Millisecond
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return NewError(ErrAuthRequired, fmt.Errorf("HTTP %d at %s", resp.StatusCode, path))
		}
		var envelope struct {
			Code int             `json:"code"`
			Msg  string          `json:"msg"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(respBytes, &envelope); err != nil {
			return NewError(ErrUpstreamFailure, fmt.Errorf("non-JSON HTTP %d from %s", resp.StatusCode, path))
		}
		if envelope.Code == 40002 || envelope.Code == 40003 {
			return NewError(ErrAuthRequired, fmt.Errorf("code %d: %s", envelope.Code, envelope.Msg))
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || envelope.Code != 0 {
			return NewError(ErrUpstreamFailure, fmt.Errorf("HTTP %d code=%d msg=%s", resp.StatusCode, envelope.Code, envelope.Msg))
		}
		if out != nil {
			if err := json.Unmarshal(envelope.Data, out); err != nil {
				return err
			}
		}
		return nil
	}
	return lastErr
}

func (d *DeepSeekProvider) createSession(ctx context.Context, auth DeepSeekAuth) (string, error) {
	var data struct {
		BizData struct {
			ChatSession struct {
				ID string `json:"id"`
			} `json:"chat_session"`
		} `json:"biz_data"`
	}
	if err := d.doJSON(ctx, auth, "/api/v0/chat_session/create", map[string]any{}, &data); err != nil {
		return "", err
	}
	if data.BizData.ChatSession.ID == "" {
		return "", NewError(ErrUpstreamFailure, errors.New("missing chat_session.id"))
	}
	return data.BizData.ChatSession.ID, nil
}

func (d *DeepSeekProvider) createPowHeader(ctx context.Context, auth DeepSeekAuth, targetPath string) (string, error) {
	var data struct {
		BizData struct {
			Challenge PowChallenge `json:"challenge"`
		} `json:"biz_data"`
	}
	if err := d.doJSON(ctx, auth, "/api/v0/chat/create_pow_challenge", map[string]any{"target_path": targetPath}, &data); err != nil {
		return "", err
	}
	ans, err := d.pow.Solve(ctx, data.BizData.Challenge)
	if err != nil {
		return "", NewError(ErrUpstreamFailure, err)
	}
	payload := map[string]any{
		"algorithm":   data.BizData.Challenge.Algorithm,
		"challenge":   data.BizData.Challenge.Challenge,
		"salt":        data.BizData.Challenge.Salt,
		"answer":      ans,
		"signature":   data.BizData.Challenge.Signature,
		"target_path": targetPath,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// Complete executes a full DeepSeek completion without re-entrant rate-limiter deadlocks.
func (d *DeepSeekProvider) Complete(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	d.turnMu.Lock()
	defer d.turnMu.Unlock()

	auth, err := d.loadAuth()
	if err != nil {
		return ChatResult{}, err
	}

	_, spec, ok := FindProviderModel(req.Model)
	if !ok {
		spec = Catalog[0].Models[0]
	}
	if req.Model == "" {
		req.Model = spec.ID
	}

	sessionID := req.SessionID
	if sessionID == "" {
		sessionID, err = d.createSession(ctx, auth)
		if err != nil {
			return ChatResult{}, err
		}
	}

	const completionPath = "/api/v0/chat/completion"
	powHeader, err := d.createPowHeader(ctx, auth, completionPath)
	if err != nil {
		return ChatResult{}, err
	}

	if d.powSettle > 0 {
		t := time.NewTimer(d.powSettle)
		select {
		case <-ctx.Done():
			t.Stop()
			return ChatResult{}, ctx.Err()
		case <-t.C:
		}
	}

	if err := d.throttleWait(ctx); err != nil {
		return ChatResult{}, err
	}

	body := map[string]any{
		"chat_session_id":   sessionID,
		"parent_message_id": req.ParentMessageID,
		"preempt":           false,
		"prompt":            req.Prompt,
		"ref_file_ids":      []string{},
		"thinking_enabled":  req.Thinking || spec.Reasoning,
		"search_enabled":    req.Search,
	}
	if spec.APIModel != "" {
		body["model_type"] = spec.APIModel
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return ChatResult{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+completionPath, bytes.NewReader(rawBody))
	if err != nil {
		return ChatResult{}, err
	}
	httpReq.Header = d.headers(auth)
	httpReq.Header.Set("X-DS-PoW-Response", powHeader)

	resp, err := d.client.Do(httpReq)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ChatResult{}, NewError(ErrAuthRequired, fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return ChatResult{}, NewError(ErrRateLimited, errors.New("HTTP 429 on completion"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return ChatResult{}, NewError(ErrUpstreamFailure, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(snippet)))
	}

	sseRes, err := ParseDeepSeekSSE(ctx, resp.Body, req.Thinking || spec.Reasoning, d.chunkTimeout, onDelta)
	if err != nil {
		return ChatResult{}, err
	}
	return ChatResult{
		Text:                   sseRes.Text,
		Model:                  req.Model,
		SessionID:              sessionID,
		LastAssistantMessageID: sseRes.LastAssistantMessageID,
	}, nil
}

// Login opens the user's preferred Chromium browser in an app-owned profile until DeepSeek auth is captured.
func (d *DeepSeekProvider) Login(ctx context.Context, profileDir, browserPref string) error {
	proc, err := cdp.LaunchBrowser(ctx, cdp.LaunchOptions{
		BrowserPreference: browserPref,
		ProfileDir:        profileDir,
		InitialURL:        "https://chat.deepseek.com/",
		Logf: func(format string, args ...any) {
			if d.events != nil {
				d.events.Infof("cdp", format, args...)
			}
		},
	})
	if err != nil {
		return err
	}
	defer proc.Close()

	if d.events != nil {
		d.events.Infof("providers", "deepseek: открыт браузер %s для входа", proc.Candidate.Name)
	}

	if _, sid, err := proc.Session.AttachPageMatching(ctx, "deepseek.com"); err == nil {
		proc.Session.SetDefaultSession(sid)
	}

	const loginPollJS = `(() => {
		try {
			const v = localStorage.getItem("userToken");
			let tok = "";
			if (v) {
				try {
					const p = JSON.parse(v);
					if (p && typeof p === "object") {
						tok = (typeof p.value === "string") ? p.value : "";
					} else if (typeof p === "string") {
						tok = p;
					}
				} catch {
					tok = String(v);
				}
			}
			return {
				host: String(location.hostname || ""),
				path: String(location.pathname || ""),
				token: tok,
				ua: String(navigator.userAgent || "")
			};
		} catch {
			return { host: "", path: "", token: "", ua: "" };
		}
	})()`

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-proc.Done():
			return NewError(ErrAuthRequired, errors.New("окно браузера закрыто до завершения входа"))
		case <-ticker.C:
			var pageState struct {
				Host  string `json:"host"`
				Path  string `json:"path"`
				Token string `json:"token"`
				UA    string `json:"ua"`
			}
			evalErr := proc.Session.Evaluate(ctx, loginPollJS, false, &pageState)
			if evalErr != nil || !strings.HasSuffix(strings.ToLower(pageState.Host), "deepseek.com") {
				if _, sid, attachErr := proc.Session.AttachPageMatching(ctx, "deepseek.com"); attachErr == nil {
					proc.Session.SetDefaultSession(sid)
					if evalErr != nil {
						_ = proc.Session.Evaluate(ctx, loginPollJS, false, &pageState)
					}
				}
			}

			cookies, err := proc.Session.GetCookies(ctx, []string{"https://chat.deepseek.com"})
			if err != nil {
				continue
			}
			var hasSessionCookie bool
			var pairs []string
			for _, c := range cookies {
				if c.Name != "" && c.Value != "" {
					pairs = append(pairs, c.Name+"="+c.Value)
				}
				if c.Name == "ds_session_id" && c.Value != "" {
					hasSessionCookie = true
				}
			}

			tok := strings.TrimSpace(pageState.Token)
			onDeepSeek := strings.HasSuffix(strings.ToLower(pageState.Host), "deepseek.com")
			onSignIn := strings.Contains(strings.ToLower(pageState.Path), "sign_in")
			if isValidDeepSeekToken(tok) && !onSignIn && (hasSessionCookie || (onDeepSeek && len(pairs) > 0)) {
				return d.saveAuth(DeepSeekAuth{
					CookieHeader: strings.Join(pairs, "; "),
					UserToken:    tok,
					UserAgent:    pageState.UA,
					SavedAt:      time.Now().UTC().Format(time.RFC3339),
				})
			}
		}
	}
}

// Close frees the PoW WASM runtime.
func (d *DeepSeekProvider) Close() error {
	if d.pow != nil {
		return d.pow.Close()
	}
	return nil
}
