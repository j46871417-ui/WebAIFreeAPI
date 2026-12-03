//go:build !windows && !linux && !darwin

package security

// IsCurrentUserLoopback fails closed on unsupported platforms.
func IsCurrentUserLoopback(remoteAddr, localAddr string) bool {
	return false
}
