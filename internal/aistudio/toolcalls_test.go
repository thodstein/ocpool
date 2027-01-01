package aistudio

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseToolCallsPlain(t *testing.T) {
	calls, ok := ParseToolCalls(`{"tool_calls":[{"name":"bash","arguments":{"command":"echo TIGER"}},{"name":"read","arguments":"{\"path\":\"a.txt\"}"}]}`)
	if !ok || len(calls) != 2 {
		t.Fatalf("calls=%v ok=%v", calls, ok)
	}
	if calls[0].Name != "bash" || !strings.Contains(calls[0].Args, "echo TIGER") {
		t.Fatalf("call[0]=%+v", calls[0])
	}
	if calls[1].Name != "read" || calls[1].Args != `{"path":"a.txt"}` {
		t.Fatalf("call[1]=%+v", calls[1])
	}
}

func TestParseToolCallsFencedProseAndSingle(t *testing.T) {
	text := "I'll call the tool.\n```json\n{\"tool_calls\":[{\"name\":\"glob\",\"arguments\":{\"pattern\":\"**/*.go\"}}]}\n```\nDone."
	calls, ok := ParseToolCalls(text)
	if !ok || len(calls) != 1 || calls[0].Name != "glob" || !strings.Contains(calls[0].Args, "**/*.go") {
		t.Fatalf("fenced: calls=%v ok=%v", calls, ok)
	}
	prose := `Calling now: {"name":"write","arguments":{"path":"x","content":"a}b"}} ok`
	calls, ok = ParseToolCalls(prose)
	if !ok || len(calls) != 1 || calls[0].Name != "write" || !strings.Contains(calls[0].Args, "a}b") {
		t.Fatalf("prose: calls=%v ok=%v", calls, ok)
	}
	// OpenAI-вложенность {"function":{"name","arguments"}} + несколько объектов подряд.
	two := `{"tool_calls":[{"type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]}
{"name":"grep","arguments":{"pattern":"x"}}`
	calls, ok = ParseToolCalls(two)
	if !ok || len(calls) != 2 || calls[0].Name != "bash" || calls[1].Name != "grep" {
		t.Fatalf("two objects: calls=%v ok=%v", calls, ok)
	}
}

func TestParseToolCallsRejects(t *testing.T) {
	cases := []string{
		"просто текст без вызова",
		`{"foo":"bar"}`,
		`{"tool_calls":[]}`,
		`{"name":"bad name!","arguments":{}}`,
		`{"name":"bash","arguments":"not json"}`,
		`{"name":"bash"`,
	}
	for _, c := range cases {
		if calls, ok := ParseToolCalls(c); ok {
			t.Fatalf("ожидался отказ для %q, got %v", c, calls)
		}
	}
}

func TestBuildRequestPromptWithTools(t *testing.T) {
	var td ToolDef
	td.Type = "function"
	td.Function.Name = "bash"
	td.Function.Description = "Run shell command"
	td.Function.Parameters = json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
	var td2 ToolDef
	td2.Type = "function"
	td2.Function.Name = "read"
	td2.Function.Description = "Read a file"
	td2.Function.Parameters = json.RawMessage(`{"type":"object"}`)

	msgs := []ChatMessage{
		{Role: "system", Content: json.RawMessage(`"You are a coding agent."`)},
		{Role: "user", Content: json.RawMessage(`"list files"`)},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: FunctionCall{Name: "bash", Arguments: `{"command":"ls"}`}}}},
		{Role: "tool", ToolCallID: "call_1", Content: json.RawMessage(`"a.go\nb.go"`)},
		{Role: "user", Content: json.RawMessage(`"now summarize"`)},
	}
	p := BuildRequestPrompt(msgs, []ToolDef{td, td2})
	for _, want := range []string{
		"## Tools (function calling)",
		"### bash",
		"Run shell command",
		`"command":{"type":"string"}`,
		"### read",
		`{"tool_calls":[{"name":"<tool_name>","arguments":{ ... }}]}`,
		"System instructions:\nYou are a coding agent.",
		"User: list files",
		`Assistant called tools: bash({"command":"ls"})`,
		"Tool result (bash):\na.go\nb.go",
		"User: now summarize",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("промпт не содержит %q:\n%s", want, p)
		}
	}
}

func TestBuildPromptToolHistoryWithoutTools(t *testing.T) {
	msgs := []ChatMessage{
		{Role: "user", Content: json.RawMessage(`"hi"`)},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Function: FunctionCall{Name: "shell", Arguments: `{"cmd":"echo 1"}`}}}},
		{Role: "tool", ToolCallID: "c1", Name: "shell", Content: json.RawMessage(`"1"`)},
		{Role: "user", Content: json.RawMessage(`"done?"`)},
	}
	p := BuildPrompt(msgs)
	if !strings.Contains(p, `Assistant called tools: shell({"cmd":"echo 1"})`) || !strings.Contains(p, "Tool result (shell):\n1") {
		t.Fatalf("история инструментов не отрендерена:\n%s", p)
	}
}
