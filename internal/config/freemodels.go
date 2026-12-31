package config

import "strings"

// FreeModelSuffix — суффикс идентификаторов бесплатных моделей OpenCode
// (например, iceman-contributor-free, deepseek-v4.1-flash-free).
const FreeModelSuffix = "-free"

// IsFreeModelID сообщает, является ли модель бесплатной: её идентификатор
// оканчивается на «-free». Используется фри-пулом для фильтрации /models
// и запрета платных моделей.
func IsFreeModelID(id string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(id)), FreeModelSuffix)
}
