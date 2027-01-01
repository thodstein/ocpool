package aistudio

import (
	"encoding/json"
	"errors"
	"strings"
)

// ModelInfo — модель из ответа MakerSuiteService/ListModels.
type ModelInfo struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description,omitempty"`
	Methods     []string `json:"-"`
}

// NumToInt не требуется снаружи — используется в ExtractRPCError.
//
// sanitizeJSPB превращает «разреженные» массивы json+protobuf (элизии вида
// `[,[7,"…"]]`, `[1,,2]`, `[1,]`) в строгий JSON, подставляя null. Внутри
// строк ничего не меняется.
func sanitizeJSPB(data []byte) []byte {
	out := make([]byte, 0, len(data)+16)
	inStr := false
	esc := false
	prev := byte(0) // последний значимый символ вне строки
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
				prev = c
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			out = append(out, c)
			continue
		case '"':
			inStr = true
			out = append(out, c)
			prev = c
			continue
		case ',':
			// Элизия перед запятой: "[," или ",,".
			if prev == '[' || prev == ',' {
				out = append(out, 'n', 'u', 'l', 'l')
			}
			out = append(out, c)
			prev = c
			continue
		case ']':
			// Элизия перед закрывающей скобкой: "[1,]" или "[,]".
			if prev == ',' {
				out = append(out, 'n', 'u', 'l', 'l')
			}
			if prev == '[' {
				// Пустой массив — не элизия.
				out = append(out, c)
				prev = c
				continue
			}
			out = append(out, c)
			prev = c
			continue
		default:
			out = append(out, c)
			prev = c
		}
	}
	return out
}

// walkJSON разбирает jspb-JSON (с элизиями) и вызывает fn для каждого массива.
func walkJSON(body []byte, fn func(arr []any)) error {
	var root any
	if err := json.Unmarshal([]byte(sanitizeJSPB(body)), &root); err != nil {
		return err
	}
	var walk func(v any)
	walk = func(v any) {
		arr, ok := v.([]any)
		if !ok {
			return
		}
		fn(arr)
		for _, x := range arr {
			walk(x)
		}
	}
	walk(root)
	return nil
}

// ParseListModels разбирает jspb-JSON ответ ListModels.
// Формат: массив jspb-сообщений, где элемент модели — массив, у которого
// [0] = "models/<id>", [3] = displayName, [4] = description, [7] = методы.
func ParseListModels(body []byte) ([]ModelInfo, error) {
	seen := map[string]bool{}
	var out []ModelInfo
	err := walkJSON(body, func(arr []any) {
		if len(arr) == 0 {
			return
		}
		name, ok := arr[0].(string)
		if !ok || !strings.HasPrefix(name, "models/") {
			return
		}
		id := strings.TrimPrefix(name, "models/")
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		mi := ModelInfo{ID: id}
		if len(arr) > 3 {
			if s, ok := arr[3].(string); ok {
				mi.DisplayName = s
			}
		}
		if len(arr) > 4 {
			if s, ok := arr[4].(string); ok {
				mi.Description = s
			}
		}
		if len(arr) > 7 {
			if ms, ok := arr[7].([]any); ok {
				for _, m := range ms {
					if s, ok := m.(string); ok {
						mi.Methods = append(mi.Methods, s)
					}
				}
			}
		}
		if mi.DisplayName == "" {
			mi.DisplayName = id
		}
		out = append(out, mi)
	})
	if err != nil {
		return nil, errors.New("некорректный ответ ListModels: " + err.Error())
	}
	if len(out) == 0 {
		return nil, errors.New("ListModels вернул пустой список моделей")
	}
	return out, nil
}

// ExtractGenerateText достаёт текст ответа модели из jspb-JSON ответа
// MakerSuiteService/GenerateContent. Ответ — массив массивов, где контент
// кандидата выглядит как [[части...], "model"], а часть — [null, "текст", ...].
// Части-размышления (thought-флаг в поле 13 → индекс 12) и пустые текстовые
// части (подписи) пропускаются: в ответ попадает только финальный текст
// (который модель может разбивать на несколько частей — они склеиваются).
func ExtractGenerateText(body []byte) (string, error) {
	var sb strings.Builder
	err := walkJSON(body, func(arr []any) {
		if len(arr) < 2 {
			return
		}
		role, ok := arr[1].(string)
		if !ok || role != "model" {
			return
		}
		parts, ok := arr[0].([]any)
		if !ok {
			return
		}
		for _, p := range parts {
			pa, ok := p.([]any)
			if !ok || len(pa) < 2 {
				continue
			}
			if isThoughtPart(pa) {
				continue
			}
			if txt, ok := pa[1].(string); ok && txt != "" {
				sb.WriteString(txt)
			}
		}
	})
	if err != nil {
		return "", err
	}
	return sb.String(), nil
}

// isThoughtPart определяет, что часть ответа — размышление модели
// (в jspb-массиве part флаг thought лежит в индексе 12).
func isThoughtPart(pa []any) bool {
	if len(pa) <= 12 {
		return false
	}
	if b, ok := pa[12].(bool); ok && b {
		return true
	}
	if n, ok := numToInt(pa[12]); ok && n != 0 {
		return true
	}
	return false
}

// ExtractRPCError вытаскивает код и сообщение ошибки из jspb-JSON ответа
// вида `[,[7,"The caller does not have permission"]]` или `[8,"...",[...]]`.
func ExtractRPCError(body []byte) (int, string) {
	code, msg := 0, ""
	_ = walkJSON(body, func(arr []any) {
		if msg != "" || len(arr) < 2 {
			return
		}
		if c, ok := numToInt(arr[0]); ok && c >= 1 && c <= 16 {
			if s, ok := arr[1].(string); ok && s != "" {
				code, msg = c, s
			}
		}
	})
	return code, msg
}

func numToInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}
