package aistudio

import (
	"sort"
	"strings"
)

// excludeModelParts — подстроки имён моделей AI Studio, которые не являются
// обычными текстовыми чат-моделями Playground (картинки, TTS, live, роботы,
// музыка, deep research и т.п.) и в текстовом чате не работают.
var excludeModelParts = []string{
	"image", "tts", "transcribe", "live", "lyria", "robotics", "decision",
	"genie", "banana", "antigravity", "deep-research", "embedding", "veo",
	"imagen", "music", "audio", "nano",
}

// hasMethod проверяет, что модель поддерживает метод.
func hasMethod(m ModelInfo, method string) bool {
	for _, x := range m.Methods {
		if x == method {
			return true
		}
	}
	return false
}

// IsChatModel отбирает текстовые чат-модели Playground AI Studio:
// поддерживают generateContent и не относятся к медиа/спец-агентам.
func IsChatModel(m ModelInfo) bool {
	if !hasMethod(m, "generateContent") {
		return false
	}
	id := strings.ToLower(m.ID)
	for _, bad := range excludeModelParts {
		if strings.Contains(id, bad) {
			return false
		}
	}
	return true
}

// FilterChatModels возвращает отсортированный список текстовых чат-моделей.
func FilterChatModels(all []ModelInfo) []ModelInfo {
	out := make([]ModelInfo, 0, len(all))
	for _, m := range all {
		if IsChatModel(m) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SavedModel — модель, сохранённая в настройках OCPool (для UI и источника).
type SavedModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// ToSavedModels конвертирует ModelInfo в сохраняемый формат.
func ToSavedModels(list []ModelInfo) []SavedModel {
	out := make([]SavedModel, 0, len(list))
	for _, m := range list {
		dn := m.DisplayName
		if dn == "" {
			dn = m.ID
		}
		out = append(out, SavedModel{ID: m.ID, DisplayName: dn})
	}
	return out
}

// ModelMap возвращает карту «модель клиента → модель источника» для роутера.
func ModelMap(models []SavedModel) map[string]string {
	out := make(map[string]string, len(models))
	for _, m := range models {
		out[m.ID] = m.ID
	}
	return out
}
