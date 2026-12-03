//go:build windows

package portable

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var procCreateMutexW = kernel32Portable.NewProc("CreateMutexW")

const errorAlreadyExists = 183

// Instance holds an exclusive per-user state-directory instance lock.
type Instance struct {
	handle syscall.Handle
	once   sync.Once
}

// AcquireInstance enforces a single core instance per state directory and OS user.
func AcquireInstance(stateDir string) (*Instance, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(abs)))
	name := fmt.Sprintf(`Local\WebAIFreeAPI.Core.v2.%s`, hex.EncodeToString(sum[:8]))
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(ptr)))
	if h == 0 {
		return nil, callErr
	}
	if callErr == syscall.Errno(errorAlreadyExists) {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return nil, errors.New("WebAIFreeAPI core is already running for this state directory")
	}
	return &Instance{handle: syscall.Handle(h)}, nil
}

// Close releases the instance lock.
func (i *Instance) Close() error {
	if i == nil {
		return nil
	}
	var err error
	i.once.Do(func() {
		if i.handle != 0 {
			err = syscall.CloseHandle(i.handle)
			i.handle = 0
		}
	})
	return err
}
