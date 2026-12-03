package netproxy

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const sampleDagamiPAC = `
function FindProxyForURL(url, host) {
  host = host.toLowerCase();
  if (host.charAt(host.length - 1) === '.') host = host.slice(0, -1);
  if (host === "accounts.google.com" || dnsDomainIs(host, ".accounts.google.com")) return "PROXY %s";
  if (host === "accounts.google.ru" || dnsDomainIs(host, ".accounts.google.ru")) return "PROXY %s";
  if (host === "chat.deepseek.com") return "DIRECT";
  return "DIRECT";
}
`

func TestParseAndEvaluateDagamiPAC(t *testing.T) {
	script := fmt.Sprintf(sampleDagamiPAC, "127.0.0.1:53200", "127.0.0.1:53200")
	rules, err := ParsePAC(script)
	if err != nil {
		t.Fatalf("ParsePAC failed: %v", err)
	}
	if got := rules.Evaluate("https://accounts.google.ru/accounts/SetSID", "accounts.google.ru"); got != "PROXY 127.0.0.1:53200" {
		t.Fatalf("expected PROXY for accounts.google.ru, got %q", got)
	}
	if got := rules.Evaluate("https://sub.accounts.google.com/", "sub.accounts.google.com"); got != "PROXY 127.0.0.1:53200" {
		t.Fatalf("expected PROXY for subdomain, got %q", got)
	}
	if got := rules.Evaluate("https://chat.deepseek.com/", "chat.deepseek.com"); got != "DIRECT" {
		t.Fatalf("expected DIRECT for deepseek, got %q", got)
	}
}

func TestCoopProxyPreservesWorkingProxyAndFallsBackOnDagami403(t *testing.T) {
	// Target HTTPS server acting as remote destination (direct reachability).
	targetSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "TARGET_OK:"+r.URL.Path)
	}))
	defer targetSrv.Close()
	targetAddr := strings.TrimPrefix(targetSrv.URL, "https://")

	// Mock Dagami upstream proxy:
	// - rejects host "accounts.google.ru" with HTTP 502 + X-Dagami-Failure-Phase: upstream-CONNECT + X-Dagami-Upstream-Status: 403
	// - allows host "accounts.google.com" (and tunnels to targetSrv)
	var allowedProxyHits atomic.Int32
	var rejectedProxyHits atomic.Int32

	dagamiLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock dagami: %v", err)
	}
	defer dagamiLn.Close()

	go func() {
		for {
			c, err := dagamiLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				if strings.HasPrefix(req.Host, "accounts.google.ru:") {
					rejectedProxyHits.Add(1)
					_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nX-Dagami-Failure-Phase: upstream-CONNECT\r\nX-Dagami-Upstream-Status: 403\r\nContent-Length: 7\r\nConnection: close\r\n\r\nRefused")
					return
				}
				allowedProxyHits.Add(1)
				up, err := net.Dial("tcp", targetAddr)
				if err != nil {
					_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n")
					return
				}
				_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
				relayStreams(&bufferedConn{Conn: conn, r: br}, up)
			}(c)
		}
	}()

	dagamiAddr := dagamiLn.Addr().String()
	pacSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `
function FindProxyForURL(url, host) {
  if (host === "accounts.google.com" || host === "accounts.google.ru") return "PROXY %s";
  return "DIRECT";
}
`, dagamiAddr)
	}))
	defer pacSrv.Close()

	resolver := NewResolver(func() SysProxyConfig {
		return SysProxyConfig{AutoConfigURL: pacSrv.URL + "/dagami-selective.pac"}
	})

	var logs []string
	coop, err := StartCoopProxy(resolver, func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	})
	if err != nil {
		t.Fatalf("StartCoopProxy failed: %v", err)
	}
	defer coop.Close()

	// 1) Host allowed by Dagami MUST still go through Dagami (preserving proxy routing).
	conn1, err := net.Dial("tcp", coop.Addr())
	if err != nil {
		t.Fatalf("dial coop 1: %v", err)
	}
	_, _ = io.WriteString(conn1, "CONNECT accounts.google.com:443 HTTP/1.1\r\nHost: accounts.google.com:443\r\n\r\n")
	br1 := bufio.NewReader(conn1)
	resp1, err := http.ReadResponse(br1, &http.Request{Method: http.MethodConnect})
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("expected 200 CONNECT via dagami for accounts.google.com, got err=%v resp=%v", err, resp1)
	}
	tls1 := tls.Client(&bufferedConn{Conn: conn1, r: br1}, &tls.Config{InsecureSkipVerify: true})
	_, _ = io.WriteString(tls1, "GET /ok HTTP/1.1\r\nHost: accounts.google.com\r\nConnection: close\r\n\r\n")
	out1, _ := io.ReadAll(tls1)
	_ = tls1.Close()
	if !strings.Contains(string(out1), "TARGET_OK:/ok") {
		t.Fatalf("unexpected tunnel output: %q", string(out1))
	}
	if allowedProxyHits.Load() != 1 {
		t.Fatalf("expected Dagami proxy to handle accounts.google.com, hits=%d", allowedProxyHits.Load())
	}

	// 2) Host rejected by Dagami with 502 upstream-CONNECT / 403 MUST fall back automatically to DIRECT.
	coop.dialDirectFn = func(target string) (net.Conn, error) {
		if strings.HasPrefix(target, "accounts.google.ru:") {
			return net.Dial("tcp", targetAddr)
		}
		return dialDirect(target)
	}

	conn2, err := net.Dial("tcp", coop.Addr())
	if err != nil {
		t.Fatalf("dial coop 2: %v", err)
	}
	_, _ = io.WriteString(conn2, "CONNECT accounts.google.ru:443 HTTP/1.1\r\nHost: accounts.google.ru:443\r\n\r\n")
	br2 := bufio.NewReader(conn2)
	resp2, err := http.ReadResponse(br2, &http.Request{Method: http.MethodConnect})
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("expected 200 fallback CONNECT for accounts.google.ru, got err=%v resp=%v", err, resp2)
	}
	tls2 := tls.Client(&bufferedConn{Conn: conn2, r: br2}, &tls.Config{InsecureSkipVerify: true})
	_, _ = io.WriteString(tls2, "GET /accounts/SetSID HTTP/1.1\r\nHost: accounts.google.ru\r\nConnection: close\r\n\r\n")
	out2, _ := io.ReadAll(tls2)
	_ = tls2.Close()
	if !strings.Contains(string(out2), "TARGET_OK:/accounts/SetSID") {
		t.Fatalf("unexpected fallback tunnel output: %q", string(out2))
	}
	if rejectedProxyHits.Load() != 1 {
		t.Fatalf("expected CoopProxy to try Dagami proxy FIRST before falling back, hits=%d", rejectedProxyHits.Load())
	}
	if len(logs) == 0 {
		t.Fatal("expected fallback log entry")
	}

	// Second call to accounts.google.ru uses cached fallback (does not hit rejected proxy again within TTL).
	conn3, err := net.Dial("tcp", coop.Addr())
	if err != nil {
		t.Fatalf("dial coop 3: %v", err)
	}
	_, _ = io.WriteString(conn3, "CONNECT accounts.google.ru:443 HTTP/1.1\r\nHost: accounts.google.ru:443\r\n\r\n")
	br3 := bufio.NewReader(conn3)
	resp3, err := http.ReadResponse(br3, &http.Request{Method: http.MethodConnect})
	if err != nil || resp3.StatusCode != 200 {
		t.Fatalf("expected cached direct fallback 200, got err=%v resp=%v", err, resp3)
	}
	_ = conn3.Close()
	if rejectedProxyHits.Load() != 1 {
		t.Fatalf("expected cached fallback to skip rejected proxy temporarily, hits=%d", rejectedProxyHits.Load())
	}

	if shouldFallbackDirect(407, http.Header{}) {
		t.Fatal("must NOT silently bypass 407 Proxy Authentication Required")
	}
}
