package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/security"
	"webaifree.local/v2/internal/vault"
)

// ProviderStatus reports honest session and verification state for UI & --doctor.
type ProviderStatus struct {
	ID            string        `json:"id"`
	Label         string        `json:"label"`
	Host          string        `json:"host"`
	DefaultModel  string        `json:"defaultModel"`
	Status        SessionStatus `json:"status"`
	StatusLabel   string        `json:"statusLabel"`
	SessionSaved  bool          `json:"sessionSaved"`
	Verified      bool          `json:"verified"`
	LastCheckedAt string        `json:"lastCheckedAt,omitempty"`
	LastError     string        `json:"lastError,omitempty"`
}

type providerMeta struct {
	Verified      bool   `json:"verified"`
	LastCheckedAt string `json:"lastCheckedAt,omitempty"`
	LastError     string `json:"lastError,omitempty"`
}

// Manager coordinates all 7 AI providers, vault session metadata, and honest verification.
type Manager struct {
	stateDir    string
	vault       vault.Store
	events      *portable.EventLog
	browserPref string

	deepseek *DeepSeekProvider
	qwen     *QwenProvider
	browsers map[string]*BrowserProvider

	metaMu sync.Mutex
	meta   map[string]providerMeta
}

// NewManager initializes all 7 providers using stateDir and OS vault.
func NewManager(stateDir string, store vault.Store, events *portable.EventLog, browserPref string) *Manager {
	m := &Manager{
		stateDir:    stateDir,
		vault:       store,
		events:      events,
		browserPref: browserPref,
		deepseek:    NewDeepSeekProvider(stateDir, store, events),
		qwen:        NewQwenProvider(stateDir, store, events, browserPref),
		browsers:    make(map[string]*BrowserProvider, len(BrowserSpecs)),
		meta:        make(map[string]providerMeta),
	}
	for id, spec := range BrowserSpecs {
		m.browsers[id] = NewBrowserProvider(spec, stateDir, store, events, browserPref)
	}
	m.loadMeta()
	return m
}

func (m *Manager) metaPath() string {
	return filepath.Join(m.stateDir, "provider-status.json")
}

func (m *Manager) loadMeta() {
	raw, err := os.ReadFile(m.metaPath())
	if err != nil {
		return
	}
	var parsed map[string]providerMeta
	if err := json.Unmarshal(raw, &parsed); err == nil && parsed != nil {
		m.meta = parsed
	}
}

func (m *Manager) saveMetaLocked() {
	raw, err := json.MarshalIndent(m.meta, "", "  ")
	if err != nil {
		return
	}
	_ = portable.WriteFileAtomic(m.metaPath(), append(raw, '\n'), 0600)
}

func (m *Manager) SetBrowserPreference(pref string) {
	m.metaMu.Lock()
	m.browserPref = pref
	m.metaMu.Unlock()
	m.qwen.SetBrowserPreference(pref)
	for _, b := range m.browsers {
		b.SetBrowserPreference(pref)
	}
}

// HasAuth reports whether credentials exist in the vault for providerID.
func (m *Manager) HasAuth(providerID string) bool {
	switch providerID {
	case "deepseek":
		return m.deepseek.HasAuth()
	case "qwen":
		return m.qwen.HasAuth()
	default:
		if b, ok := m.browsers[providerID]; ok {
			return b.HasAuth()
		}
		return false
	}
}

// StatusSnapshot returns honest status across all 7 providers (saved != verified).
func (m *Manager) StatusSnapshot() []ProviderStatus {
	m.metaMu.Lock()
	metaCopy := make(map[string]providerMeta, len(m.meta))
	for k, v := range m.meta {
		metaCopy[k] = v
	}
	m.metaMu.Unlock()

	out := make([]ProviderStatus, 0, len(Catalog))
	for _, spec := range Catalog {
		saved := m.HasAuth(spec.ID)
		meta := metaCopy[spec.ID]
		status := StatusNone
		if !saved {
			status = StatusNone
		} else if meta.LastError != "" && !meta.Verified {
			status = StatusError
		} else if meta.Verified {
			status = StatusVerified
		} else {
			status = StatusSaved
		}
		out = append(out, ProviderStatus{
			ID:            spec.ID,
			Label:         spec.Label,
			Host:          spec.Host,
			DefaultModel:  spec.DefaultModel,
			Status:        status,
			StatusLabel:   StatusLabel(status),
			SessionSaved:  saved,
			Verified:      saved && meta.Verified,
			LastCheckedAt: meta.LastCheckedAt,
			LastError:     meta.LastError,
		})
	}
	return out
}

// Login runs interactive browser login via the user's preferred system Chromium in an app-owned profile.
func (m *Manager) Login(ctx context.Context, providerID string) error {
	m.metaMu.Lock()
	pref := m.browserPref
	m.metaMu.Unlock()

	if m.events != nil {
		m.events.Infof("providers", "%s: запуск браузера для входа…", providerID)
	}

	var err error
	switch providerID {
	case "deepseek":
		err = m.deepseek.Login(ctx, filepath.Join(m.stateDir, "profiles", "deepseek"), pref)
	case "qwen":
		err = m.qwen.Login(ctx, pref, false)
	default:
		b, ok := m.browsers[providerID]
		if !ok {
			return fmt.Errorf("unknown provider: %s", providerID)
		}
		err = b.Login(ctx, pref)
	}

	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	if err != nil {
		if m.events != nil {
			m.events.Errorf("providers", "%s: ошибка входа: %v", providerID, err)
		}
		m.meta[providerID] = providerMeta{
			Verified:      false,
			LastCheckedAt: time.Now().UTC().Format(time.RFC3339),
			LastError:     security.Redact(err.Error()),
		}
		m.saveMetaLocked()
		return err
	}
	// Login proves only that a session was saved — never mark generation verified yet!
	m.meta[providerID] = providerMeta{
		Verified:      false,
		LastCheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	m.saveMetaLocked()
	if m.events != nil {
		m.events.Infof("providers", "%s: сессия сохранена (генерация ещё не проверена)", providerID)
	}
	return nil
}

// VerifyGeneration performs an explicit test prompt to prove real generation works.
func (m *Manager) VerifyGeneration(ctx context.Context, providerID string) (ChatResult, error) {
	spec, ok := GetProvider(providerID)
	if !ok {
		return ChatResult{}, fmt.Errorf("unknown provider: %s", providerID)
	}
	if m.events != nil {
		m.events.Infof("providers", "%s: проверка генерации…", providerID)
	}
	res, err := m.Complete(ctx, ChatRequest{
		Provider: providerID,
		Model:    spec.DefaultModel,
		Prompt:   "Reply with OK",
	}, nil)

	m.metaMu.Lock()
	defer m.metaMu.Unlock()
	now := time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		if m.events != nil {
			m.events.Errorf("providers", "%s: ошибка проверки генерации: %v", providerID, err)
		}
		m.meta[providerID] = providerMeta{
			Verified:      false,
			LastCheckedAt: now,
			LastError:     security.Redact(err.Error()),
		}
		m.saveMetaLocked()
		return ChatResult{}, err
	}
	m.meta[providerID] = providerMeta{
		Verified:      true,
		LastCheckedAt: now,
	}
	m.saveMetaLocked()
	if m.events != nil {
		m.events.Infof("providers", "%s: генерация подтверждена", providerID)
	}
	return res, nil
}

// Logout clears vaulted session credentials and closes any running browser instance for providerID.
func (m *Manager) Logout(providerID string) error {
	var err error
	switch providerID {
	case "deepseek":
		err = m.deepseek.Logout()
	case "qwen":
		err = m.qwen.Logout()
	default:
		if b, ok := m.browsers[providerID]; ok {
			err = b.Logout()
		} else {
			return fmt.Errorf("unknown provider: %s", providerID)
		}
	}
	m.metaMu.Lock()
	delete(m.meta, providerID)
	m.saveMetaLocked()
	m.metaMu.Unlock()
	return err
}

// Complete routes a chat completion cleanly to the resolved provider without silent cross-provider fallback.
func (m *Manager) Complete(ctx context.Context, req ChatRequest, onDelta func(string)) (ChatResult, error) {
	provID := strings.ToLower(strings.TrimSpace(req.Provider))
	if provID == "" && req.Model != "" {
		if p, _, ok := FindProviderModel(req.Model); ok {
			provID = p.ID
		}
	}
	if provID == "" {
		provID = "deepseek"
	}
	req.Provider = provID

	switch provID {
	case "deepseek":
		return m.deepseek.Complete(ctx, req, onDelta)
	case "qwen":
		return m.qwen.Complete(ctx, req, onDelta)
	default:
		b, ok := m.browsers[provID]
		if !ok {
			return ChatResult{}, NewError(ErrModelUnavailable, fmt.Errorf("unknown provider %q", provID))
		}
		return b.Complete(ctx, req, onDelta)
	}
}

// CloseAll shuts down all provider runtimes and isolated browser processes cleanly.
func (m *Manager) CloseAll() {
	if m.deepseek != nil {
		_ = m.deepseek.Close()
	}
	if m.qwen != nil {
		_ = m.qwen.Close()
	}
	for _, b := range m.browsers {
		_ = b.Close()
	}
}
