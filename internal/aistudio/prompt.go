package aistudio

import (
	"encoding/json"
	"strings"
)

// ChatMessage — сообщение OpenAI-формата (роль + content: строка или массив частей).
type ChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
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
// истории сообщений OpenAI. Одно пользовательское сообщение отправляется как
// есть; при наличии system/истории — в виде размеченного диалога.
func BuildPrompt(msgs []ChatMessage) string {
	var systems []string
	type turn struct {
		role string
		text string
	}
	var turns []turn
	for _, m := range msgs {
		text := strings.TrimSpace(ContentText(m.Content))
		if text == "" {
			continue
		}
		switch m.Role {
		case "system", "developer":
			systems = append(systems, text)
		case "assistant":
			turns = append(turns, turn{role: "Assistant", text: text})
		default:
			turns = append(turns, turn{role: "User", text: text})
		}
	}
	if len(systems) == 0 && len(turns) == 1 && turns[0].role == "User" {
		return turns[0].text
	}
	var blocks []string
	if len(systems) > 0 {
		blocks = append(blocks, "System instructions:\n"+strings.Join(systems, "\n"))
	}
	for _, t := range turns {
		blocks = append(blocks, t.role+": "+t.text)
	}
	return strings.Join(blocks, "\n\n")
}
