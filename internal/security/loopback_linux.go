//go:build linux

package security

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

func formatProcAddr(addr string) (string, bool) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", false
	}
	v4 := ip.To4()
	if v4 == nil {
		return "", false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", false
	}
	ipLE := binary.LittleEndian.Uint32(v4)
	return fmt.Sprintf("%08X:%04X", ipLE, port), true
}

// IsCurrentUserLoopback checks /proc/net/tcp for the client-side loopback socket UID.
// Fail-closed: returns false if lookup fails or UID differs.
func IsCurrentUserLoopback(remoteAddr, localAddr string) bool {
	wantLocal, ok1 := formatProcAddr(remoteAddr)
	wantRemote, ok2 := formatProcAddr(localAddr)
	if !ok1 || !ok2 {
		return false
	}
	f, err := os.Open("/proc/net/tcp")
	if err != nil {
		return false
	}
	defer f.Close()

	myUID := os.Getuid()
	scanner := bufio.NewScanner(f)
	if !scanner.Scan() {
		return false
	}
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 {
			continue
		}
		if fields[1] == wantLocal && fields[2] == wantRemote {
			uid, err := strconv.Atoi(fields[7])
			if err != nil {
				return false
			}
			return uid == myUID
		}
	}
	return false
}
