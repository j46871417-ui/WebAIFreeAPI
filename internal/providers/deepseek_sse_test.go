package providers

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestParseDeepSeekSSEFixesNonThinkingAndStatusLeak(t *testing.T) {
	stream := "" +
		"data: {\"response_message_id\": 77}\r\n\r\n" +
		"data: {\"o\":\"APPEND\",\"p\":\"response/fragments/0/content\",\"v\":\"Hello \"}\r\n\r\n" +
		"data: {\"p\":\"response/status\",\"o\":\"SET\",\"v\":\"WIP\"}\r\n\r\n" +
		"data: {\"v\":\"FINISHED\"}\r\n\r\n" +
		"data: {\"p\":\"response/fragments/0/content\",\"o\":\"APPEND\",\"v\":\"World\"}\r\n\r\n" +
		"data: {\"v\":\"!\"}\r\n\r\n"

	res, err := ParseDeepSeekSSE(context.Background(), io.NopCloser(strings.NewReader(stream)), false, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("ParseDeepSeekSSE failed: %v", err)
	}
	if res.Text != "Hello World!" {
		t.Fatalf("unexpected text (must not contain <think> or FINISHED): %q", res.Text)
	}
	if res.LastAssistantMessageID == nil || *res.LastAssistantMessageID != 77 {
		t.Fatalf("expected message id 77, got %v", res.LastAssistantMessageID)
	}
}

func TestParseDeepSeekSSEThinkingClosesCleanly(t *testing.T) {
	stream := "" +
		"data: {\"o\":\"APPEND\",\"p\":\"response/fragments/0/content\",\"v\":\"step 1\"}\n\n" +
		"data: {\"o\":\"APPEND\",\"p\":\"response/fragments/1/content\",\"v\":\"final answer\"}\n\n"

	res, err := ParseDeepSeekSSE(context.Background(), io.NopCloser(strings.NewReader(stream)), true, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("ParseDeepSeekSSE failed: %v", err)
	}
	want := "<think>\nstep 1\n</think>\n\nfinal answer"
	if res.Text != want {
		t.Fatalf("got %q want %q", res.Text, want)
	}
}
