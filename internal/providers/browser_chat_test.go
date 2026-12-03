package providers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTurnDriver struct {
	mu          sync.Mutex
	reads       []DomState
	readIdx     int
	openCount   int
	filled      string
	stopCalled  bool
	failSelect  bool
	blockSubmit chan struct{}
}

func (f *fakeTurnDriver) OpenNewChat(ctx context.Context) error {
	f.mu.Lock()
	f.openCount++
	f.mu.Unlock()
	return nil
}

func (f *fakeTurnDriver) Read(ctx context.Context) (DomState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readIdx >= len(f.reads) {
		return f.reads[len(f.reads)-1], nil
	}
	st := f.reads[f.readIdx]
	f.readIdx++
	return st, nil
}

func (f *fakeTurnDriver) SelectModel(ctx context.Context, modelID string) (string, error) {
	if f.failSelect {
		return "", NewError(ErrModelUnavailable, nil)
	}
	if modelID == "" {
		return "chatgpt-web", nil
	}
	return modelID, nil
}

func (f *fakeTurnDriver) FillPrompt(ctx context.Context, prompt string) error {
	f.mu.Lock()
	f.filled = prompt
	f.mu.Unlock()
	return nil
}

func (f *fakeTurnDriver) Submit(ctx context.Context) error {
	if f.blockSubmit != nil {
		select {
		case <-f.blockSubmit:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (f *fakeTurnDriver) Stop(ctx context.Context) error {
	f.mu.Lock()
	f.stopCalled = true
	f.mu.Unlock()
	return nil
}

func TestRunBrowserTurnMonotonicAndGuards(t *testing.T) {
	cfg := TurnConfig{
		Timeout:      2 * time.Second,
		ReadyTimeout: 500 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
		Settle:       10 * time.Millisecond,
	}

	t.Run("streams monotonic deltas and waits for stop disappear", func(t *testing.T) {
		drv := &fakeTurnDriver{
			reads: []DomState{
				{Composer: true, Messages: []string{"old answer"}}, // ready check
				{Composer: true, Messages: []string{"old answer"}}, // initialCount=1
				{Composer: true, Messages: []string{"old answer", "Hel"}, Generating: true},
				{Composer: true, Messages: []string{"old answer", "Hello!"}, Generating: true},
				{Composer: true, Messages: []string{"old answer", "Hello!"}, Generating: false},
				{Composer: true, Messages: []string{"old answer", "Hello!"}, Generating: false},
			},
		}
		var deltas []string
		res, err := RunBrowserTurn(context.Background(), drv, ChatRequest{
			Model:  "chatgpt-web",
			Prompt: "hi",
		}, func(d string) {
			deltas = append(deltas, d)
		}, cfg)
		if err != nil {
			t.Fatalf("RunBrowserTurn failed: %v", err)
		}
		if res.Text != "Hello!" || strings.Join(deltas, "") != "Hello!" {
			t.Fatalf("unexpected output: text=%q deltas=%v", res.Text, deltas)
		}
	})

	t.Run("detects stream revision instead of duplicating text", func(t *testing.T) {
		drv := &fakeTurnDriver{
			reads: []DomState{
				{Composer: true},
				{Composer: true},
				{Composer: true, Messages: []string{"First draft"}, Generating: true},
				{Composer: true, Messages: []string{"Rewritten draft"}, Generating: false},
			},
		}
		_, err := RunBrowserTurn(context.Background(), drv, ChatRequest{Prompt: "test"}, func(string) {}, cfg)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Code != ErrStreamRevised {
			t.Fatalf("expected ErrStreamRevised, got %v", err)
		}
	})

	t.Run("no silent model substitution", func(t *testing.T) {
		drv := &fakeTurnDriver{
			reads:      []DomState{{Composer: true}},
			failSelect: true,
		}
		_, err := RunBrowserTurn(context.Background(), drv, ChatRequest{Model: "nonexistent", Prompt: "test"}, nil, cfg)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Code != ErrModelUnavailable {
			t.Fatalf("expected ErrModelUnavailable, got %v", err)
		}
	})

	t.Run("cancelling queued caller leaves active caller intact", func(t *testing.T) {
		q := &SerializedTurnQueue{}
		rel1, err := q.Acquire(context.Background())
		if err != nil {
			t.Fatalf("first acquire: %v", err)
		}

		ctx2, cancel2 := context.WithCancel(context.Background())
		res2 := make(chan error, 1)
		go func() {
			rel, err := q.Acquire(ctx2)
			if rel != nil {
				rel()
			}
			res2 <- err
		}()
		time.Sleep(15 * time.Millisecond)
		cancel2()
		if err := <-res2; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for queued waiter, got %v", err)
		}

		// Queue must still serve a third caller cleanly after first releases.
		rel1()
		rel3, err := q.Acquire(context.Background())
		if err != nil {
			t.Fatalf("third acquire failed: %v", err)
		}
		rel3()
	})
}
