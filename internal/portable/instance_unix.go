//go:build !windows

package portable

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Instance holds an exclusive flock on <stateDir>/instance.lock.
type Instance struct {
	file *os.File
	once sync.Once
}

// AcquireInstance enforces a single core instance per state directory.
func AcquireInstance(stateDir string) (*Instance, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() {
		return nil, errors.New("state directory must be a regular directory")
	}
	lockPath := filepath.Join(abs, "instance.lock")
	if linfo, err := os.Lstat(lockPath); err == nil && !linfo.Mode().IsRegular() {
		return nil, errors.New("unsafe non-regular instance.lock")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("WebAIFreeAPI core is already running for this state directory")
	}
	return &Instance{file: f}, nil
}

// Close releases the instance lock.
func (i *Instance) Close() error {
	if i == nil {
		return nil
	}
	var err error
	i.once.Do(func() {
		if i.file != nil {
			_ = syscall.Flock(int(i.file.Fd()), syscall.LOCK_UN)
			err = i.file.Close()
			i.file = nil
		}
	})
	return err
}
