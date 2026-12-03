package security

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
)

// GenerateAPIKey returns a cryptographically random API key prefixed with wafa_.
func GenerateAPIKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "wafa_" + hex.EncodeToString(buf), nil
}

// GenerateControlToken returns a 64-char hex random control-plane bearer token.
func GenerateControlToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ConstantTimeEqual compares two non-empty secrets in constant time.
func ConstantTimeEqual(a, b string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ValidateLocalHost accepts only loopback Host header values (127.0.0.1, ::1, localhost).
func ValidateLocalHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	h := host
	if strings.Contains(host, ":") {
		parsedHost, _, err := net.SplitHostPort(host)
		if err != nil {
			if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
				h = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
			} else {
				return false
			}
		} else {
			h = parsedHost
		}
	}
	switch strings.ToLower(h) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

// ExtractBearerOrAPIKey extracts an API key from Authorization: Bearer or x-api-key.
func ExtractBearerOrAPIKey(r *http.Request) string {
	if r == nil {
		return ""
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if key := strings.TrimSpace(r.Header.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}
