package portable

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsLoadSaveAndCorruptPreservation(t *testing.T) {
	dir := t.TempDir()
	def, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings missing: %v", err)
	}
	if def.APIPort != 4317 || def.BindAllInterfaces || def.DefaultProvider != "deepseek" {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	def.APIPort = 5432
	def.Theme = "dark"
	def.BrowserPreference = "brave"
	if err := SaveSettings(dir, def); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	loaded, err := LoadSettings(dir)
	if err != nil {
		t.Fatalf("LoadSettings saved: %v", err)
	}
	if loaded.APIPort != 5432 || loaded.Theme != "dark" || loaded.BrowserPreference != "brave" {
		t.Fatalf("loaded mismatch: %+v", loaded)
	}

	corruptRaw := []byte("{broken json")
	if err := os.WriteFile(SettingsPath(dir), corruptRaw, 0600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := LoadSettings(dir); !errors.Is(err, ErrCorruptConfig) {
		t.Fatalf("expected ErrCorruptConfig, got %v", err)
	}
	afterRaw, _ := os.ReadFile(SettingsPath(dir))
	if string(afterRaw) != string(corruptRaw) {
		t.Fatalf("corrupt config was modified during LoadSettings")
	}
}

func TestInstanceLockSingleOwner(t *testing.T) {
	dir := t.TempDir()
	inst, err := AcquireInstance(dir)
	if err != nil {
		t.Fatalf("AcquireInstance first: %v", err)
	}
	if _, err := AcquireInstance(dir); err == nil {
		inst.Close()
		t.Fatalf("expected second AcquireInstance to fail")
	}
	if err := inst.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	inst2, err := AcquireInstance(dir)
	if err != nil {
		t.Fatalf("AcquireInstance after Close: %v", err)
	}
	inst2.Close()
}

func TestStandaloneRecoveryPreservesCorruptAndCleansLocks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(SettingsPath(dir), []byte("{bad"), 0600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	prof := filepath.Join(dir, "profiles", "chatgpt")
	if err := os.MkdirAll(prof, 0700); err != nil {
		t.Fatalf("mkdir profile: %v", err)
	}
	lockPath := filepath.Join(prof, "SingletonLock")
	if err := os.WriteFile(lockPath, []byte("x"), 0600); err != nil {
		t.Fatalf("write lock: %v", err)
	}

	report := StandaloneRecovery(dir, RecoveryOptions{CleanLocks: true})
	if !report.Success() {
		t.Fatalf("recovery errors: %v", report.Errors)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected SingletonLock removed")
	}
	loaded, err := LoadSettings(dir)
	if err != nil || loaded.APIPort != 4317 {
		t.Fatalf("expected restored settings, got %+v err=%v", loaded, err)
	}

	entries, _ := os.ReadDir(dir)
	foundBackup := false
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "settings.json.corrupt.") {
			foundBackup = true
		}
	}
	if !foundBackup {
		t.Fatalf("expected backup of corrupt settings.json")
	}
}

func TestUpdaterSecurityChecks(t *testing.T) {
	for _, okURL := range []string{
		"https://api.github.com/repos/j46871417-ui/WebAIFreeAPI/releases",
		"https://github.com/j46871417-ui/WebAIFreeAPI/releases/download/v2.0.0/WebAIFreeAPI.zip",
		"https://objects.githubusercontent.com/some/blob",
	} {
		if _, err := AllowedReleaseURL(okURL); err != nil {
			t.Fatalf("expected allowed URL %q, got %v", okURL, err)
		}
	}
	for _, badURL := range []string{
		"http://github.com/a/b",
		"https://evil.com/WebAIFreeAPI.exe",
		"https://api.github.com:8443/repos",
		"https://user:pass@github.com/a/b",
	} {
		if _, err := AllowedReleaseURL(badURL); err == nil {
			t.Fatalf("expected rejected URL %q", badURL)
		}
	}

	tmp := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(tmp, []byte("hello-v2"), 0600); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	// sha256("hello-v2")
	if err := VerifyDownloadSHA256(tmp, ""); err == nil {
		t.Fatalf("expected error on empty sha256")
	}
	if err := VerifyDownloadSHA256(tmp, strings.Repeat("0", 64)); err == nil {
		t.Fatalf("expected error on mismatched sha256")
	}

	jsonPayload := []byte(`[
	  {
	    "tag_name": "v2.1.0",
	    "html_url": "https://github.com/j46871417-ui/WebAIFreeAPI/releases/tag/v2.1.0",
	    "draft": false,
	    "prerelease": false,
	    "assets": [
	      {
	        "name": "WebAIFreeAPI-v2.1.0-windows.zip",
	        "browser_download_url": "https://github.com/j46871417-ui/WebAIFreeAPI/releases/download/v2.1.0/WebAIFreeAPI-v2.1.0-windows.zip",
	        "size": 1024,
	        "digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	        "state": "uploaded"
	      }
	    ]
	  }
	]`)
	rel, err := SelectLatestReleaseJSON(jsonPayload, "2.0.0-alpha.1", true)
	if err != nil {
		t.Fatalf("SelectLatestReleaseJSON: %v", err)
	}
	if !rel.Newer || rel.Tag != "v2.1.0" || len(rel.Assets) != 1 {
		t.Fatalf("unexpected selected release: %+v", rel)
	}
}
