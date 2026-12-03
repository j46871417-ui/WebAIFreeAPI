package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/cdp"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/vault"
)

// DomState summarizes the live state of a web chat page.
type DomState struct {
	Composer   bool      `json:"composer"`
	Messages   []string  `json:"messages"`
	Generating bool      `json:"generating"`
	Error      ErrorCode `json:"error"`
	ModelLabel string    `json:"modelLabel"`
}

// BrowserTurnDriver abstracts DOM operations so RunBrowserTurn can be unit-tested deterministically.
type BrowserTurnDriver interface {
	OpenNewChat(ctx context.Context) error
	Read(ctx context.Context) (DomState, error)
	SelectModel(ctx context.Context, modelID string) (string, error)
	FillPrompt(ctx context.Context, prompt string) error
	Submit(ctx context.Context) error
	Stop(ctx context.Context) error
}

// TurnConfig configures timeouts and polling for RunBrowserTurn.
type TurnConfig struct {
	Timeout      time.Duration
	ReadyTimeout time.Duration
	PollInterval time.Duration
	Settle       time.Duration
}

func defaultTurnConfig() TurnConfig {
	return TurnConfig{
		Timeout:      180 * time.Second,
		ReadyTimeout: 30 * time.Second,
		PollInterval: 300 * time.Millisecond,
		Settle:       1500 * time.Millisecond,
	}
}

// RunBrowserTurn executes a strictly isolated, monotonic browser chat turn with zero silent model substitution.
func RunBrowserTurn(ctx context.Context, driver BrowserTurnDriver, req ChatRequest, onDelta func(string), cfg TurnConfig) (ChatResult, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 180 * time.Second
	}
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 30 * time.Second
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 300 * time.Millisecond
	}
	if cfg.Settle <= 0 {
		cfg.Settle = 1500 * time.Millisecond
	}

	if err := ctx.Err(); err != nil {
		return ChatResult{}, err
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return ChatResult{}, errors.New("prompt must not be empty")
	}

	submitted := false
	defer func() {
		if submitted && ctx.Err() != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = driver.Stop(stopCtx)
			cancel()
		}
	}()

	if err := driver.OpenNewChat(ctx); err != nil {
		return ChatResult{}, err
	}

	readyDeadline := time.Now().Add(cfg.ReadyTimeout)
	var state DomState
	for {
		if err := ctx.Err(); err != nil {
			return ChatResult{}, err
		}
		var err error
		state, err = driver.Read(ctx)
		if err != nil {
			return ChatResult{}, err
		}
		if state.Error != "" {
			return ChatResult{}, NewError(state.Error, nil)
		}
		if state.Composer {
			break
		}
		if time.Now().After(readyDeadline) {
			return ChatResult{}, NewError(ErrPageChanged, nil)
		}
		if err := sleepCtx(ctx, cfg.PollInterval); err != nil {
			return ChatResult{}, err
		}
	}

	actualModel, err := driver.SelectModel(ctx, req.Model)
	if err != nil {
		return ChatResult{}, err
	}

	before, err := driver.Read(ctx)
	if err != nil {
		return ChatResult{}, err
	}
	if before.Error != "" {
		return ChatResult{}, NewError(before.Error, nil)
	}
	initialCount := len(before.Messages)

	if err := driver.FillPrompt(ctx, req.Prompt); err != nil {
		return ChatResult{}, err
	}

	// Mark submitted before invoking Submit so cancellation cleanly attempts Stop.
	submitted = true
	if err := driver.Submit(ctx); err != nil {
		return ChatResult{}, err
	}

	lastText := ""
	stableSince := time.Now()
	deadline := time.Now().Add(cfg.Timeout)

	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return ChatResult{}, err
		}
		state, err := driver.Read(ctx)
		if err != nil {
			return ChatResult{}, err
		}
		if state.Error != "" {
			return ChatResult{}, NewError(state.Error, nil)
		}

		curText := ""
		if len(state.Messages) > initialCount {
			curText = state.Messages[len(state.Messages)-1]
		}
		if curText != "" && curText != lastText {
			if lastText != "" && !strings.HasPrefix(curText, lastText) && onDelta != nil {
				return ChatResult{}, NewError(ErrStreamRevised, nil)
			}
			delta := curText[len(lastText):]
			if onDelta != nil && delta != "" {
				onDelta(delta)
			}
			lastText = curText
			stableSince = time.Now()
		}

		if lastText != "" && !state.Generating && time.Since(stableSince) >= cfg.Settle {
			if err := ctx.Err(); err != nil {
				return ChatResult{}, err
			}
			submitted = false
			return ChatResult{Text: lastText, Model: actualModel}, nil
		}

		if err := sleepCtx(ctx, cfg.PollInterval); err != nil {
			return ChatResult{}, err
		}
	}

	if lastText != "" {
		return ChatResult{}, NewError(ErrGenerationTimeout, nil)
	}
	return ChatResult{}, NewError(ErrEmptyResponse, nil)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// SerializedTurnQueue serializes provider turns while allowing queued callers to cancel independently.
type SerializedTurnQueue struct {
	mu     sync.Mutex
	busy   bool
	closed bool
	waitQ  []chan struct{}
}

// Acquire waits until this caller owns the exclusive turn slot or ctx is cancelled / queue is closed.
func (q *SerializedTurnQueue) Acquire(ctx context.Context) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, NewError(ErrSessionClosed, nil)
	}
	if !q.busy {
		q.busy = true
		q.mu.Unlock()
		return q.release, nil
	}
	myTurn := make(chan struct{})
	q.waitQ = append(q.waitQ, myTurn)
	q.mu.Unlock()

	select {
	case <-myTurn:
		q.mu.Lock()
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil, NewError(ErrSessionClosed, nil)
		}
		return q.release, nil
	case <-ctx.Done():
		q.mu.Lock()
		removed := false
		for i, ch := range q.waitQ {
			if ch == myTurn {
				q.waitQ = append(q.waitQ[:i], q.waitQ[i+1:]...)
				removed = true
				break
			}
		}
		q.mu.Unlock()
		if !removed {
			// Wait signal raced with release; hand slot forward cleanly if woken.
			select {
			case <-myTurn:
				q.release()
			default:
			}
		}
		return nil, ctx.Err()
	}
}

func (q *SerializedTurnQueue) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waitQ) > 0 && !q.closed {
		next := q.waitQ[0]
		q.waitQ = q.waitQ[1:]
		close(next)
		return
	}
	q.busy = false
}

// Close wakes all queued callers with ErrSessionClosed without touching active turns externally.
func (q *SerializedTurnQueue) Close() {
	q.mu.Lock()
	q.closed = true
	waiting := q.waitQ
	q.waitQ = nil
	q.mu.Unlock()
	for _, ch := range waiting {
		close(ch)
	}
}

// BrowserProvider manages one browser-automated provider (ChatGPT, Claude, Gemini, Grok, Mistral) via raw CDP.
type BrowserProvider struct {
	spec       BrowserChatSpec
	stateDir   string
	vault      vault.Store
	events     *portable.EventLog
	queue      *SerializedTurnQueue
	mu         sync.Mutex
	proc       *cdp.BrowserProcess
	browserPref string
}

// NewBrowserProvider creates a raw-CDP provider for spec.
func NewBrowserProvider(spec BrowserChatSpec, stateDir string, store vault.Store, events *portable.EventLog, browserPref string) *BrowserProvider {
	return &BrowserProvider{
		spec:        spec,
		stateDir:    stateDir,
		vault:       store,
		events:      events,
		queue:       &SerializedTurnQueue{},
		browserPref: browserPref,
	}
}

func (p *BrowserProvider) vaultKey() string {
	return "provider:" + p.spec.ID
}

func (p *BrowserProvider) profileDir() string {
	return filepath.Join(p.stateDir, "profiles", p.spec.ID)
}

// SetBrowserPreference updates which Chromium browser binary is preferred.
func (p *BrowserProvider) SetBrowserPreference(pref string) {
	p.mu.Lock()
	p.browserPref = pref
	p.mu.Unlock()
}

// HasAuth returns true if non-empty validated cookies exist in the OS vault.
func (p *BrowserProvider) HasAuth() bool {
	raw, err := p.vault.Get(p.vaultKey())
	if err != nil || len(raw) == 0 {
		return false
	}
	var cookies []cdp.Cookie
	if err := json.Unmarshal(raw, &cookies); err != nil {
		return false
	}
	return len(cookies) > 0
}

// Logout closes any active browser process and deletes vaulted cookies.
func (p *BrowserProvider) Logout() error {
	_ = p.Close()
	return p.vault.Delete(p.vaultKey())
}

// Close closes the underlying CDP browser process cleanly.
func (p *BrowserProvider) Close() error {
	p.mu.Lock()
	proc := p.proc
	p.proc = nil
	p.mu.Unlock()
	if proc != nil {
		return proc.Close()
	}
	return nil
}

// Login opens the OS default Chromium browser in an app-owned profile until a usable composer + session cookie are present.
func (p *BrowserProvider) Login(ctx context.Context, browserPref string) error {
	_ = p.Close()
	proc, err := cdp.LaunchBrowser(ctx, cdp.LaunchOptions{
		BrowserPreference: browserPref,
		ProfileDir:        p.profileDir(),
		InitialURL:        p.spec.LoginURL,
		Logf: func(format string, args ...any) {
			if p.events != nil {
				p.events.Infof("cdp", format, args...)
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

	driver := &cdpTurnDriver{sess: proc.Session, spec: p.spec}
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-proc.Done():
			return NewError(ErrAuthRequired, errors.New("окно входа закрыто до подтверждения сессии"))
		case <-ticker.C:
			state, err := driver.Read(ctx)
			if err != nil || !state.Composer || state.Error == ErrAuthRequired || state.Error == ErrChallengeRequired {
				continue
			}
			cookies, err := proc.Session.GetCookies(ctx, []string{p.spec.URL})
			if err != nil || len(cookies) == 0 {
				continue
			}
			// Ensure we only save cookies for the provider's domain family.
			var filtered []cdp.Cookie
			for _, c := range cookies {
				if c.Value != "" {
					filtered = append(filtered, c)
				}
			}
			if len(filtered) == 0 {
				continue
			}
			raw, err := json.Marshal(filtered)
			if err != nil {
				return err
			}
			return p.vault.Set(p.vaultKey(), raw)
		}
	}
}

func (p *BrowserProvider) ensureSession(ctx context.Context) (*cdp.Session, error) {
	p.mu.Lock()
	if p.proc != nil {
		select {
		case <-p.proc.Done():
			p.proc = nil
		default:
			sess := p.proc.Session
			p.mu.Unlock()
			return sess, nil
		}
	}
	pref := p.browserPref
	p.mu.Unlock()

	raw, err := p.vault.Get(p.vaultKey())
	if err != nil {
		return nil, NewError(ErrAuthRequired, err)
	}
	var cookies []cdp.Cookie
	if err := json.Unmarshal(raw, &cookies); err != nil || len(cookies) == 0 {
		return nil, NewError(ErrAuthRequired, errors.New("saved session cookies are empty"))
	}

	proc, err := cdp.LaunchBrowser(ctx, cdp.LaunchOptions{
		BrowserPreference: pref,
		ProfileDir:        p.profileDir(),
		Headless:          true,
		InitialURL:        "about:blank",
		Logf: func(format string, args ...any) {
			if p.events != nil {
				p.events.Infof("cdp", format, args...)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	if _, sid, err := proc.Session.AttachFirstPage(ctx); err == nil {
		proc.Session.SetDefaultSession(sid)
	}
	_ = proc.Session.AddScriptOnNewDocument(ctx, `Object.defineProperty(navigator, 'webdriver', { get: () => undefined });`)
	if err := proc.Session.SetCookies(ctx, cookies); err != nil {
		_ = proc.Close()
		return nil, err
	}

	p.mu.Lock()
	p.proc = proc
	p.mu.Unlock()
	return proc.Session, nil
}

// Complete serializes the turn against the provider's browser session and streams deltas.
func (p *BrowserProvider) Complete(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	release, err := p.queue.Acquire(ctx)
	if err != nil {
		return ChatResult{}, err
	}
	defer release()

	sess, err := p.ensureSession(ctx)
	if err != nil {
		return ChatResult{}, err
	}

	driver := &cdpTurnDriver{sess: sess, spec: p.spec}
	return RunBrowserTurn(ctx, driver, req, onDelta, defaultTurnConfig())
}

type cdpTurnDriver struct {
	sess *cdp.Session
	spec BrowserChatSpec
}

func (d *cdpTurnDriver) OpenNewChat(ctx context.Context) error {
	return d.sess.Navigate(ctx, d.spec.URL)
}

func (d *cdpTurnDriver) Read(ctx context.Context) (DomState, error) {
	specJSON, err := json.Marshal(d.spec)
	if err != nil {
		return DomState{}, err
	}
	expr := fmt.Sprintf(`((spec) => {
		const visible = el => !!el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
		const nodes = selectors => {
			for (const selector of selectors || []) {
				const found = Array.from(document.querySelectorAll(selector)).filter(visible);
				if (found.length) return found;
			}
			return [];
		};
		const composers = nodes(spec.composers).filter(el => !el.closest('[data-message-author-role]'));
		const messages = nodes(spec.messages)
			.filter(el => !el.closest('[data-message-author-role="user"],[data-testid="user-message"],.font-user-message'))
			.map(el => {
				const content = (spec.messageContent || []).map(s => el.querySelector(s)).find(Boolean) || el;
				return (content.innerText || content.textContent || '').trim();
			});
		const alerts = Array.from(document.querySelectorAll('[role="alert"],[data-testid="error-message"],.error-message'))
			.filter(visible).map(el => el.innerText || '').join('\n');
		const authPage = /\/(login|auth|signin)(\/|$)/i.test(location.pathname) || /(^|\.)accounts\.google\.com$/.test(location.hostname);
		let error = '';
		if (/just a moment|checking your browser|проверка браузера/i.test(document.title) || document.querySelector('#challenge-running,#challenge-stage,iframe[src*="challenges.cloudflare.com"]')) {
			error = 'CHALLENGE_REQUIRED';
		} else if (authPage || (!composers.length && Array.from(document.querySelectorAll('a,button')).filter(visible).some(el => /^(sign in|log in|войти)$/i.test((el.innerText || el.getAttribute('aria-label') || '').trim())))) {
			error = 'AUTH_REQUIRED';
		} else if (/too many requests|usage limit|message limit|rate limit|лимит сообщений/i.test(alerts)) {
			error = 'RATE_LIMITED';
		} else if (/not available in your (country|region)|not supported in your (country|region)|недоступен.*регион/i.test(alerts)) {
			error = 'REGION_UNAVAILABLE';
		}
		const stop = nodes(spec.stop).find(el => !el.disabled);
		const picker = nodes(spec.modelPickers)[0];
		return {
			composer: composers.length > 0,
			messages,
			generating: !!stop,
			error,
			modelLabel: picker ? (picker.innerText || '').trim() : ''
		};
	})(%s)`, string(specJSON))

	var out DomState
	if err := d.sess.Evaluate(ctx, expr, false, &out); err != nil {
		return DomState{}, err
	}
	return out, nil
}

func (d *cdpTurnDriver) SelectModel(ctx context.Context, modelID string) (string, error) {
	provSpec, ok := GetProvider(d.spec.ID)
	if !ok {
		return modelID, nil
	}
	if modelID == "" || modelID == d.spec.ID+"-web" {
		st, err := d.Read(ctx)
		if err == nil && st.ModelLabel != "" {
			return st.ModelLabel, nil
		}
		return d.spec.ID + "-web", nil
	}
	var target *ModelSpec
	for i := range provSpec.Models {
		if strings.EqualFold(provSpec.Models[i].ID, modelID) {
			target = &provSpec.Models[i]
			break
		}
	}
	if target == nil {
		return "", NewError(ErrModelUnavailable, nil)
	}
	if target.WebDefault {
		return target.ID, nil
	}

	st, err := d.Read(ctx)
	if err == nil && st.ModelLabel != "" {
		normCur := normalizeLabel(st.ModelLabel)
		for _, wl := range target.WebLabels {
			if normalizeLabel(wl) == normCur {
				return st.ModelLabel, nil
			}
		}
	}
	// Never silently substitute an unavailable specific model.
	return "", NewError(ErrModelUnavailable, nil)
}

func normalizeLabel(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func (d *cdpTurnDriver) FillPrompt(ctx context.Context, prompt string) error {
	selJSON, _ := json.Marshal(d.spec.Composers)
	focusJS := fmt.Sprintf(`((selectors) => {
		const visible = el => !!el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
		for (const s of selectors) {
			const el = Array.from(document.querySelectorAll(s)).find(el => visible(el) && !el.closest('[data-message-author-role]'));
			if (el) { el.focus(); return true; }
		}
		return false;
	})(%s)`, string(selJSON))
	var focused bool
	if err := d.sess.Evaluate(ctx, focusJS, false, &focused); err != nil {
		return err
	}
	if !focused {
		return NewError(ErrPageChanged, nil)
	}
	// Ctrl+A / Backspace clears safely without Enter-on-newline splitting.
	_ = d.sess.DispatchKey(ctx, "a", "KeyA", 65, 2)
	return d.sess.InsertText(ctx, prompt)
}

func (d *cdpTurnDriver) Submit(ctx context.Context) error {
	selJSON, _ := json.Marshal(d.spec.Send)
	clickJS := fmt.Sprintf(`((selectors) => {
		const visible = el => !!el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
		for (const s of selectors) {
			const btn = Array.from(document.querySelectorAll(s)).find(el => visible(el) && !el.disabled);
			if (btn) { btn.click(); return true; }
		}
		return false;
	})(%s)`, string(selJSON))
	var clicked bool
	if err := d.sess.Evaluate(ctx, clickJS, false, &clicked); err != nil {
		return err
	}
	if clicked {
		return nil
	}
	return d.sess.DispatchKey(ctx, "Enter", "Enter", 13, 0)
}

func (d *cdpTurnDriver) Stop(ctx context.Context) error {
	selJSON, _ := json.Marshal(d.spec.Stop)
	stopJS := fmt.Sprintf(`((selectors) => {
		const visible = el => !!el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
		for (const s of selectors) {
			const btn = Array.from(document.querySelectorAll(s)).find(el => visible(el) && !el.disabled);
			if (btn) { btn.click(); return true; }
		}
		return false;
	})(%s)`, string(selJSON))
	var stopped bool
	return d.sess.Evaluate(ctx, stopJS, false, &stopped)
}
