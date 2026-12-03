package security

import (
	"regexp"
	"strings"
)

var (
	reAuthHeader = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie|x-api-key|x-hif-leim)\s*[:=]\s*([^\r\n;]+)`)
	reBearer     = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	reTokens     = regexp.MustCompile(`\b(?:sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}|wafa_[a-fA-F0-9]{16,}|gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{40,}|bot[0-9]{6,12}:[A-Za-z0-9_-]{20,})\b`)
	reCookies    = regexp.MustCompile(`(?i)\b(ds_session_id|__Secure-next-auth\.session-token|__Secure-1PSID|cf_clearance|sessionKey|xai_session|SAPISID)=[^;\s"']+`)
	reKVSecrets  = regexp.MustCompile(`(?i)("?(?:api_key|apiKey|botToken|userToken|hifLeim|password|secret|token|cookieHeader|access_token|refresh_token)"?\s*[:=]\s*"?)([^"\s,&\r\n}]+)`)
	reWinHome    = regexp.MustCompile(`(?i)([A-Z]:\\Users\\)([^\\/\r\n"']+)`)
	reUnixHome   = regexp.MustCompile(`(/(?:home|Users)/)([^/\r\n"'\s]+)`)
)

// Redact removes credentials, cookies, API tokens, and user home directory names from text.
func Redact(input string) string {
	if input == "" {
		return ""
	}
	s := input
	s = reAuthHeader.ReplaceAllString(s, "$1: [REDACTED]")
	s = reBearer.ReplaceAllString(s, "$1 [REDACTED]")
	s = reTokens.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = reCookies.ReplaceAllString(s, "$1=[REDACTED]")
	s = reKVSecrets.ReplaceAllStringFunc(s, func(match string) string {
		parts := reKVSecrets.FindStringSubmatch(match)
		if len(parts) < 3 {
			return match
		}
		val := strings.TrimSpace(parts[2])
		if val == "" || val == "null" || val == "true" || val == "false" || strings.HasPrefix(val, "[REDACTED") {
			return match
		}
		return parts[1] + "[REDACTED]"
	})
	s = reWinHome.ReplaceAllString(s, "${1}[user]")
	s = reUnixHome.ReplaceAllString(s, "${1}[user]")
	return s
}
