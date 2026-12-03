package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// DeepSeekSSEResult holds extracted output and message ID from a DeepSeek completion stream.
type DeepSeekSSEResult struct {
	LastAssistantMessageID *int64
	Text                   string
}

type sseState struct {
	activePath   string
	thinkStarted bool
	thinkEnded   bool
	messageID    *int64
	cachedText   map[string]string
}

// ParseDeepSeekSSE parses DeepSeek's JSON-patch / response SSE stream with idle timeout and path tracking.
func ParseDeepSeekSSE(ctx context.Context, r io.ReadCloser, thinkingEnabled bool, chunkTimeout time.Duration, onText func(string)) (DeepSeekSSEResult, error) {
	if chunkTimeout <= 0 {
		chunkTimeout = 90 * time.Second
	}
	type chunk struct {
		data []byte
		err  error
	}
	ch := make(chan chunk, 8)
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case ch <- chunk{data: cp}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case ch <- chunk{err: err}:
				case <-ctx.Done():
				}
				return
			}
		}
	}()

	state := &sseState{cachedText: make(map[string]string)}
	var rawBuf strings.Builder
	var fullText strings.Builder
	eventCount := 0

	processFrame := func(raw string) error {
		eventName, data := parseRawSSEEvent(raw)
		if data == "" || data == "[DONE]" {
			return nil
		}
		eventCount++
		var payload any
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return nil
		}
		if errMsg := extractDeepSeekStreamError(payload); errMsg != "" {
			return &ProviderError{Code: ErrUpstreamFailure, Message: "DeepSeek stream error: " + errMsg}
		}
		delta := state.extractDelta(payload, "$", eventName, thinkingEnabled)
		if delta != "" {
			fullText.WriteString(delta)
			if onText != nil {
				onText(delta)
			}
		}
		return nil
	}

	timer := time.NewTimer(chunkTimeout)
	defer timer.Stop()

	for {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(chunkTimeout)

		select {
		case <-ctx.Done():
			_ = r.Close()
			return DeepSeekSSEResult{}, ctx.Err()
		case <-timer.C:
			_ = r.Close()
			return DeepSeekSSEResult{}, NewError(ErrGenerationTimeout, errors.New("DeepSeek stream stalled"))
		case item := <-ch:
			if len(item.data) > 0 {
				rawBuf.Write(item.data)
				for {
					s := rawBuf.String()
					idx, sepLen := findSSEBoundary(s)
					if idx < 0 {
						break
					}
					frame := s[:idx]
					rest := s[idx+sepLen:]
					rawBuf.Reset()
					rawBuf.WriteString(rest)
					if err := processFrame(frame); err != nil {
						return DeepSeekSSEResult{}, err
					}
				}
			}
			if item.err != nil {
				if !errors.Is(item.err, io.EOF) {
					return DeepSeekSSEResult{}, item.err
				}
				if rem := strings.TrimSpace(rawBuf.String()); rem != "" {
					if err := processFrame(rem); err != nil {
						return DeepSeekSSEResult{}, err
					}
				}
				if state.thinkStarted && !state.thinkEnded {
					state.thinkEnded = true
					closeTag := "\n</think>\n\n"
					fullText.WriteString(closeTag)
					if onText != nil {
						onText(closeTag)
					}
				}
				if fullText.Len() == 0 {
					return DeepSeekSSEResult{}, NewError(ErrEmptyResponse, fmt.Errorf("empty stream (%d events)", eventCount))
				}
				return DeepSeekSSEResult{
					LastAssistantMessageID: state.messageID,
					Text:                   fullText.String(),
				}, nil
			}
		}
	}
}

func findSSEBoundary(s string) (int, int) {
	iLF := strings.Index(s, "\n\n")
	iCRLF := strings.Index(s, "\r\n\r\n")
	if iLF < 0 && iCRLF < 0 {
		return -1, 0
	}
	if iCRLF >= 0 && (iLF < 0 || iCRLF < iLF) {
		return iCRLF, 4
	}
	return iLF, 2
}

func parseRawSSEEvent(raw string) (string, string) {
	var eventName string
	var dataLines []string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[6:])
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimLeft(line[5:], " \t"))
		}
	}
	return eventName, strings.Join(dataLines, "\n")
}

func extractDeepSeekStreamError(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if errVal, exists := m["error"]; exists && errVal != nil {
		if em, ok := errVal.(map[string]any); ok {
			if msg, ok := em["message"].(string); ok && msg != "" {
				return msg
			}
		}
		return fmt.Sprint(errVal)
	}
	var code float64
	hasCode := false
	if c, ok := m["code"].(float64); ok {
		code, hasCode = c, true
	} else if data, ok := m["data"].(map[string]any); ok {
		if c, ok := data["biz_code"].(float64); ok {
			code, hasCode = c, true
		}
	}
	if hasCode && code != 0 {
		for _, k := range []string{"message", "msg"} {
			if msg, ok := m[k].(string); ok && msg != "" {
				return fmt.Sprintf("%s (code=%.0f)", msg, code)
			}
		}
		return fmt.Sprintf("upstream code %.0f", code)
	}
	return ""
}

func (s *sseState) extractDelta(v any, path, eventName string, thinkingEnabled bool) string {
	if v == nil {
		return ""
	}
	switch node := v.(type) {
	case []any:
		var out strings.Builder
		for i, item := range node {
			out.WriteString(s.extractDelta(item, fmt.Sprintf("%s.%d", path, i), eventName, thinkingEnabled))
		}
		return out.String()
	case map[string]any:
		for _, idKey := range []string{"response_message_id", "message_id"} {
			if num, ok := node[idKey].(float64); ok {
				id := int64(num)
				s.messageID = &id
			}
		}
		if num, ok := node["id"].(float64); ok {
			if role, _ := node["role"].(string); role == "ASSISTANT" {
				id := int64(num)
				s.messageID = &id
			}
		}

		// Track JSON-patch path p when present so shorthand {"v":"..."} stays scoped.
		if p, ok := node["p"].(string); ok {
			s.activePath = p
		}

		if path == "$" && len(node) == 1 {
			if str, ok := node["v"].(string); ok {
				if s.activePath != "" && !strings.HasSuffix(s.activePath, "/content") && !strings.HasSuffix(s.activePath, ".content") {
					return ""
				}
				return str
			}
		}

		op, _ := node["o"].(string)
		p, _ := node["p"].(string)
		if op == "APPEND" && strings.HasSuffix(p, "/content") {
			if str, ok := node["v"].(string); ok {
				isFrag0 := strings.Contains(p, "/fragments/0/") || strings.Contains(p, ".fragments.0.")
				isFrag1Plus := false
				for i := 1; i <= 9; i++ {
					if strings.Contains(p, fmt.Sprintf("/fragments/%d/", i)) || strings.Contains(p, fmt.Sprintf(".fragments.%d.", i)) {
						isFrag1Plus = true
						break
					}
				}
				var out strings.Builder
				if isFrag1Plus {
					if s.thinkStarted && !s.thinkEnded {
						s.thinkEnded = true
						out.WriteString("\n</think>\n\n")
					}
				} else if isFrag0 && thinkingEnabled {
					if !s.thinkStarted {
						s.thinkStarted = true
						out.WriteString("<think>\n")
					}
				}
				out.WriteString(str)
				return out.String()
			}
		}

		if op == "BATCH" {
			if items, ok := node["v"].([]any); ok {
				var out strings.Builder
				for i, item := range items {
					out.WriteString(s.extractDelta(item, fmt.Sprintf("%s.v.%d", path, i), eventName, thinkingEnabled))
				}
				return out.String()
			}
		}

		if content, ok := node["content"].(string); ok {
			if typ, _ := node["type"].(string); typ == "RESPONSE" || typ == "TEMPLATE_RESPONSE" || typ == "THINK" {
				key := fmt.Sprintf("%s:%s", path, typ)
				prev := s.cachedText[key]
				delta := content
				if strings.HasPrefix(content, prev) {
					delta = content[len(prev):]
				}
				s.cachedText[key] = content

				var out strings.Builder
				if typ == "THINK" {
					if !s.thinkStarted {
						s.thinkStarted = true
						out.WriteString("<think>\n")
					}
					out.WriteString(delta)
				} else {
					if s.thinkStarted && !s.thinkEnded {
						s.thinkEnded = true
						out.WriteString("\n</think>\n\n")
					}
					out.WriteString(delta)
				}
				return out.String()
			}
		}

		if choices, ok := node["choices"].([]any); ok && len(choices) > 0 {
			if c0, ok := choices[0].(map[string]any); ok {
				if d, ok := c0["delta"].(map[string]any); ok {
					if str, ok := d["content"].(string); ok {
						return str
					}
				}
			}
		}

		var out strings.Builder
		for k, item := range node {
			if k == "content" || k == "choices" {
				continue
			}
			out.WriteString(s.extractDelta(item, path+"."+k, eventName, thinkingEnabled))
		}
		return out.String()
	default:
		return ""
	}
}
