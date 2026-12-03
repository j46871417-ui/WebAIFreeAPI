//go:build windows

package cdp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32Reg               = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW         = advapi32Reg.NewProc("RegOpenKeyExW")
	procRegQueryValueExW      = advapi32Reg.NewProc("RegQueryValueExW")
	procRegCloseKey           = advapi32Reg.NewProc("RegCloseKey")
	kernel32CDP               = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW      = kernel32CDP.NewProc("CreateJobObjectW")
	procSetInformationJobObj  = kernel32CDP.NewProc("SetInformationJobObject")
	procAssignProcessToJobObj = kernel32CDP.NewProc("AssignProcessToJobObject")
	procTerminateJobObject    = kernel32CDP.NewProc("TerminateJobObject")
)

const (
	hkeyCurrentUser = 0x80000001
	keyRead         = 0x20019
)

func readHKCUString(subKey, valueName string) string {
	skPtr, err := syscall.UTF16PtrFromString(subKey)
	if err != nil {
		return ""
	}
	vnPtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return ""
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(skPtr)), 0, keyRead, uintptr(unsafe.Pointer(&hKey)))
	if r != 0 {
		return ""
	}
	defer procRegCloseKey.Call(hKey)

	var buf [512]uint16
	bufBytes := uint32(len(buf) * 2)
	var typ uint32
	r, _, _ = procRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(vnPtr)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufBytes)))
	if r != 0 {
		return ""
	}
	n := int(bufBytes / 2)
	if n > len(buf) {
		n = len(buf)
	}
	return strings.TrimRight(syscall.UTF16ToString(buf[:n]), "\x00")
}

// DetectDefaultBrowserID inspects Windows HTTPS UserChoice ProgId.
func DetectDefaultBrowserID() string {
	progID := strings.ToLower(strings.TrimSpace(readHKCUString(
		`Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`,
		"ProgId",
	)))
	switch {
	case strings.HasPrefix(progID, "bravehtml"):
		return "brave"
	case strings.HasPrefix(progID, "chromehtml"):
		return "chrome"
	case strings.HasPrefix(progID, "msedgehtm"):
		return "edge"
	case strings.HasPrefix(progID, "chromium"):
		return "chromium"
	case strings.Contains(progID, "firefox"):
		return "firefox"
	case progID != "":
		return progID
	default:
		return ""
	}
}

func platformBrowserCandidates() []BrowserCandidate {
	local := os.Getenv("LOCALAPPDATA")
	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	type entry struct {
		id, name string
		paths    []string
	}
	defs := []entry{
		{
			id: "brave", name: "Brave",
			paths: []string{
				filepath.Join(pf, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
				filepath.Join(pf86, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
				filepath.Join(local, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			},
		},
		{
			id: "chrome", name: "Google Chrome",
			paths: []string{
				filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"),
			},
		},
		{
			id: "edge", name: "Microsoft Edge",
			paths: []string{
				filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe"),
			},
		},
		{
			id: "chromium", name: "Chromium",
			paths: []string{
				filepath.Join(local, "Chromium", "Application", "chrome.exe"),
				filepath.Join(pf, "Chromium", "Application", "chrome.exe"),
			},
		},
	}

	var out []BrowserCandidate
	for _, d := range defs {
		for _, p := range d.paths {
			if p == "" {
				continue
			}
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				out = append(out, BrowserCandidate{ID: d.id, Name: d.name, Path: p})
				break
			}
		}
	}
	return out
}

type jobObjectBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
	BasicLimitInformation jobObjectBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type windowsJobHandle struct {
	h syscall.Handle
}

func attachProcessJob(cmd *exec.Cmd) interface{ TerminateAndClose() } {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	hJob, _, _ := procCreateJobObjectW.Call(0, 0)
	if hJob == 0 {
		return nil
	}
	var info jobObjectExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = 0x00002000 | 0x00000800 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | JOB_OBJECT_LIMIT_BREAKAWAY_OK
	_, _, _ = procSetInformationJobObj.Call(
		hJob,
		9, // JobObjectExtendedLimitInformation
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	const processAccess = syscall.PROCESS_TERMINATE | 0x0100 // PROCESS_SET_QUOTA
	hProc, err := syscall.OpenProcess(processAccess, false, uint32(cmd.Process.Pid))
	if err == nil {
		_, _, _ = procAssignProcessToJobObj.Call(hJob, uintptr(hProc))
		_ = syscall.CloseHandle(hProc)
	}
	return &windowsJobHandle{h: syscall.Handle(hJob)}
}

func (j *windowsJobHandle) TerminateAndClose() {
	if j == nil || j.h == 0 {
		return
	}
	_, _, _ = procTerminateJobObject.Call(uintptr(j.h), 0)
	_ = syscall.CloseHandle(j.h)
	j.h = 0
}
