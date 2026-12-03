package netproxy

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"webaifree.local/v2/internal/security"
)

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.r.Read(p)
}

// CoopProxy is a loopback-only HTTP/CONNECT proxy bridge used by WebAIFreeAPI's isolated browser.
// It honors active OS PAC/Dagami rules first and automatically falls back to DIRECT only when an
// upstream proxy rejects a CONNECT target with a policy/ACL error (e.g. HTTP 502 + X-Dagami-Upstream-Status: 403).
type CoopProxy struct {
	listener     net.Listener
	resolver     *Resolver
	logf         func(string, ...any)
	dialDirectFn func(target string) (net.Conn, error)

	mu            sync.Mutex
	closed        bool
	fallbackUntil map[string]time.Time
	loggedNotes   map[string]time.Time
	wg            sync.WaitGroup
}

// StartCoopProxy starts a Cooperative Proxy Bridge bound strictly to 127.0.0.1:0.
func StartCoopProxy(resolver *Resolver, logf func(string, ...any)) (*CoopProxy, error) {
	if resolver == nil {
		resolver = NewDefaultResolver()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	cp := &CoopProxy{
		listener:      ln,
		resolver:      resolver,
		logf:          logf,
		dialDirectFn:  dialDirect,
		fallbackUntil: make(map[string]time.Time),
		loggedNotes:   make(map[string]time.Time),
	}
	cp.wg.Add(1)
	go cp.acceptLoop()
	return cp, nil
}

// Addr returns the listening host:port (e.g. "127.0.0.1:54321").
func (c *CoopProxy) Addr() string {
	if c == nil || c.listener == nil {
		return ""
	}
	return c.listener.Addr().String()
}

// Close shuts down the cooperative proxy listener and waits for active accept loop exit.
func (c *CoopProxy) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	err := c.listener.Close()
	c.wg.Wait()
	return err
}

func (c *CoopProxy) acceptLoop() {
	defer c.wg.Done()
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			return
		}
		if runtime.GOOS != "darwin" {
			if !security.IsCurrentUserLoopback(conn.RemoteAddr().String(), conn.LocalAddr().String()) {
				_ = conn.Close()
				continue
			}
		} else {
			if !isLoopbackEndpoint(conn.RemoteAddr().String()) {
				_ = conn.Close()
				continue
			}
		}
		c.wg.Add(1)
		go func(nc net.Conn) {
			defer c.wg.Done()
			c.serveConn(nc)
		}(conn)
	}
}

func isLoopbackEndpoint(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func (c *CoopProxy) serveConn(clientConn net.Conn) {
	defer clientConn.Close()
	br := bufio.NewReaderSize(clientConn, 32*1024)

	for {
		_ = clientConn.SetReadDeadline(time.Now().Add(60 * time.Second))
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		_ = clientConn.SetReadDeadline(time.Time{})

		if req.Method == http.MethodConnect {
			c.handleConnect(clientConn, br, req)
			return
		}

		keepAlive := c.handleHTTP(clientConn, req)
		if !keepAlive || req.Close {
			return
		}
	}
}

func (c *CoopProxy) shouldTryDirectFirst(proxyAddr, host string) bool {
	key := proxyAddr + "|" + strings.ToLower(host)
	c.mu.Lock()
	until, ok := c.fallbackUntil[key]
	if ok && time.Now().After(until) {
		delete(c.fallbackUntil, key)
		ok = false
	}
	c.mu.Unlock()
	return ok
}

func (c *CoopProxy) markFallback(proxyAddr, host string, ttl time.Duration) {
	key := proxyAddr + "|" + strings.ToLower(host)
	now := time.Now()
	c.mu.Lock()
	c.fallbackUntil[key] = now.Add(ttl)
	lastLog, logged := c.loggedNotes[key]
	shouldLog := !logged || now.Sub(lastLog) > ttl
	if shouldLog {
		c.loggedNotes[key] = now
	}
	c.mu.Unlock()
	if shouldLog && c.logf != nil {
		c.logf("прокси %s отклонил CONNECT к %s (upstream 403/502); выполнен автоматический direct-переход", proxyAddr, host)
	}
}

func shouldFallbackDirect(status int, header http.Header) bool {
	if status == http.StatusProxyAuthRequired {
		return false
	}
	if status == http.StatusForbidden || status == http.StatusUnavailableForLegalReasons {
		return true
	}
	if status == http.StatusBadGateway {
		upStatus := strings.TrimSpace(header.Get("X-Dagami-Upstream-Status"))
		phase := strings.TrimSpace(header.Get("X-Dagami-Failure-Phase"))
		if upStatus == "403" || upStatus == "451" {
			return true
		}
		if strings.EqualFold(phase, "upstream-CONNECT") || strings.EqualFold(phase, "upstream-connect") {
			return upStatus != "407"
		}
	}
	return false
}

func (c *CoopProxy) handleConnect(clientConn net.Conn, clientReader *bufio.Reader, req *http.Request) {
	target := strings.TrimSpace(req.Host)
	if target == "" {
		target = strings.TrimSpace(req.RequestURI)
	}
	if target == "" {
		writeSimpleProxyError(clientConn, http.StatusBadRequest, "Missing CONNECT target")
		return
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(strings.Trim(target, "[]"), "443")
	}
	if target == c.Addr() {
		writeSimpleProxyError(clientConn, http.StatusForbidden, "Loopback recursion rejected")
		return
	}

	host := normalizeHost(target)
	routes := c.resolver.Resolve("https://"+host, host)

	directDial := c.dialDirectFn
	if directDial == nil {
		directDial = dialDirect
	}

	for _, rt := range routes {
		if rt.Type == "DIRECT" {
			upConn, err := directDial(target)
			if err != nil {
				continue
			}
			_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n")
			relayStreams(&bufferedConn{Conn: clientConn, r: clientReader}, upConn)
			return
		}

		if rt.Type == "PROXY" && rt.Addr != "" && rt.Addr != c.Addr() {
			if c.shouldTryDirectFirst(rt.Addr, host) {
				if directConn, err := directDial(target); err == nil {
					_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n")
					relayStreams(&bufferedConn{Conn: clientConn, r: clientReader}, directConn)
					return
				}
			}

			upConn, err := net.DialTimeout("tcp", rt.Addr, 5*time.Second)
			if err != nil {
				if isLoopbackEndpoint(rt.Addr) {
					if directConn, dErr := directDial(target); dErr == nil {
						_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n")
						relayStreams(&bufferedConn{Conn: clientConn, r: clientReader}, directConn)
						return
					}
				}
				continue
			}

			connectLine := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
			_ = upConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, wErr := io.WriteString(upConn, connectLine)
			_ = upConn.SetWriteDeadline(time.Time{})
			if wErr != nil {
				_ = upConn.Close()
				continue
			}

			_ = upConn.SetReadDeadline(time.Now().Add(15 * time.Second))
			upReader := bufio.NewReaderSize(upConn, 32*1024)
			resp, rErr := http.ReadResponse(upReader, req)
			_ = upConn.SetReadDeadline(time.Time{})
			if rErr != nil {
				_ = upConn.Close()
				continue
			}

			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n")
				relayStreams(&bufferedConn{Conn: clientConn, r: clientReader}, &bufferedConn{Conn: upConn, r: upReader})
				return
			}

			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			_ = upConn.Close()

			if shouldFallbackDirect(resp.StatusCode, resp.Header) {
				if directConn, dErr := directDial(target); dErr == nil {
					c.markFallback(rt.Addr, host, 2*time.Minute)
					_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection established\r\n\r\n")
					relayStreams(&bufferedConn{Conn: clientConn, r: clientReader}, directConn)
					return
				}
			}

			resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			resp.ContentLength = int64(len(bodyBytes))
			resp.Close = true
			_ = resp.Write(clientConn)
			return
		}
	}

	writeSimpleProxyError(clientConn, http.StatusBadGateway, "All proxy and direct routes failed for "+host)
}

func (c *CoopProxy) handleHTTP(clientConn net.Conn, req *http.Request) bool {
	if !req.URL.IsAbs() {
		req.URL.Scheme = "http"
		req.URL.Host = req.Host
	}
	host := normalizeHost(req.URL.Hostname())
	routes := c.resolver.Resolve(req.URL.String(), host)

	reqBody, _ := io.ReadAll(io.LimitReader(req.Body, 4*1024*1024))
	_ = req.Body.Close()

	sendVia := func(proxyAddr string) (*http.Response, error) {
		clone := req.Clone(context.Background())
		clone.RequestURI = ""
		clone.Body = io.NopCloser(bytes.NewReader(reqBody))
		clone.ContentLength = int64(len(reqBody))
		removeHopHeaders(clone.Header)
		tr := &http.Transport{
			DisableKeepAlives: true,
		}
		if proxyAddr != "" {
			tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr})
		}
		defer tr.CloseIdleConnections()
		client := &http.Client{
			Timeout:   30 * time.Second,
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		return client.Do(clone)
	}

	for _, rt := range routes {
		var resp *http.Response
		var err error
		if rt.Type == "DIRECT" {
			resp, err = sendVia("")
		} else if rt.Type == "PROXY" && rt.Addr != "" && rt.Addr != c.Addr() {
			if c.shouldTryDirectFirst(rt.Addr, host) {
				if dResp, dErr := sendVia(""); dErr == nil {
					_ = dResp.Write(clientConn)
					_ = dResp.Body.Close()
					return false
				}
			}
			resp, err = sendVia(rt.Addr)
			if err == nil && shouldFallbackDirect(resp.StatusCode, resp.Header) {
				if dResp, dErr := sendVia(""); dErr == nil {
					_ = resp.Body.Close()
					c.markFallback(rt.Addr, host, 2*time.Minute)
					_ = dResp.Write(clientConn)
					_ = dResp.Body.Close()
					return false
				}
			}
			if err != nil && isLoopbackEndpoint(rt.Addr) {
				resp, err = sendVia("")
			}
		} else {
			continue
		}

		if err == nil && resp != nil {
			_ = resp.Write(clientConn)
			_ = resp.Body.Close()
			return false
		}
	}

	writeSimpleProxyError(clientConn, http.StatusBadGateway, "Upstream HTTP request failed")
	return false
}

func dialDirect(target string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 12 * time.Second}
	return dialer.Dial("tcp", target)
}

func relayStreams(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(b, a)
	go cp(a, b)
	<-done
	_ = a.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_ = b.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	<-done
}

func removeHopHeaders(h http.Header) {
	for _, k := range []string{
		"Proxy-Connection",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Connection",
		"Keep-Alive",
		"TE",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
	} {
		h.Del(k)
	}
}

func writeSimpleProxyError(w io.Writer, code int, msg string) {
	body := msg + "\n"
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, http.StatusText(code), len(body), body)
}
