package cdp

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func acceptKey(key string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, key+wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func readClientFrame(r *bufio.Reader) (opcode byte, payload []byte, err error) {
	var head [2]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	opcode = head[0] & 0x0f
	masked := (head[1] & 0x80) != 0
	length := uint64(head[1] & 0x7f)
	if length == 126 {
		var ext [2]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload = make([]byte, int(length))
	if length > 0 {
		if _, err = io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return opcode, payload, nil
}

func writeServerFrame(w io.Writer, fin bool, opcode byte, payload []byte) error {
	var first byte = opcode
	if fin {
		first |= 0x80
	}
	head := []byte{first}
	n := len(payload)
	switch {
	case n <= 125:
		head = append(head, byte(n))
	case n <= 65535:
		head = append(head, 126, byte(n>>8), byte(n))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		head = append(head, 127)
		head = append(head, b[:]...)
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	if n > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func TestWebSocketFramingAndCDPSession(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	runtimeEnableSeen := false
	serverDone := make(chan error, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil {
			serverDone <- err
			return
		}
		key := req.Header.Get("Sec-WebSocket-Key")
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+acceptKey(key)+"\r\n\r\n")

		// Send an unsolicited ping and fragmented greeting first.
		_ = writeServerFrame(conn, true, 0x9, []byte("ping"))

		for {
			op, data, err := readClientFrame(br)
			if err != nil {
				serverDone <- nil
				return
			}
			if op == 0x8 {
				serverDone <- nil
				return
			}
			if op == 0xA { // Pong
				continue
			}
			var rpc rpcRequest
			if err := json.Unmarshal(data, &rpc); err != nil {
				continue
			}
			if rpc.Method == "Runtime.enable" || rpc.Method == "Console.enable" {
				runtimeEnableSeen = true
			}
			switch rpc.Method {
			case "Runtime.evaluate":
				// Reply using a 2-fragment text frame.
				resp, _ := json.Marshal(map[string]any{
					"id": rpc.ID,
					"result": map[string]any{
						"result": map[string]any{
							"type":  "string",
							"value": strings.Repeat("A", 300),
						},
					},
				})
				mid := len(resp) / 2
				_ = writeServerFrame(conn, false, 0x1, resp[:mid])
				_ = writeServerFrame(conn, true, 0x0, resp[mid:])
			case "Runtime.addBinding":
				resp, _ := json.Marshal(map[string]any{"id": rpc.ID, "result": map[string]any{}})
				_ = writeServerFrame(conn, true, 0x1, resp)
				evt, _ := json.Marshal(map[string]any{
					"method": "Runtime.bindingCalled",
					"params": map[string]any{
						"name":    "__stream_cb",
						"payload": `{"delta":"hello"}`,
					},
				})
				_ = writeServerFrame(conn, true, 0x1, evt)
			default:
				resp, _ := json.Marshal(map[string]any{"id": rpc.ID, "result": map[string]any{}})
				_ = writeServerFrame(conn, true, 0x1, resp)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := DialSession(ctx, "ws://"+ln.Addr().String()+"/devtools/browser/test")
	if err != nil {
		t.Fatalf("DialSession: %v", err)
	}
	defer sess.Close()

	var evalOut string
	if err := sess.Evaluate(ctx, "1+1", false, &evalOut); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(evalOut) != 300 {
		t.Fatalf("expected 300-byte fragmented response, got %d", len(evalOut))
	}

	gotBinding := make(chan string, 1)
	unsub, err := sess.AddBinding(ctx, "__stream_cb", func(payload string) {
		gotBinding <- payload
	})
	if err != nil {
		t.Fatalf("AddBinding: %v", err)
	}
	defer unsub()

	select {
	case p := <-gotBinding:
		if p != `{"delta":"hello"}` {
			t.Fatalf("unexpected binding payload: %s", p)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for Runtime.bindingCalled")
	}

	if err := sess.InsertText(ctx, "line1\nline2"); err != nil {
		t.Fatalf("InsertText: %v", err)
	}

	sess.Close()
	<-serverDone
	if runtimeEnableSeen {
		t.Fatalf("stealth invariant violated: Runtime.enable or Console.enable was called")
	}
}

func TestFetchDevToolsWSURL(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"webSocketDebuggerUrl":"ws://127.0.0.1:59123/devtools/browser/abc"}`)
	}))
	defer good.Close()

	if got := fetchDevToolsWSURLFromBase(context.Background(), good.URL); got != "ws://127.0.0.1:59123/devtools/browser/abc" {
		t.Fatalf("expected valid loopback ws url, got %q", got)
	}

	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"webSocketDebuggerUrl":"ws://evil.example/devtools/browser/abc"}`)
	}))
	defer evil.Close()

	if got := fetchDevToolsWSURLFromBase(context.Background(), evil.URL); got != "" {
		t.Fatalf("expected non-loopback ws url to be rejected, got %q", got)
	}
}

func TestLaunchBrowserHeadlessHost(t *testing.T) {
	if len(DiscoverBrowsers()) == 0 {
		t.Skip("no Chromium-family browser installed on host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	proc, err := LaunchBrowser(ctx, LaunchOptions{
		ProfileDir:       t.TempDir(),
		Headless:         true,
		DisableCoopProxy: true,
		InitialURL:       "about:blank",
	})
	if err != nil {
		t.Fatalf("LaunchBrowser headless failed: %v", err)
	}
	defer proc.Close()

	_, sid, err := proc.Session.AttachFirstPage(ctx)
	if err != nil {
		t.Fatalf("AttachFirstPage: %v", err)
	}
	proc.Session.SetDefaultSession(sid)

	var sum int
	if err := proc.Session.Evaluate(ctx, "1 + 2", false, &sum); err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if sum != 3 {
		t.Fatalf("expected 3, got %d", sum)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("proc.Close: %v", err)
	}
}
