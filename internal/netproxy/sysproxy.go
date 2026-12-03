package netproxy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// SysProxyConfig describes active OS-level PAC or manual proxy configuration.
type SysProxyConfig struct {
	AutoConfigURL string
	ProxyEnable   bool
	ProxyServer   string
	ProxyOverride string
}

func (c SysProxyConfig) normalize() SysProxyConfig {
	c.AutoConfigURL = strings.TrimSpace(c.AutoConfigURL)
	c.ProxyServer = strings.TrimSpace(c.ProxyServer)
	c.ProxyOverride = strings.TrimSpace(c.ProxyOverride)
	return c
}

// IsActive returns true when either a PAC AutoConfigURL or an enabled ProxyServer is configured.
func (c SysProxyConfig) IsActive() bool {
	return c.AutoConfigURL != "" || (c.ProxyEnable && c.ProxyServer != "")
}

// Describe returns a non-sensitive diagnostic summary suitable for logs and --doctor.
func (c SysProxyConfig) Describe() string {
	if c.AutoConfigURL != "" {
		return "PAC " + sanitizeProxyURL(c.AutoConfigURL)
	}
	if c.ProxyEnable && c.ProxyServer != "" {
		return "Proxy " + c.ProxyServer
	}
	return "DIRECT"
}

func sanitizeProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid)"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// RouteTarget is one hop in a resolved PAC/proxy chain ("DIRECT" or "PROXY").
type RouteTarget struct {
	Type string // "DIRECT" or "PROXY"
	Addr string // host:port when Type == "PROXY"
}

// PACRule represents a single parsed conditional or unconditional PAC return statement.
type PACRule struct {
	Cond string // empty for unconditional fallback
	Ret  string
}

// PACRules holds parsed FindProxyForURL rules from a PAC script.
type PACRules struct {
	Rules []PACRule
}

var (
	rePACIfReturn = regexp.MustCompile(`(?is)\bif\s*\((.*?)\)\s*(?:\{\s*)?return\s+["']([^"']+)["']\s*;?\s*(?:\})?`)
	rePACRetLast  = regexp.MustCompile(`(?is)\breturn\s+["']([^"']+)["']\s*;?`)
)

// ParsePAC parses standard FindProxyForURL conditionals (including Dagami selective PAC rules).
func ParsePAC(script string) (*PACRules, error) {
	cleaned := stripJSComments(script)
	matches := rePACIfReturn.FindAllStringSubmatchIndex(cleaned, -1)
	rules := make([]PACRule, 0, len(matches)+1)
	lastEnd := 0
	for _, idx := range matches {
		cond := strings.TrimSpace(cleaned[idx[2]:idx[3]])
		ret := strings.TrimSpace(cleaned[idx[4]:idx[5]])
		rules = append(rules, PACRule{Cond: cond, Ret: ret})
		if idx[1] > lastEnd {
			lastEnd = idx[1]
		}
	}
	tail := cleaned[lastEnd:]
	if m := rePACRetLast.FindStringSubmatch(tail); len(m) == 2 {
		rules = append(rules, PACRule{Ret: strings.TrimSpace(m[1])})
	} else if len(rules) == 0 {
		return nil, errors.New("no return rules found in PAC script")
	} else {
		rules = append(rules, PACRule{Ret: "DIRECT"})
	}
	return &PACRules{Rules: rules}, nil
}

func stripJSComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if escaped {
			b.WriteByte(ch)
			escaped = false
			continue
		}
		if (inSingle || inDouble) && ch == '\\' {
			b.WriteByte(ch)
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			b.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			b.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble && ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				for i+1 < len(src) && src[i+1] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// Evaluate evaluates FindProxyForURL(rawURL, host) against parsed PAC rules.
func (p *PACRules) Evaluate(rawURL, host string) string {
	h := normalizeHost(host)
	if h == "" && rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil {
			h = normalizeHost(u.Hostname())
		}
	}
	if p == nil {
		return "DIRECT"
	}
	for _, r := range p.Rules {
		if r.Cond == "" {
			return r.Ret
		}
		if evalPACExpr(r.Cond, rawURL, h) {
			return r.Ret
		}
	}
	return "DIRECT"
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.Trim(h, "[]")
	h = strings.TrimSuffix(h, ".")
	return h
}

func evalPACExpr(expr, rawURL, host string) bool {
	expr = trimOuterParens(strings.TrimSpace(expr))
	if expr == "" {
		return false
	}
	if parts := splitTopLevel(expr, "||"); len(parts) > 1 {
		for _, part := range parts {
			if evalPACExpr(part, rawURL, host) {
				return true
			}
		}
		return false
	}
	if parts := splitTopLevel(expr, "&&"); len(parts) > 1 {
		for _, part := range parts {
			if !evalPACExpr(part, rawURL, host) {
				return false
			}
		}
		return true
	}
	if strings.HasPrefix(expr, "!") {
		return !evalPACExpr(expr[1:], rawURL, host)
	}

	if left, op, right, ok := splitEqExpr(expr); ok {
		if op == "===" || op == "==" {
			return resolvePACOperand(left, rawURL, host) == resolvePACOperand(right, rawURL, host)
		}
		if op == "!==" || op == "!=" {
			return resolvePACOperand(left, rawURL, host) != resolvePACOperand(right, rawURL, host)
		}
	}

	if fn, args, ok := parseFuncCall(expr); ok {
		switch strings.ToLower(fn) {
		case "dnsdomainis":
			if len(args) == 2 {
				return strings.HasSuffix(resolvePACOperand(args[0], rawURL, host), strings.ToLower(resolvePACOperand(args[1], rawURL, host)))
			}
		case "localhostordomainis":
			if len(args) == 2 {
				hVal := resolvePACOperand(args[0], rawURL, host)
				dom := strings.ToLower(resolvePACOperand(args[1], rawURL, host))
				return hVal == dom || strings.HasPrefix(dom, hVal+".")
			}
		case "isplainhostname":
			if len(args) == 1 {
				return !strings.Contains(resolvePACOperand(args[0], rawURL, host), ".")
			}
		case "shexpmatch":
			if len(args) == 2 {
				return matchWildcard(resolvePACOperand(args[1], rawURL, host), resolvePACOperand(args[0], rawURL, host))
			}
		}
	}
	return false
}

func trimOuterParens(s string) string {
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		depth := 0
		inQ := byte(0)
		balanced := true
		for i := 0; i < len(s); i++ {
			ch := s[i]
			if inQ != 0 {
				if ch == '\\' {
					i++
					continue
				}
				if ch == inQ {
					inQ = 0
				}
				continue
			}
			if ch == '\'' || ch == '"' {
				inQ = ch
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 && i < len(s)-1 {
					balanced = false
					break
				}
			}
		}
		if !balanced || depth != 0 {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func splitTopLevel(s, sep string) []string {
	var out []string
	depth := 0
	inQ := byte(0)
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQ != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == inQ {
				inQ = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inQ = ch
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			depth--
			continue
		}
		if depth == 0 && strings.HasPrefix(s[i:], sep) {
			out = append(out, strings.TrimSpace(s[start:i]))
			i += len(sep) - 1
			start = i + 1
		}
	}
	if start == 0 {
		return nil
	}
	out = append(out, strings.TrimSpace(s[start:]))
	return out
}

func splitEqExpr(s string) (left, op, right string, ok bool) {
	depth := 0
	inQ := byte(0)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQ != 0 {
			if ch == '\\' {
				i++
				continue
			}
			if ch == inQ {
				inQ = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inQ = ch
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			depth--
			continue
		}
		if depth == 0 {
			for _, candidate := range []string{"===", "!==", "==", "!="} {
				if strings.HasPrefix(s[i:], candidate) {
					return strings.TrimSpace(s[:i]), candidate, strings.TrimSpace(s[i+len(candidate):]), true
				}
			}
		}
	}
	return "", "", "", false
}

func parseFuncCall(s string) (string, []string, bool) {
	open := strings.IndexByte(s, '(')
	if open <= 0 || !strings.HasSuffix(s, ")") {
		return "", nil, false
	}
	name := strings.TrimSpace(s[:open])
	inner := s[open+1 : len(s)-1]
	args := splitTopLevel(inner, ",")
	if args == nil && strings.TrimSpace(inner) != "" {
		args = []string{strings.TrimSpace(inner)}
	}
	return name, args, true
}

func resolvePACOperand(tok, rawURL, host string) string {
	t := strings.TrimSpace(tok)
	if len(t) >= 2 && ((t[0] == '"' && t[len(t)-1] == '"') || (t[0] == '\'' && t[len(t)-1] == '\'')) {
		return strings.ToLower(t[1 : len(t)-1])
	}
	if strings.EqualFold(t, "host") {
		return host
	}
	if strings.EqualFold(t, "url") {
		return strings.ToLower(rawURL)
	}
	return strings.ToLower(t)
}

func matchWildcard(pattern, value string) bool {
	if pattern == "" {
		return value == ""
	}
	matched, err := path.Match(strings.ToLower(pattern), strings.ToLower(value))
	return err == nil && matched
}

// ParsePACResult converts a PAC directive string (e.g. "PROXY 127.0.0.1:53200; DIRECT") to RouteTargets.
func ParsePACResult(result string) []RouteTarget {
	var out []RouteTarget
	for _, part := range strings.Split(result, ";") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		fields := strings.Fields(item)
		if len(fields) == 0 {
			continue
		}
		kind := strings.ToUpper(fields[0])
		switch kind {
		case "DIRECT":
			out = append(out, RouteTarget{Type: "DIRECT"})
		case "PROXY", "HTTP", "HTTPS":
			if len(fields) >= 2 {
				if addr := normalizeProxyAddr(fields[1]); addr != "" {
					out = append(out, RouteTarget{Type: "PROXY", Addr: addr})
				}
			}
		}
	}
	if len(out) == 0 {
		return []RouteTarget{{Type: "DIRECT"}}
	}
	return out
}

func normalizeProxyAddr(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	if s != "" && !strings.Contains(s, ":") {
		return s + ":80"
	}
	return ""
}

// Resolver caches OS proxy settings and live PAC rules cleanly without calling proxies recursively.
type Resolver struct {
	mu          sync.Mutex
	readConfig  func() SysProxyConfig
	cfg         SysProxyConfig
	cfgAt       time.Time
	pacURL      string
	pacRules    *PACRules
	pacAt       time.Time
	directHTTP  *http.Client
	configTTL   time.Duration
	pacCacheTTL time.Duration
}

// NewDefaultResolver returns a Resolver wired to ReadSystemProxy.
func NewDefaultResolver() *Resolver {
	return NewResolver(ReadSystemProxy)
}

// NewResolver builds a Resolver with an injectable proxy config reader (for tests).
func NewResolver(reader func() SysProxyConfig) *Resolver {
	if reader == nil {
		reader = ReadSystemProxy
	}
	return &Resolver{
		readConfig:  reader,
		configTTL:   3 * time.Second,
		pacCacheTTL: 5 * time.Second,
		directHTTP: &http.Client{
			Timeout: 2500 * time.Millisecond,
			Transport: &http.Transport{
				Proxy:               nil, // NEVER proxy PAC retrieval itself
				TLSHandshakeTimeout: 2 * time.Second,
			},
		},
	}
}

func (r *Resolver) currentConfig() SysProxyConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.cfgAt) > r.configTTL {
		r.cfg = r.readConfig()
		r.cfgAt = time.Now()
	}
	return r.cfg
}

func allowedPACURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return u.String(), true
	}
	if strings.EqualFold(u.Scheme, "http") {
		h := strings.ToLower(u.Hostname())
		if h == "127.0.0.1" || h == "localhost" || h == "::1" {
			return u.String(), true
		}
	}
	return "", false
}

func (r *Resolver) pacForURL(pacURL string) *PACRules {
	safeURL, ok := allowedPACURL(pacURL)
	if !ok {
		return nil
	}
	r.mu.Lock()
	if r.pacURL == safeURL && r.pacRules != nil && time.Since(r.pacAt) <= r.pacCacheTTL {
		rules := r.pacRules
		r.mu.Unlock()
		return rules
	}
	r.mu.Unlock()

	resp, err := r.directHTTP.Get(safeURL)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil
	}
	rules, err := ParsePAC(string(raw))
	if err != nil {
		return nil
	}

	r.mu.Lock()
	r.pacURL = safeURL
	r.pacRules = rules
	r.pacAt = time.Now()
	r.mu.Unlock()
	return rules
}

// Resolve computes the ordered proxy/direct hops for rawURL/host under OS settings.
func (r *Resolver) Resolve(rawURL, host string) []RouteTarget {
	h := normalizeHost(host)
	if h == "" {
		if u, err := url.Parse(rawURL); err == nil {
			h = normalizeHost(u.Hostname())
		}
	}
	if isLoopbackName(h) {
		return []RouteTarget{{Type: "DIRECT"}}
	}

	cfg := r.currentConfig()
	if cfg.AutoConfigURL != "" {
		if rules := r.pacForURL(cfg.AutoConfigURL); rules != nil {
			return ParsePACResult(rules.Evaluate(rawURL, h))
		}
		return []RouteTarget{{Type: "DIRECT"}}
	}

	if cfg.ProxyEnable && cfg.ProxyServer != "" {
		if matchesOverride(h, cfg.ProxyOverride) {
			return []RouteTarget{{Type: "DIRECT"}}
		}
		if addr := selectManualProxy(cfg.ProxyServer, rawURL); addr != "" {
			return []RouteTarget{{Type: "PROXY", Addr: addr}}
		}
	}
	return []RouteTarget{{Type: "DIRECT"}}
}

// HTTPProxyFunc provides an http.Transport Proxy function that honors env vars AND Windows PAC/Dagami rules.
func (r *Resolver) HTTPProxyFunc() func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if envProxy, err := http.ProxyFromEnvironment(req); envProxy != nil || err != nil {
			return envProxy, err
		}
		if req == nil || req.URL == nil {
			return nil, nil
		}
		routes := r.Resolve(req.URL.String(), req.URL.Hostname())
		for _, rt := range routes {
			if rt.Type == "DIRECT" {
				return nil, nil
			}
			if rt.Type == "PROXY" && rt.Addr != "" {
				return &url.URL{Scheme: "http", Host: rt.Addr}, nil
			}
		}
		return nil, nil
	}
}

func isLoopbackName(host string) bool {
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func matchesOverride(host, override string) bool {
	if override == "" {
		return false
	}
	for _, entry := range strings.FieldsFunc(override, func(r rune) bool { return r == ';' || r == ',' }) {
		pat := strings.ToLower(strings.TrimSpace(entry))
		if pat == "" {
			continue
		}
		if pat == "<local>" && !strings.Contains(host, ".") {
			return true
		}
		if strings.HasPrefix(pat, ".") {
			if strings.HasSuffix(host, pat) || host == pat[1:] {
				return true
			}
			continue
		}
		if matchWildcard(pat, host) {
			return true
		}
	}
	return false
}

func selectManualProxy(proxyServer, rawURL string) string {
	s := strings.TrimSpace(proxyServer)
	if !strings.Contains(s, "=") {
		return normalizeProxyAddr(s)
	}
	wantScheme := "https"
	if strings.HasPrefix(strings.ToLower(rawURL), "http://") {
		wantScheme = "http"
	}
	var fallback string
	for _, part := range strings.Split(s, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := normalizeProxyAddr(kv[1])
		if v == "" {
			continue
		}
		if k == wantScheme {
			return v
		}
		if fallback == "" && (k == "https" || k == "http") {
			fallback = v
		}
	}
	return fallback
}

func isLocalhostPAC(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return isLoopbackName(strings.ToLower(u.Hostname()))
}

// String formats RouteTarget for diagnostics.
func (rt RouteTarget) String() string {
	if rt.Type == "PROXY" {
		return fmt.Sprintf("PROXY %s", rt.Addr)
	}
	return "DIRECT"
}
