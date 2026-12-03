package security

import (
	"strings"
	"testing"
)

func TestRedactStripsSecretsAndPaths(t *testing.T) {
	raw := "Authorization: Bearer supersecretvalue123456\n" +
		"Cookie: ds_session_id=abc123xyz; __Secure-next-auth.session-token=tok999; cf_clearance=cf777\n" +
		`{"apiKey":"wafa_0123456789abcdef0123456789abcdef","botToken":"123456789:ABCDEF1234567890abcdef1234567890","userToken":"my-secret-jwt"}` + "\n" +
		`Error reading C:\Users\alice\AppData\Local\WebAIFreeAPI\vault.json and /home/bob/.config`

	got := Redact(raw)
	for _, forbidden := range []string{
		"supersecretvalue123456",
		"abc123xyz",
		"tok999",
		"cf777",
		"wafa_0123456789abcdef0123456789abcdef",
		"ABCDEF1234567890abcdef1234567890",
		"my-secret-jwt",
		`C:\Users\alice`,
		`/home/bob`,
	} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("Redact leaked %q in output:\n%s", forbidden, got)
		}
	}
	if !strings.Contains(got, `C:\Users\[user]`) || !strings.Contains(got, `/home/[user]`) {
		t.Fatalf("expected redacted user paths, got:\n%s", got)
	}
}
