package vault

import (
	"errors"
	"sort"
	"sync"
)

var (
	// ErrNotFound indicates a missing secret key in the vault.
	ErrNotFound = errors.New("secret not found in vault")
	// ErrInvalidKey indicates an invalid or empty secret key name.
	ErrInvalidKey = errors.New("invalid vault key")
)

// Store encrypts and persists sensitive session cookies, tokens, and API keys.
type Store interface {
	Get(key string) ([]byte, error)
	Set(key string, secret []byte) error
	Delete(key string) error
	Keys() ([]string, error)
}

type memoryStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

// NewMemoryStore creates an in-memory Store for deterministic tests.
func NewMemoryStore() Store {
	return &memoryStore{data: make(map[string][]byte)}
}

func validKey(key string) bool {
	if key == "" || len(key) > 128 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == ':' {
			continue
		}
		return false
	}
	return true
}

func (m *memoryStore) Get(key string) ([]byte, error) {
	if !validKey(key) {
		return nil, ErrInvalidKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return nil, ErrNotFound
	}
	out := make([]byte, len(v))
	copy(out, v)
	return out, nil
}

func (m *memoryStore) Set(key string, secret []byte) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(secret))
	copy(cp, secret)
	m.data[key] = cp
	return nil
}

func (m *memoryStore) Delete(key string) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func (m *memoryStore) Keys() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.data))
	for k := range m.data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}
