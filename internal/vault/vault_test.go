package vault

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVaultRoundTrip(t *testing.T) {
	mem := NewMemoryStore()
	if err := mem.Set("deepseek:auth", []byte("secret-cookie-123")); err != nil {
		t.Fatalf("mem.Set: %v", err)
	}
	got, err := mem.Get("deepseek:auth")
	if err != nil || string(got) != "secret-cookie-123" {
		t.Fatalf("mem.Get mismatch: %q %v", got, err)
	}
	if err := mem.Set("../bad", []byte("x")); err != ErrInvalidKey {
		t.Fatalf("expected ErrInvalidKey, got %v", err)
	}

	if runtime.GOOS != "windows" {
		return
	}

	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	secret := []byte(`{"userToken":"top-secret-jwt-value","cookie":"ds_session_id=secret999"}`)
	if err := store.Set("provider:deepseek", secret); err != nil {
		t.Fatalf("DPAPI Set: %v", err)
	}

	rawOnDisk, err := os.ReadFile(filepath.Join(dir, "vault.json"))
	if err != nil {
		t.Fatalf("ReadFile vault.json: %v", err)
	}
	if strings.Contains(string(rawOnDisk), "top-secret-jwt-value") || strings.Contains(string(rawOnDisk), "secret999") {
		t.Fatalf("plaintext secret found on disk in vault.json:\n%s", string(rawOnDisk))
	}

	unpacked, err := store.Get("provider:deepseek")
	if err != nil {
		t.Fatalf("DPAPI Get: %v", err)
	}
	if !bytes.Equal(unpacked, secret) {
		t.Fatalf("DPAPI Get mismatch: got %q want %q", unpacked, secret)
	}

	keys, err := store.Keys()
	if err != nil || len(keys) != 1 || keys[0] != "provider:deepseek" {
		t.Fatalf("unexpected keys: %v %v", keys, err)
	}

	if err := store.Delete("provider:deepseek"); err != nil {
		t.Fatalf("DPAPI Delete: %v", err)
	}
	if _, err := store.Get("provider:deepseek"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
