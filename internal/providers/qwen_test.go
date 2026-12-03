package providers

import (
	"strings"
	"testing"
)

func TestQwenIncrementalParserCRLFAndProseGuard(t *testing.T) {
	p := NewQwenIncrementalParser(true)
	chunks := []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"thinking\",\"phase\":\"think\"}}]}\r\n\r\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"answer\",\"phase\":\"answer\"}}]}\r\n\r\n",
	}
	var out strings.Builder
	for _, c := range chunks {
		for _, d := range p.Push(c) {
			out.WriteString(d)
		}
	}
	out.WriteString(p.Flush())
	want := "<think>\nthinking\n</think>\n\nanswer"
	if out.String() != want {
		t.Fatalf("got %q want %q", out.String(), want)
	}

	// Long assistant prose discussing JWT expiration must never trigger false re-login errors.
	longProse := strings.Repeat("When a JWT token expired in OAuth2 flows, refresh tokens handle rotation. ", 6)
	if IsQwenSessionExpiredText(longProse) {
		t.Fatalf("long assistant prose falsely flagged as session error")
	}
	if !IsQwenSessionExpiredText("token expired") {
		t.Fatalf("short session error not recognized")
	}
}
