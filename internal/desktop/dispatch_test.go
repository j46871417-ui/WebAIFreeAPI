package desktop

import (
	"sync/atomic"
	"testing"
)

func TestDispatchQueueBoundsAndCloseSafety(t *testing.T) {
	var q dispatchQueue
	var count atomic.Int32

	// Only first push returns true (coalesced wakeup).
	if !q.push(func() { count.Add(1) }) {
		t.Fatalf("expected first push to trigger wakeup")
	}
	for i := 0; i < 150; i++ {
		if q.push(func() { count.Add(1) }) {
			t.Fatalf("expected coalesced push to return false while wakeup pending")
		}
	}
	q.drain()
	if count.Load() != 128 {
		t.Fatalf("expected bounded 128 jobs drained, got %d", count.Load())
	}

	q.close()
	if q.push(func() { count.Add(1) }) {
		t.Fatalf("expected push after close to be rejected")
	}
	q.drain()
	if count.Load() != 128 {
		t.Fatalf("expected no jobs executed after close")
	}
}
