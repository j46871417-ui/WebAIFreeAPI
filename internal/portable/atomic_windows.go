//go:build windows

package portable

import (
	"syscall"
	"unsafe"
)

var (
	kernel32Portable = syscall.NewLazyDLL("kernel32.dll")
	procMoveFileExW  = kernel32Portable.NewProc("MoveFileExW")
)

func replaceFile(from, to string) error {
	f, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	r, _, callErr := procMoveFileExW.Call(uintptr(unsafe.Pointer(f)), uintptr(unsafe.Pointer(t)), 9)
	if r == 0 {
		return callErr
	}
	return nil
}
