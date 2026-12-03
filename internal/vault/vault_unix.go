//go:build !windows

package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const keyringService = "ru.webaifreeapi.v2"

type unixStore struct {
	mu        sync.Mutex
	indexPath string
}

// OpenStore opens a macOS Keychain or Linux Secret Service store, keeping only non-secret key names in stateDir.
func OpenStore(stateDir string) (Store, error) {
	if stateDir == "" {
		return nil, errors.New("state directory is required for vault")
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	return &unixStore{indexPath: filepath.Join(stateDir, "vault-keys.json")}, nil
}

func runKeyringCmd(args []string, stdin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if runtime.GOOS == "linux" {
			if _, lookErr := exec.LookPath("secret-tool"); lookErr != nil {
				return "", errors.New("не найден secret-tool (ALT Linux: pkexec apt-get update && pkexec apt-get install -y libsecret-tools; Debian/Ubuntu: sudo apt-get install -y libsecret-tools)")
			}
			return "", errors.New("Linux Secret Service недоступен (проверьте gnome-keyring / kwallet и разблокировку связки ключей)")
		}
		return "", errors.New("OS keyring unavailable (open Keychain / Secret Service)")
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}

func quoteSecurityArg(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s) + `"`
}

func (u *unixStore) loadIndexLocked() (map[string]bool, error) {
	raw, err := os.ReadFile(u.indexPath)
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]bool{}, nil
	}
	var keys []string
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, err
	}
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		if validKey(k) {
			m[k] = true
		}
	}
	return m, nil
}

func (u *unixStore) saveIndexLocked(m map[string]bool) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(u.indexPath), ".vault-keys-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	_ = tmp.Chmod(0600)
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, u.indexPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (u *unixStore) Set(key string, secret []byte) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	encoded := base64.StdEncoding.EncodeToString(secret)
	u.mu.Lock()
	defer u.mu.Unlock()
	if runtime.GOOS == "darwin" {
		script := "add-generic-password -U -s " + keyringService + " -a " + quoteSecurityArg(key) + " -X " + hex.EncodeToString([]byte(encoded)) + "\n"
		if _, err := runKeyringCmd([]string{"/usr/bin/security", "-i"}, script); err != nil {
			return err
		}
	} else {
		if _, err := runKeyringCmd([]string{"secret-tool", "store", "--label=WebAIFreeAPI v2", "service", keyringService, "account", key}, encoded); err != nil {
			return err
		}
	}
	idx, err := u.loadIndexLocked()
	if err != nil {
		idx = map[string]bool{}
	}
	idx[key] = true
	return u.saveIndexLocked(idx)
}

func (u *unixStore) Get(key string) ([]byte, error) {
	if !validKey(key) {
		return nil, ErrInvalidKey
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var out string
	var err error
	if runtime.GOOS == "darwin" {
		out, err = runKeyringCmd([]string{"/usr/bin/security", "find-generic-password", "-s", keyringService, "-a", key, "-w"}, "")
	} else {
		out, err = runKeyringCmd([]string{"secret-tool", "lookup", "service", keyringService, "account", key}, "")
	}
	if err != nil || out == "" {
		return nil, ErrNotFound
	}
	raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(out))
	if decErr != nil {
		return nil, decErr
	}
	return raw, nil
}

func (u *unixStore) Delete(key string) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if runtime.GOOS == "darwin" {
		_, _ = runKeyringCmd([]string{"/usr/bin/security", "delete-generic-password", "-s", keyringService, "-a", key}, "")
	} else {
		_, _ = runKeyringCmd([]string{"secret-tool", "clear", "service", keyringService, "account", key}, "")
	}
	idx, err := u.loadIndexLocked()
	if err != nil {
		return nil
	}
	delete(idx, key)
	return u.saveIndexLocked(idx)
}

func (u *unixStore) Keys() ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	idx, err := u.loadIndexLocked()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(idx))
	for k := range idx {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}
