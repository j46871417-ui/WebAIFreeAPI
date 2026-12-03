//go:build darwin

package security

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// IsCurrentUserLoopback checks the owning numeric UID via /usr/sbin/lsof on macOS.
// Fail-closed: returns false on any lookup error or non-loopback address.
func IsCurrentUserLoopback(remoteAddr, localAddr string) bool {
	rHost, rPort, err1 := net.SplitHostPort(remoteAddr)
	lHost, _, err2 := net.SplitHostPort(localAddr)
	if err1 != nil || err2 != nil {
		return false
	}
	rIP := net.ParseIP(rHost)
	lIP := net.ParseIP(lHost)
	if rIP == nil || lIP == nil || !rIP.IsLoopback() || !lIP.IsLoopback() {
		return false
	}
	portNum, err := strconv.Atoi(rPort)
	if err != nil || portNum <= 0 || portNum > 65535 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-iTCP:"+strconv.Itoa(portNum), "-sTCP:ESTABLISHED", "-F", "u").Output()
	if err != nil {
		return false
	}
	myUID := os.Getuid()
	found := false
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) > 1 && line[0] == 'u' {
			uid, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err != nil || uid != myUID {
				return false
			}
			found = true
		}
	}
	return found
}
