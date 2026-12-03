package portable

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"webaifree.local/v2/internal/security"
	"webaifree.local/v2/internal/vault"
)

// RecoveryOptions controls non-destructive standalone recovery actions.
type RecoveryOptions struct {
	ResetSettings bool
	CleanLocks    bool
	ClearProfiles bool
	ClearVault    bool
}

// RecoveryReport summarizes completed recovery actions and any non-fatal errors.
type RecoveryReport struct {
	Completed []string `json:"completed"`
	Errors    []string `json:"errors"`
}

// Success reports true when all recovery steps finished without error.
func (r RecoveryReport) Success() bool {
	return len(r.Errors) == 0
}

// StandaloneRecovery repairs damaged configuration and cleans app-owned locks offline.
func StandaloneRecovery(stateDir string, opts RecoveryOptions) RecoveryReport {
	report := RecoveryReport{
		Completed: []string{},
		Errors:    []string{},
	}
	if stateDir == "" {
		report.Errors = append(report.Errors, "state directory is empty")
		return report
	}

	settingsPath := SettingsPath(stateDir)
	_, loadErr := LoadSettings(stateDir)
	if errors.Is(loadErr, ErrCorruptConfig) {
		backupPath := fmt.Sprintf("%s.corrupt.%d", settingsPath, time.Now().Unix())
		if data, readErr := os.ReadFile(settingsPath); readErr == nil {
			if err := WriteFileAtomic(backupPath, data, 0600); err != nil {
				report.Errors = append(report.Errors, security.Redact(err.Error()))
			} else {
				report.Completed = append(report.Completed, "Corrupt settings preserved at "+filepath.Base(backupPath))
			}
		}
		if err := SaveSettings(stateDir, DefaultSettings()); err != nil {
			report.Errors = append(report.Errors, security.Redact(err.Error()))
		} else {
			report.Completed = append(report.Completed, "Settings restored to safe defaults")
		}
	} else if opts.ResetSettings {
		if err := SaveSettings(stateDir, DefaultSettings()); err != nil {
			report.Errors = append(report.Errors, security.Redact(err.Error()))
		} else {
			report.Completed = append(report.Completed, "Settings reset to safe defaults")
		}
	}

	profilesRoot := filepath.Join(stateDir, "profiles")
	if opts.CleanLocks {
		cleaned := 0
		if entries, err := os.ReadDir(profilesRoot); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				profDir := filepath.Join(profilesRoot, ent.Name())
				for _, lockName := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket", "lockfile"} {
					lp := filepath.Join(profDir, lockName)
					if _, err := os.Lstat(lp); err == nil {
						if rmErr := os.Remove(lp); rmErr == nil {
							cleaned++
						}
					}
				}
			}
		}
		report.Completed = append(report.Completed, fmt.Sprintf("Cleaned %d stale browser profile lock files", cleaned))
	}

	if opts.ClearProfiles {
		absProfiles, err := filepath.Abs(profilesRoot)
		absState, err2 := filepath.Abs(stateDir)
		if err == nil && err2 == nil && strings.HasPrefix(strings.ToLower(absProfiles), strings.ToLower(absState+string(filepath.Separator))) {
			if rmErr := os.RemoveAll(absProfiles); rmErr != nil {
				report.Errors = append(report.Errors, security.Redact(rmErr.Error()))
			} else {
				report.Completed = append(report.Completed, "Cleared app-owned browser profiles")
			}
		}
	}

	if opts.ClearVault {
		if store, err := vault.OpenStore(stateDir); err != nil {
			report.Errors = append(report.Errors, security.Redact(err.Error()))
		} else if keys, kErr := store.Keys(); kErr == nil {
			for _, k := range keys {
				if delErr := store.Delete(k); delErr != nil {
					report.Errors = append(report.Errors, security.Redact(delErr.Error()))
				}
			}
			report.Completed = append(report.Completed, fmt.Sprintf("Cleared %d vault entries", len(keys)))
		}
	}

	return report
}
