//go:build windows

package security

import (
	"bytes"
	"encoding/binary"
	"net"
	"strconv"
	"syscall"
	"unsafe"
)

var (
	iphlpapi                = syscall.NewLazyDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procEqualSid            = advapi32.NewProc("EqualSid")
	kernel32Sec             = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess         = kernel32Sec.NewProc("OpenProcess")
)

const (
	afInet                  = 2
	tcpTableOwnerPIDAll     = 5
	errorInsufficientBuffer = 122
	processQueryLimitedInfo = 0x1000
	tokenQuery              = 0x0008
	tokenUserClass          = 1
	maxTCPTableBytes        = 16 * 1024 * 1024
)

type tokenUser struct {
	User syscall.SIDAndAttributes
}

func swapPort16(v uint32) int {
	return int(((v & 0xff) << 8) | ((v >> 8) & 0xff))
}

func parseHostPortIPv4(addr string) ([]byte, int, bool) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, 0, false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, 0, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return nil, 0, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, 0, false
	}
	return v4, port, true
}

func tokenUserSID(tok syscall.Token) ([]byte, *syscall.SID, bool) {
	var needed uint32
	_ = syscall.GetTokenInformation(tok, tokenUserClass, nil, 0, &needed)
	if needed == 0 || needed > 65536 {
		return nil, nil, false
	}
	buf := make([]byte, needed)
	if err := syscall.GetTokenInformation(tok, tokenUserClass, &buf[0], needed, &needed); err != nil {
		return nil, nil, false
	}
	tu := (*tokenUser)(unsafe.Pointer(&buf[0]))
	if tu.User.Sid == nil {
		return nil, nil, false
	}
	return buf, tu.User.Sid, true
}

// IsCurrentUserLoopback inspects the client-side TCPv4 loopback tuple in Windows' TCP table
// and verifies that the owning process runs under the exact same user SID as this process.
// Fail-closed: any missing or inaccessible identity returns false.
func IsCurrentUserLoopback(remoteAddr, localAddr string) bool {
	peerIP, peerPort, ok1 := parseHostPortIPv4(remoteAddr)
	localIP, localPort, ok2 := parseHostPortIPv4(localAddr)
	if !ok1 || !ok2 {
		return false
	}

	var curTok syscall.Token
	curProc, err := syscall.GetCurrentProcess()
	if err != nil {
		return false
	}
	if err := syscall.OpenProcessToken(curProc, tokenQuery, &curTok); err != nil {
		return false
	}
	defer curTok.Close()
	curBuf, curSID, ok := tokenUserSID(curTok)
	if !ok {
		return false
	}
	defer func() { _ = curBuf }()

	var size uint32
	r1, _, _ := procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDAll, 0)
	if r1 != errorInsufficientBuffer || size < 4 || size > maxTCPTableBytes {
		return false
	}
	table := make([]byte, size)
	r1, _, _ = procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDAll, 0)
	if r1 != 0 {
		return false
	}
	count := int(binary.LittleEndian.Uint32(table[0:4]))
	if count < 0 || count > (int(size)-4)/24 {
		return false
	}

	for i := 0; i < count; i++ {
		off := 4 + i*24
		rowLocalPort := swapPort16(binary.LittleEndian.Uint32(table[off+8 : off+12]))
		rowRemotePort := swapPort16(binary.LittleEndian.Uint32(table[off+16 : off+20]))
		if rowLocalPort != peerPort || rowRemotePort != localPort {
			continue
		}
		if !bytes.Equal(table[off+4:off+8], peerIP) || !bytes.Equal(table[off+12:off+16], localIP) {
			continue
		}
		pid := binary.LittleEndian.Uint32(table[off+20 : off+24])
		if pid == 0 {
			return false
		}
		hProc, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
		if hProc == 0 {
			return false
		}
		var peerTok syscall.Token
		err := syscall.OpenProcessToken(syscall.Handle(hProc), tokenQuery, &peerTok)
		syscall.CloseHandle(syscall.Handle(hProc))
		if err != nil {
			return false
		}
		peerBuf, peerSID, ok := tokenUserSID(peerTok)
		peerTok.Close()
		if !ok {
			return false
		}
		eq, _, _ := procEqualSid.Call(uintptr(unsafe.Pointer(peerSID)), uintptr(unsafe.Pointer(curSID)))
		_ = peerBuf
		return eq != 0
	}
	return false
}
