package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// ToolDef represents an OpenAI or Anthropic tool declaration.
type ToolDef struct {
	Type     string `json:"type,omitempty"`
	Name     string `json:"name,omitempty"`
	Function *struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		Parameters  any    `json:"parameters,omitempty"`
	} `json:"function,omitempty"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema,omitempty"`
}

func (t ToolDef) EffectiveName() string {
	if t.Function != nil && t.Function.Name != "" {
		return t.Function.Name
	}
	return t.Name
}

// ParsedToolCall represents a validated tool invocation extracted from model output.
type ParsedToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

var (
	reFencedToolBlock = regexp.MustCompile("(?s)```(?:tool_calls|json)\\s*\\n([\\s\\S]*?)\\n```")
	reXMLToolCall     = regexp.MustCompile(`(?s)<tool_call>\s*([\s\S]*?)\s*</tool_call>`)
)

// BuildToolSystemPrompt injects tool-call instructions only when tools are declared.
func BuildToolSystemPrompt(tools []ToolDef) string {
	if len(tools) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("You have access to the following tools. To invoke a tool, respond ONLY with a ```tool_calls JSON block containing {\"name\":\"...\",\"arguments\":{...}} (or an array of tool calls):\n")
	for _, t := range tools {
		name := t.EffectiveName()
		if name == "" {
			continue
		}
		desc := t.Description
		schema := t.InputSchema
		if t.Function != nil {
			if t.Function.Description != "" {
				desc = t.Function.Description
			}
			if t.Function.Parameters != nil {
				schema = t.Function.Parameters
			}
		}
		schemaBytes, _ := json.Marshal(schema)
		fmt.Fprintf(&b, "- %s: %s (parameters: %s)\n", name, desc, string(schemaBytes))
	}
	return b.String()
}

func randomCallID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "call_" + hex.EncodeToString(b[:])
}

// ParseToolCalls extracts validated tool calls ONLY when tools are requested, preserving raw HTML/JSX/generics inside JSON arguments.
func ParseToolCalls(text string, tools []ToolDef) (string, []ParsedToolCall) {
	if len(tools) == 0 || strings.TrimSpace(text) == "" {
		return text, nil
	}

	allowed := make(map[string]bool, len(tools))
	for _, t := range tools {
		if n := t.EffectiveName(); n != "" {
			allowed[n] = true
		}
	}
	if len(allowed) == 0 {
		return text, nil
	}

	tryDecodeJSON := func(candidate string) []ParsedToolCall {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			return nil
		}
		var calls []ParsedToolCall
		convertOne := func(m map[string]any) {
			name, _ := m["name"].(string)
			if name == "" || !allowed[name] {
				return
			}
			rawArgs := m["arguments"]
			if rawArgs == nil {
				rawArgs = m["args"]
			}
			if rawArgs == nil {
				rawArgs = m["input"]
			}
			var argsStr string
			switch v := rawArgs.(type) {
			case string:
				argsStr = v
			case nil:
				argsStr = "{}"
			default:
				encoded, err := json.Marshal(v)
				if err != nil {
					return
				}
				argsStr = string(encoded)
			}
			var tc ParsedToolCall
			tc.ID = randomCallID()
			tc.Type = "function"
			tc.Function.Name = name
			tc.Function.Arguments = argsStr
			calls = append(calls, tc)
		}

		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			if list, ok := obj["tool_calls"].([]any); ok {
				for _, item := range list {
					if m, ok := item.(map[string]any); ok {
						convertOne(m)
					}
				}
				return calls
			}
			convertOne(obj)
			return calls
		}

		var arr []map[string]any
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			for _, m := range arr {
				convertOne(m)
			}
			return calls
		}
		return nil
	}

	var found []ParsedToolCall
	cleaned := text

	for _, match := range reFencedToolBlock.FindAllStringSubmatch(text, -1) {
		if len(match) >= 2 {
			if parsed := tryDecodeJSON(match[1]); len(parsed) > 0 {
				found = append(found, parsed...)
				cleaned = strings.Replace(cleaned, match[0], "", 1)
			}
		}
	}
	if len(found) == 0 {
		for _, match := range reXMLToolCall.FindAllStringSubmatch(text, -1) {
			if len(match) >= 2 {
				if parsed := tryDecodeJSON(match[1]); len(parsed) > 0 {
					found = append(found, parsed...)
					cleaned = strings.Replace(cleaned, match[0], "", 1)
				}
			}
		}
	}

	if len(found) == 0 {
		return text, nil
	}
	return strings.TrimSpace(cleaned), found
}
