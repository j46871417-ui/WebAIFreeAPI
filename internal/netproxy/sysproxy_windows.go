//go:build windows

package netproxy

import (
	"syscall"
	"unsafe"
)

var (
	advapi32Proxy          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExProxy  = advapi32Proxy.NewProc("RegOpenKeyExW")
	procRegQueryValExProxy = advapi32Proxy.NewProc("RegQueryValueExW")
	procRegCloseKeyProxy   = advapi32Proxy.NewProc("RegCloseKey")
)

const (
	hkcuInternetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	hkcuRoot             = 0x80000001
	regKeyRead           = 0x20019
	regSZ                = 1
	regExpandSZ          = 2
	regDword             = 4
)

func queryHKCUString(subKey, valueName string) string {
	skPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return ""
	}
	vnPtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return ""
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExProxy.Call(hkcuRoot, uintptr(unsafe.Pointer(skPtr)), 0, regKeyRead, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return ""
	}
	defer procRegCloseKeyProxy.Call(hKey)

	var buf [1024]uint16
	bufBytes := uint32(len(buf) * 2)
	var typ uint32
	r, _, _ = procRegQueryValExProxy.Call(hKey, uintptr(unsafe.Pointer(vnPtr)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufBytes)))
	if r != 0 || (typ != regSZ && typ != regExpandSZ) {
		return ""
	}
	n := int(bufBytes / 2)
	if n > len(buf) {
		n = len(buf)
	}
	out := syscall.UTF16ToString(buf[:n])
	for len(out) > 0 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out
}

func queryHKCUDword(subKey, valueName string) (uint32, bool) {
	skPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return 0, false
	}
	vnPtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return 0, false
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExProxy.Call(hkcuRoot, uintptr(unsafe.Pointer(skPtr)), 0, regKeyRead, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return 0, false
	}
	defer procRegCloseKeyProxy.Call(hKey)

	var val uint32
	bufBytes := uint32(4)
	var typ uint32
	r, _, _ = procRegQueryValExProxy.Call(hKey, uintptr(unsafe.Pointer(vnPtr)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&val)), uintptr(unsafe.Pointer(&bufBytes)))
	if r != 0 || typ != regDword {
		return 0, false
	}
	return val, true
}

// ReadSystemProxy inspects Windows HKCU Internet Settings for active PAC or manual proxy settings.
func ReadSystemProxy() SysProxyConfig {
	enabled, ok := queryHKCUDword(hkcuInternetSettings, "ProxyEnable")
	cfg := SysProxyConfig{
		AutoConfigURL: queryHKCUString(hkcuInternetSettings, "AutoConfigURL"),
		ProxyEnable:   ok && enabled != 0,
		ProxyServer:   queryHKCUString(hkcuInternetSettings, "ProxyServer"),
		ProxyOverride: queryHKCUString(hkcuInternetSettings, "ProxyOverride"),
	}
	return cfg.normalize()
}
