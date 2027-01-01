package aistudio

import (
	"encoding/json"
	"strings"
)

// ChatMessage — сообщение OpenAI-формата (роль + content: строка или массив
// частей; для агентских сессий — также tool_calls / tool_call_id / name).
type ChatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Name       string          `json:"name,omitempty"`
}

// ToolDef — определение функции-инструмента в формате OpenAI
// ({"type":"function","function":{"name","description","parameters"}}).
type ToolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

// FunctionCall — имя и JSON-строка аргументов вызова инструмента.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall — вызов инструмента в assistant-сообщении (формат OpenAI).
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// ContentText извлекает текст из content сообщения: строка или массив
// частей вида {"type":"text","text":"..."}.
func ContentText(raw json.RawMessage) string {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			if p.Text == "" {
				continue
			}
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(p.Text)
		}
		return sb.String()
	}
	return ""
}

// BuildPrompt собирает единый текст промпта для Playground AI Studio из
// истории сообщений OpenAI (без инструментов). Одно пользовательское
// сообщение отправляется как есть; при наличии system/истории — размеченный
// диалог.
func BuildPrompt(msgs []ChatMessage) string {
	return BuildRequestPrompt(msgs, nil)
}

// BuildRequestPrompt собирает промпт из истории сообщений OpenAI и каталога
// инструментов: system-инструкции, блок «Tools (function calling)» и
// размеченная история (включая вызовы инструментов и их результаты).
func BuildRequestPrompt(msgs []ChatMessage, tools []ToolDef) string {
	hasToolHistory := false
	for _, m := range msgs {
		if m.Role == "tool" || len(m.ToolCalls) > 0 {
			hasToolHistory = true
			break
		}
	}
	// Простое одиночное сообщение без системы/инструментов — как есть.
	if len(tools) == 0 && !hasToolHistory {
		simple := true
		var only string
		for _, m := range msgs {
			switch m.Role {
			case "system", "developer":
				if strings.TrimSpace(ContentText(m.Content)) != "" {
					simple = false
				}
			case "assistant":
				if strings.TrimSpace(ContentText(m.Content)) != "" {
					simple = false
				}
			default:
				if only != "" {
					simple = false
				}
				only = strings.TrimSpace(ContentText(m.Content))
				if only == "" {
					simple = false
				}
			}
		}
		if simple {
			return only
		}
	}

	var systems []string
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			if t := strings.TrimSpace(ContentText(m.Content)); t != "" {
				systems = append(systems, t)
			}
		}
	}
	blocks := make([]string, 0, len(msgs)+2)
	if len(systems) > 0 {
		blocks = append(blocks, "System instructions:\n"+strings.Join(systems, "\n"))
	}
	if len(tools) > 0 {
		blocks = append(blocks, buildToolsBlock(tools))
	}

	callNames := map[string]string{}
	for _, m := range msgs {
		switch m.Role {
		case "system", "developer":
			continue
		case "assistant":
			text := strings.TrimSpace(ContentText(m.Content))
			if len(m.ToolCalls) > 0 {
				calls := make([]string, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					if tc.ID != "" {
						callNames[tc.ID] = tc.Function.Name
					}
					args := strings.TrimSpace(tc.Function.Arguments)
					if args == "" {
						args = "{}"
					}
					calls = append(calls, tc.Function.Name+"("+args+")")
				}
				line := "Assistant called tools: " + strings.Join(calls, "; ")
				if text != "" {
					line = "Assistant: " + text + "\n" + line
				}
				blocks = append(blocks, line)
				continue
			}
			if text != "" {
				blocks = append(blocks, "Assistant: "+text)
			}
		case "tool":
			label := strings.TrimSpace(m.Name)
			if label == "" {
				label = callNames[m.ToolCallID]
			}
			if label == "" {
				label = m.ToolCallID
			}
			text := strings.TrimSpace(ContentText(m.Content))
			blocks = append(blocks, "Tool result ("+label+"):\n"+text)
		default: // user
			text := strings.TrimSpace(ContentText(m.Content))
			if text != "" {
				blocks = append(blocks, "User: "+text)
			}
		}
	}
	return strings.Join(blocks, "\n\n")
}

// buildToolsBlock описывает доступные инструменты и протокол их вызова.
func buildToolsBlock(tools []ToolDef) string {
	var sb strings.Builder
	sb.WriteString("## Tools (function calling)\n\n")
	sb.WriteString("You can call the following local tools. For each tool: name, description and JSON Schema of arguments.\n")
	for _, t := range tools {
		name := strings.TrimSpace(t.Function.Name)
		if name == "" {
			continue
		}
		sb.WriteString("\n### " + name + "\n")
		if desc := strings.TrimSpace(t.Function.Description); desc != "" {
			sb.WriteString(desc + "\n")
		}
		params := strings.TrimSpace(string(t.Function.Parameters))
		if params == "" || params == "null" {
			params = "{}"
		}
		sb.WriteString("arguments schema: " + params + "\n")
	}
	sb.WriteString("\nTo call one or more tools, reply with ONLY one JSON object (no explanations, no markdown fences):\n")
	sb.WriteString(`{"tool_calls":[{"name":"<tool_name>","arguments":{ ... }}]}` + "\n")
	sb.WriteString("Rules: use exact tool names; arguments must be a JSON object matching the tool schema; several tools may be called in one reply; " +
		"after tool results are given in the conversation, continue with the next call or give the final answer as plain text; " +
		"if no tool is needed, answer in plain text.\n")
	return sb.String()
}
