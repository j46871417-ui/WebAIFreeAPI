package security

import (
	"net/http"
	"strings"
	"testing"
)

func TestKeyAuthHelpers(t *testing.T) {
	key, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	if !strings.HasPrefix(key, "wafa_") || len(key) != 69 {
		t.Fatalf("unexpected api key format: len=%d val=%q", len(key), key)
	}
	tok, err := GenerateControlToken()
	if err != nil {
		t.Fatalf("GenerateControlToken: %v", err)
	}
	if len(tok) != 64 {
		t.Fatalf("unexpected control token len: %d", len(tok))
	}
	if !ConstantTimeEqual(key, key) || ConstantTimeEqual(key, tok) || ConstantTimeEqual("", "") {
		t.Fatalf("ConstantTimeEqual failed")
	}

	for _, valid := range []string{"127.0.0.1", "127.0.0.1:4317", "localhost", "localhost:8080", "[::1]:4317", "[::1]"} {
		if !ValidateLocalHost(valid) {
			t.Fatalf("expected valid local host: %q", valid)
		}
	}
	for _, invalid := range []string{"", "example.com", "127.0.0.1.evil.com:4317", "192.168.1.5:4317", "0.0.0.0:4317"} {
		if ValidateLocalHost(invalid) {
			t.Fatalf("expected rejected host: %q", invalid)
		}
	}

	req, _ := http.NewRequest("GET", "http://127.0.0.1/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	if got := ExtractBearerOrAPIKey(req); got != key {
		t.Fatalf("ExtractBearerOrAPIKey bearer mismatch: %q", got)
	}
	req2, _ := http.NewRequest("GET", "http://127.0.0.1/v1/messages", nil)
	req2.Header.Set("x-api-key", key)
	if got := ExtractBearerOrAPIKey(req2); got != key {
		t.Fatalf("ExtractBearerOrAPIKey x-api-key mismatch: %q", got)
	}
}
