package aistudio

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ParsedCall — разобранный вызов инструмента из текстового ответа модели.
type ParsedCall struct {
	Name string
	Args string // валидная JSON-строка аргументов (обычно объект)
}

var toolNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_\-\.:]{0,63}$`)

// ParseToolCalls ищет в ответе модели вызов(ы) инструментов в JSON-формате:
//
//	{"tool_calls":[{"name":"bash","arguments":{"command":"ls"}}]}
//
// Допускаются: чистый JSON, JSON в code fence, JSON посреди текста,
// несколько JSON-объектов подряд, одиночный {"name":...,"arguments":...},
// а также имя функции в поле "tool"/"function" и аргументы в "args"/"parameters".
func ParseToolCalls(text string) ([]ParsedCall, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, false
	}
	// 1) Весь текст как JSON.
	if calls, ok := parseToolPayload(trimmed); ok {
		return calls, true
	}
	// 2) Содержимое code fence-блоков ```...```.
	for _, block := range fencedBlocks(trimmed) {
		if calls, ok := parseToolPayload(block); ok {
			return calls, true
		}
	}
	// 3) Все сбалансированные {...}-объекты в тексте.
	var all []ParsedCall
	for _, obj := range balancedObjects(trimmed) {
		if calls, ok := parseToolPayload(obj); ok {
			all = append(all, calls...)
		}
	}
	if len(all) > 0 {
		return all, true
	}
	return nil, false
}

// parseToolPayload разбирает один JSON-объект/массив как вызов(ы) инструментов.
func parseToolPayload(s string) ([]ParsedCall, bool) {
	s = strings.TrimSpace(s)
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil, false
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, false
	}
	calls, ok := callsFromValue(v)
	if !ok || len(calls) == 0 {
		return nil, false
	}
	return calls, true
}

func callsFromValue(v any) ([]ParsedCall, bool) {
	switch x := v.(type) {
	case []any:
		var out []ParsedCall
		for _, item := range x {
			if cs, ok := callsFromValue(item); ok {
				out = append(out, cs...)
			}
		}
		return out, len(out) > 0
	case map[string]any:
		// {"tool_calls":[...]} / {"toolCalls":[...]}
		for _, key := range []string{"tool_calls", "toolCalls"} {
			if raw, exists := x[key]; exists {
				if list, ok := raw.([]any); ok {
					var out []ParsedCall
					for _, item := range list {
						if c, ok := callFromMap(item); ok {
							out = append(out, c)
						}
					}
					if len(out) > 0 {
						return out, true
					}
				}
			}
		}
		// Одиночный вызов {"name":..., "arguments":...}
		if c, ok := callFromMap(x); ok {
			return []ParsedCall{c}, true
		}
		return nil, false
	}
	return nil, false
}

// callFromMap разбирает один объект вызова.
func callFromMap(v any) (ParsedCall, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return ParsedCall{}, false
	}
	name := ""
	for _, k := range []string{"name", "tool", "tool_name", "toolName"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			name = strings.TrimSpace(s)
			break
		}
	}
	// OpenAI-вложенность: {"function":{"name":...,"arguments":...}}
	var fnMap map[string]any
	if f, ok := m["function"].(map[string]any); ok {
		fnMap = f
		if name == "" {
			if s, ok := f["name"].(string); ok {
				name = strings.TrimSpace(s)
			}
		}
	}
	if name == "" || !toolNameRe.MatchString(name) {
		return ParsedCall{}, false
	}
	var rawArgs any
	found := false
	for _, k := range []string{"arguments", "args", "parameters", "params", "input"} {
		if a, exists := m[k]; exists {
			rawArgs, found = a, true
			break
		}
	}
	if !found && fnMap != nil {
		for _, k := range []string{"arguments", "args", "parameters"} {
			if a, exists := fnMap[k]; exists {
				rawArgs, found = a, true
				break
			}
		}
	}
	args, ok := normalizeToolArgs(rawArgs)
	if !ok {
		return ParsedCall{}, false
	}
	return ParsedCall{Name: name, Args: args}, true
}

// normalizeToolArgs приводит аргументы к JSON-строке-объекту.
func normalizeToolArgs(raw any) (string, bool) {
	switch a := raw.(type) {
	case nil:
		return "{}", true
	case string:
		t := strings.TrimSpace(a)
		if t == "" {
			return "{}", true
		}
		if !json.Valid([]byte(t)) {
			return "", false
		}
		return t, true
	default:
		b, err := json.Marshal(a)
		if err != nil {
			return "", false
		}
		return string(b), true
	}
}

// fencedBlocks возвращает содержимое ```...``` блоков.
func fencedBlocks(s string) []string {
	var out []string
	lines := strings.Split(s, "\n")
	in := false
	var cur []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "```") {
			if in {
				out = append(out, strings.Join(cur, "\n"))
				cur = nil
				in = false
			} else {
				in = true
				cur = nil
			}
			continue
		}
		if in {
			cur = append(cur, ln)
		}
	}
	return out
}

// balancedObjects извлекает все сбалансированные {...} верхнего уровня
// (внутри строк скобки не считаются).
func balancedObjects(s string) []string {
	var out []string
	depth := 0
	start := -1
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					out = append(out, s[start:i+1])
					start = -1
				}
			}
		}
	}
	return out
}
