package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/buildinfo"
	"webaifree.local/v2/internal/cdp"
	"webaifree.local/v2/internal/netproxy"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/providers"
	"webaifree.local/v2/internal/security"
	"webaifree.local/v2/internal/vault"
)

const apiKeyVaultSlot = "api:master_key"

// Completer abstracts provider completion for testability and decoupling.
type Completer interface {
	Complete(ctx context.Context, req providers.ChatRequest, onDelta func(string)) (providers.ChatResult, error)
}

// ControllerSnapshot holds all state needed by both the Go native desktop UI and the Windows C# FluentUI.
type ControllerSnapshot struct {
	Version        string                     `json:"version"`
	StateDir       string                     `json:"stateDir"`
	Settings       portable.Settings          `json:"settings"`
	LoadError      string                     `json:"loadError,omitempty"`
	APIRunning     bool                       `json:"apiRunning"`
	APIURL         string                     `json:"apiUrl"`
	APIKey         string                     `json:"apiKey"`
	DefaultBrowser string                     `json:"defaultBrowser"`
	Browsers       []cdp.BrowserCandidate     `json:"browsers"`
	Providers      []providers.ProviderStatus `json:"providers"`
	Events         []portable.EventEntry      `json:"events"`
}

// DoctorReport describes a non-destructive diagnostic check output (--doctor).
type DoctorReport struct {
	Product        string                     `json:"product"`
	Version        string                     `json:"version"`
	StateDir       string                     `json:"stateDir"`
	ZeroNodeJS     bool                       `json:"zeroNodeJs"`
	ZeroPlaywright bool                       `json:"zeroPlaywright"`
	ConfigOK       bool                       `json:"configOk"`
	ConfigError    string                     `json:"configError,omitempty"`
	VaultOK        bool                       `json:"vaultOk"`
	VaultError     string                     `json:"vaultError,omitempty"`
	DefaultBrowser string                     `json:"defaultBrowser"`
	Browsers       []cdp.BrowserCandidate     `json:"browsers"`
	APIRunning     bool                       `json:"apiRunning"`
	APIURL         string                     `json:"apiUrl"`
	SystemProxy    string                     `json:"systemProxy,omitempty"`
	Providers      []providers.ProviderStatus `json:"providers"`
}

// Controller coordinates settings, OS vault, provider manager, diagnostics, and local API server.
type Controller struct {
	stateDir  string
	vault     vault.Store
	events    *portable.EventLog
	providers *providers.Manager

	mu        sync.Mutex
	settings  portable.Settings
	loadError string
	apiServer *APIServer
	onChange  func()
}

// NewController initializes the full v2 core controller for stateDir.
func NewController(stateDir string, store vault.Store) (*Controller, error) {
	if stateDir == "" {
		stateDir = portable.DefaultStateDir()
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	if store == nil {
		var err error
		store, err = vault.OpenStore(stateDir)
		if err != nil {
			return nil, err
		}
	}
	events := portable.NewEventLog()
	settings, err := portable.LoadSettings(stateDir)
	loadErr := ""
	if err != nil {
		loadErr = security.Redact(err.Error())
		settings = portable.DefaultSettings()
		events.Warnf("config", "Ошибка загрузки конфигурации: %s (файл сохранён без перезаписи)", loadErr)
	}

	mgr := providers.NewManager(stateDir, store, events, settings.BrowserPreference)
	c := &Controller{
		stateDir:  stateDir,
		vault:     store,
		events:    events,
		providers: mgr,
		settings:  settings,
		loadError: loadErr,
	}
	if _, err := c.EnsureAPIKey(); err != nil {
		events.Warnf("vault", "Не удалось инициализировать API-ключ: %v", err)
	}
	return c, nil
}

// SetChangeCallback registers a notification hook called when settings or status change.
func (c *Controller) SetChangeCallback(fn func()) {
	c.mu.Lock()
	c.onChange = fn
	c.mu.Unlock()
}

func (c *Controller) notifyChange() {
	c.mu.Lock()
	fn := c.onChange
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// StateDir returns the active state directory.
func (c *Controller) StateDir() string {
	return c.stateDir
}

// Events returns the event log ring buffer.
func (c *Controller) Events() *portable.EventLog {
	return c.events
}

// Providers returns the 7-provider manager.
func (c *Controller) Providers() *providers.Manager {
	return c.providers
}

// EnsureAPIKey reads or creates a persistent API key in the OS vault.
func (c *Controller) EnsureAPIKey() (string, error) {
	raw, err := c.vault.Get(apiKeyVaultSlot)
	if err == nil && strings.TrimSpace(string(raw)) != "" {
		return strings.TrimSpace(string(raw)), nil
	}
	key, err := security.GenerateAPIKey()
	if err != nil {
		return "", err
	}
	if err := c.vault.Set(apiKeyVaultSlot, []byte(key)); err != nil {
		return "", err
	}
	return key, nil
}

// RegenerateAPIKey replaces the vaulted API key and updates a running API server.
func (c *Controller) RegenerateAPIKey() (string, error) {
	key, err := security.GenerateAPIKey()
	if err != nil {
		return "", err
	}
	if err := c.vault.Set(apiKeyVaultSlot, []byte(key)); err != nil {
		return "", err
	}
	c.mu.Lock()
	srv := c.apiServer
	c.mu.Unlock()
	if srv != nil {
		srv.SetAPIKey(key)
	}
	c.events.Infof("api", "API-ключ перегенерирован и сохранён в хранилище ОС")
	c.notifyChange()
	return key, nil
}

func (c *Controller) currentAPIKey() string {
	raw, err := c.vault.Get(apiKeyVaultSlot)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// StartAPI starts the OpenAI/Anthropic/Responses API listener according to current settings.
func (c *Controller) StartAPI() error {
	c.mu.Lock()
	if c.loadError != "" {
		errMsg := c.loadError
		c.mu.Unlock()
		return fmt.Errorf("конфигурация повреждена (%s); выполните восстановление", errMsg)
	}
	if c.apiServer != nil {
		c.mu.Unlock()
		return nil
	}
	s := c.settings
	c.mu.Unlock()

	key := c.currentAPIKey()
	if s.BindAllInterfaces && key == "" {
		var err error
		key, err = c.EnsureAPIKey()
		if err != nil || key == "" {
			return errors.New("нельзя открыть API на 0.0.0.0 без API-ключа в хранилище ОС")
		}
	}

	host := "127.0.0.1"
	if s.BindAllInterfaces {
		host = "0.0.0.0"
	}
	addr := fmt.Sprintf("%s:%d", host, s.APIPort)
	srv, err := StartAPIServer(addr, key, s.BindAllInterfaces, c.providers, c.events)
	if err != nil {
		return err
	}

	c.mu.Lock()
	c.apiServer = srv
	c.mu.Unlock()
	c.events.Infof("api", "API-сервер запущен на http://%s/v1", srv.Addr())
	c.notifyChange()
	return nil
}

// StopAPI gracefully stops the API server.
func (c *Controller) StopAPI() error {
	c.mu.Lock()
	srv := c.apiServer
	c.apiServer = nil
	c.mu.Unlock()
	if srv == nil {
		return nil
	}
	err := srv.Close()
	c.events.Infof("api", "API-сервер остановлен")
	c.notifyChange()
	return err
}

// UpdateSettings validates and saves settings, restarting the API server if running.
func (c *Controller) UpdateSettings(next portable.Settings) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if next.BindAllInterfaces && c.currentAPIKey() == "" {
		if _, err := c.EnsureAPIKey(); err != nil {
			return errors.New("для режима LAN необходим сохранённый API-ключ")
		}
	}
	if err := portable.SaveSettings(c.stateDir, next); err != nil {
		return err
	}
	c.mu.Lock()
	wasRunning := c.apiServer != nil
	c.settings = next
	c.loadError = ""
	c.mu.Unlock()

	c.providers.SetBrowserPreference(next.BrowserPreference)
	c.events.Infof("config", "Настройки сохранены (порт=%d, LAN=%v, браузер=%s)", next.APIPort, next.BindAllInterfaces, next.BrowserPreference)
	if wasRunning {
		_ = c.StopAPI()
		if next.APIEnabled {
			return c.StartAPI()
		}
	} else {
		c.notifyChange()
	}
	return nil
}

// LoginProvider runs interactive browser login for providerID.
func (c *Controller) LoginProvider(ctx context.Context, providerID string) error {
	defer c.notifyChange()
	return c.providers.Login(ctx, providerID)
}

// VerifyProvider checks real generation for providerID.
func (c *Controller) VerifyProvider(ctx context.Context, providerID string) (providers.ChatResult, error) {
	defer c.notifyChange()
	return c.providers.VerifyGeneration(ctx, providerID)
}

// LogoutProvider clears credentials and stops provider browser processes.
func (c *Controller) LogoutProvider(providerID string) error {
	defer c.notifyChange()
	return c.providers.Logout(providerID)
}

// RunRecovery executes standalone recovery and refreshes loaded settings.
func (c *Controller) RunRecovery(opts portable.RecoveryOptions) portable.RecoveryReport {
	report := portable.StandaloneRecovery(c.stateDir, opts)
	if loaded, err := portable.LoadSettings(c.stateDir); err == nil {
		c.mu.Lock()
		c.settings = loaded
		c.loadError = ""
		c.mu.Unlock()
		c.providers.SetBrowserPreference(loaded.BrowserPreference)
	}
	c.events.Infof("recovery", "Восстановление выполнено: %d шагов", len(report.Completed))
	c.notifyChange()
	return report
}

// Snapshot collects complete UI state safely.
func (c *Controller) Snapshot() ControllerSnapshot {
	c.mu.Lock()
	s := c.settings
	loadErr := c.loadError
	srv := c.apiServer
	c.mu.Unlock()

	apiRunning := srv != nil
	apiURL := fmt.Sprintf("http://127.0.0.1:%d/v1", s.APIPort)
	if srv != nil {
		host := srv.Addr()
		if strings.HasPrefix(host, "0.0.0.0:") {
			host = "127.0.0.1:" + strings.TrimPrefix(host, "0.0.0.0:")
		}
		apiURL = "http://" + host + "/v1"
	}

	return ControllerSnapshot{
		Version:        buildinfo.Version,
		StateDir:       security.Redact(c.stateDir),
		Settings:       s,
		LoadError:      loadErr,
		APIRunning:     apiRunning,
		APIURL:         apiURL,
		APIKey:         c.currentAPIKey(),
		DefaultBrowser: cdp.DetectDefaultBrowserID(),
		Browsers:       cdp.DiscoverBrowsers(),
		Providers:      c.providers.StatusSnapshot(),
		Events:         c.events.List(),
	}
}

// Doctor builds a deterministic diagnostic snapshot (--doctor).
func (c *Controller) Doctor() DoctorReport {
	snap := c.Snapshot()
	vaultOK := true
	vaultErr := ""
	if _, err := c.vault.Keys(); err != nil {
		vaultOK = false
		vaultErr = security.Redact(err.Error())
	}
	return DoctorReport{
		Product:        buildinfo.ProductName,
		Version:        buildinfo.Version,
		StateDir:       security.Redact(c.stateDir),
		ZeroNodeJS:     true,
		ZeroPlaywright: true,
		ConfigOK:       snap.LoadError == "",
		ConfigError:    snap.LoadError,
		VaultOK:        vaultOK,
		VaultError:     vaultErr,
		DefaultBrowser: snap.DefaultBrowser,
		Browsers:       snap.Browsers,
		APIRunning:     snap.APIRunning,
		APIURL:         snap.APIURL,
		SystemProxy:    netproxy.ReadSystemProxy().Describe(),
		Providers:      snap.Providers,
	}
}

// Close shuts down the API server and all provider browser sessions.
func (c *Controller) Close() {
	_ = c.StopAPI()
	c.providers.CloseAll()
}

// FormatDoctorJSON renders DoctorReport as indented JSON.
func (c *Controller) FormatDoctorJSON() string {
	data, _ := json.MarshalIndent(c.Doctor(), "", "  ")
	return string(data)
}

// ProfilesDir returns the app-owned isolated profiles folder path.
func (c *Controller) ProfilesDir() string {
	return filepath.Join(c.stateDir, "profiles")
}

// WaitReady blocks briefly until Shutdown completes cleanly.
func (c *Controller) WaitAndClose(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		c.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}
