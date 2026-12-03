//go:build windows

package vault

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"unsafe"
)

var (
	crypt32               = syscall.NewLazyDLL("crypt32.dll")
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectData  = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree         = kernel32.NewProc("LocalFree")
	procMoveFileExW       = kernel32.NewProc("MoveFileExW")
	dpapiEntropy          = []byte("WebAIFreeAPI.Vault.v2")
)

const cryptProtectUIForbidden = 0x1

type dataBlob struct {
	Size uint32
	Data *byte
}

type dpapiStore struct {
	mu   sync.Mutex
	path string
}

// OpenStore opens a Windows DPAPI-backed encrypted vault inside stateDir.
func OpenStore(stateDir string) (Store, error) {
	if stateDir == "" {
		return nil, errors.New("state directory is required for vault")
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, err
	}
	return &dpapiStore{path: filepath.Join(stateDir, "vault.json")}, nil
}

func makeBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func protectDPAPI(plain []byte) (string, error) {
	in := makeBlob(plain)
	ent := makeBlob(dpapiEntropy)
	var out dataBlob
	r, _, _ := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		uintptr(unsafe.Pointer(&ent)),
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", errors.New("Windows DPAPI CryptProtectData failed")
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.Data)))
	if out.Size == 0 || out.Data == nil {
		return "", errors.New("Windows DPAPI produced empty ciphertext")
	}
	enc := make([]byte, int(out.Size))
	copy(enc, unsafe.Slice(out.Data, int(out.Size)))
	return base64.StdEncoding.EncodeToString(enc), nil
}

func unprotectDPAPI(encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return nil, errors.New("corrupt DPAPI vault payload")
	}
	in := makeBlob(raw)
	ent := makeBlob(dpapiEntropy)
	var out dataBlob
	r, _, _ := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		uintptr(unsafe.Pointer(&ent)),
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, errors.New("Windows DPAPI CryptUnprotectData failed for current user")
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.Data)))
	if out.Size == 0 || out.Data == nil {
		return []byte{}, nil
	}
	plain := make([]byte, int(out.Size))
	copy(plain, unsafe.Slice(out.Data, int(out.Size)))
	return plain, nil
}

func (s *dpapiStore) loadMapLocked() (map[string]string, error) {
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *dpapiStore) saveMapLocked(m map[string]string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	tmpFile, err := os.CreateTemp(dir, ".vault-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	fromPtr, err := syscall.UTF16PtrFromString(tmpName)
	if err != nil {
		return err
	}
	toPtr, err := syscall.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	r, _, callErr := procMoveFileExW.Call(uintptr(unsafe.Pointer(fromPtr)), uintptr(unsafe.Pointer(toPtr)), 9)
	if r == 0 {
		return callErr
	}
	cleanup = false
	return nil
}

func (s *dpapiStore) Get(key string) ([]byte, error) {
	if !validKey(key) {
		return nil, ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadMapLocked()
	if err != nil {
		return nil, err
	}
	enc, ok := m[key]
	if !ok {
		return nil, ErrNotFound
	}
	return unprotectDPAPI(enc)
}

func (s *dpapiStore) Set(key string, secret []byte) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	enc, err := protectDPAPI(secret)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadMapLocked()
	if err != nil {
		return err
	}
	m[key] = enc
	return s.saveMapLocked(m)
}

func (s *dpapiStore) Delete(key string) error {
	if !validKey(key) {
		return ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadMapLocked()
	if err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	return s.saveMapLocked(m)
}

func (s *dpapiStore) Keys() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadMapLocked()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}
