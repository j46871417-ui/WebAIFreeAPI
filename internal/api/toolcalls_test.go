package api

import (
	"encoding/json"
	"testing"
)

func TestParseToolCallsPreservesHTMLAndSkipsEmptyTools(t *testing.T) {
	normalCodeFence := "Here is JSON:\n```json\n{\"name\":\"example\",\"arguments\":{\"x\":1}}\n```"
	clean, calls := ParseToolCalls(normalCodeFence, nil)
	if len(calls) != 0 || clean != normalCodeFence {
		t.Fatalf("expected normal response untouched when tools is empty, got calls=%v clean=%q", calls, clean)
	}

	tools := []ToolDef{
		{
			Type: "function",
			Function: &struct {
				Name        string `json:"name"`
				Description string `json:"description,omitempty"`
				Parameters  any    `json:"parameters,omitempty"`
			}{Name: "write_file"},
		},
	}

	jsxPayload := "```tool_calls\n{\"name\":\"write_file\",\"arguments\":{\"path\":\"App.tsx\",\"content\":\"export const App = () => <div className='x'><span>Hello</span></div>; type M = Record<string, Array<Foo>>;\"}\n}\n```"
	_, parsed := ParseToolCalls(jsxPayload, tools)
	if len(parsed) != 1 {
		t.Fatalf("expected 1 parsed tool call, got %d", len(parsed))
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(parsed[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments JSON invalid: %v", err)
	}
	want := "export const App = () => <div className='x'><span>Hello</span></div>; type M = Record<string, Array<Foo>>;"
	if args["content"] != want {
		t.Fatalf("HTML/JSX/TS generics were corrupted! got=%q want=%q", args["content"], want)
	}
}
