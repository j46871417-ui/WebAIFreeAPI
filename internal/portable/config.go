package portable

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrCorruptConfig indicates settings.json failed parsing or validation and was preserved intact.
var ErrCorruptConfig = errors.New("settings file is corrupted and preserved for recovery")

// Settings holds persisted application configuration (zero secrets).
type Settings struct {
	APIPort           int    `json:"apiPort"`
	APIEnabled        bool   `json:"apiEnabled"`
	BindAllInterfaces bool   `json:"bindAllInterfaces"`
	DefaultProvider   string `json:"defaultProvider"`
	DefaultModel      string `json:"defaultModel"`
	BrowserPreference string `json:"browserPreference"`
	Theme             string `json:"theme"`
	Autostart         bool   `json:"autostart"`
}

// DefaultSettings returns safe initial settings.
func DefaultSettings() Settings {
	return Settings{
		APIPort:           4317,
		APIEnabled:        true,
		BindAllInterfaces: false,
		DefaultProvider:   "deepseek",
		DefaultModel:      "deepseek-v4-flash",
		BrowserPreference: "auto",
		Theme:             "system",
		Autostart:         false,
	}
}

// SettingsPath returns the canonical path to settings.json inside stateDir.
func SettingsPath(stateDir string) string {
	return filepath.Join(stateDir, "settings.json")
}

// Validate checks settings constraints and normalizes case.
func (s *Settings) Validate() error {
	if s.APIPort < 1024 || s.APIPort > 65535 {
		return fmt.Errorf("apiPort must be between 1024 and 65535, got %d", s.APIPort)
	}
	s.DefaultProvider = strings.ToLower(strings.TrimSpace(s.DefaultProvider))
	switch s.DefaultProvider {
	case "deepseek", "qwen", "chatgpt", "claude", "gemini", "grok", "mistral":
	default:
		return fmt.Errorf("unsupported defaultProvider: %q", s.DefaultProvider)
	}
	s.DefaultModel = strings.TrimSpace(s.DefaultModel)
	if s.DefaultModel == "" {
		return errors.New("defaultModel must not be empty")
	}
	s.BrowserPreference = strings.ToLower(strings.TrimSpace(s.BrowserPreference))
	if s.BrowserPreference == "" {
		s.BrowserPreference = "auto"
	}
	switch s.BrowserPreference {
	case "auto", "brave", "chrome", "edge", "chromium":
	default:
		return fmt.Errorf("unsupported browserPreference: %q", s.BrowserPreference)
	}
	s.Theme = strings.ToLower(strings.TrimSpace(s.Theme))
	if s.Theme == "" {
		s.Theme = "system"
	}
	switch s.Theme {
	case "system", "light", "dark":
	default:
		return fmt.Errorf("unsupported theme: %q", s.Theme)
	}
	return nil
}

// LoadSettings reads settings.json without overwriting corrupt data.
func LoadSettings(stateDir string) (Settings, error) {
	path := SettingsPath(stateDir)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("%w: %v", ErrCorruptConfig, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return Settings{}, fmt.Errorf("%w: empty file", ErrCorruptConfig)
	}
	s := DefaultSettings()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Settings{}, fmt.Errorf("%w: %v", ErrCorruptConfig, err)
	}
	if err := s.Validate(); err != nil {
		return Settings{}, fmt.Errorf("%w: %v", ErrCorruptConfig, err)
	}
	return s, nil
}

// SaveSettings validates and atomically writes settings.json.
func SaveSettings(stateDir string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteFileAtomic(SettingsPath(stateDir), data, 0600)
}
