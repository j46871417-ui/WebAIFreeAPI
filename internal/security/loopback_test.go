package security

import (
	"net"
	"testing"
)

func TestIsCurrentUserLoopback(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	done := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			done <- c
		}
	}()

	client, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()

	serverConn := <-done
	defer serverConn.Close()

	if !IsCurrentUserLoopback(serverConn.RemoteAddr().String(), serverConn.LocalAddr().String()) {
		t.Fatalf("expected current user loopback connection to be accepted (remote=%s local=%s)", serverConn.RemoteAddr(), serverConn.LocalAddr())
	}

	if IsCurrentUserLoopback("8.8.8.8:443", serverConn.LocalAddr().String()) {
		t.Fatalf("expected non-loopback address to be rejected")
	}
	if IsCurrentUserLoopback("127.0.0.1:1", serverConn.LocalAddr().String()) {
		t.Fatalf("expected unmatched loopback port to be rejected")
	}
}
