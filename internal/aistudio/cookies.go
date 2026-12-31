// Package aistudio — доступ к моделям Google AI Studio (aistudio.google.com)
// без API-ключа: через сохранённую веб-сессию Google (cookies) и управляемый
// локальный браузер Chrome (CDP) для генерации в Playground AI Studio.
package aistudio

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

// httpOnlyCookieNames — cookies, которые в Chrome помечены HttpOnly.
// Их значения не читает JS страницы (в отличие от SAPISID/APISID/*PAPISID,
// которые обязаны оставаться доступными JS для SAPISIDHASH).
var httpOnlyCookieNames = map[string]bool{
	"HSID": true, "SSID": true, "SID": true, "NID": true,
	"__Secure-1PSID": true, "__Secure-3PSID": true,
	"__Secure-1PSIDTS": true, "__Secure-3PSIDTS": true,
	"__Secure-1PSIDRTS": true, "__Secure-3PSIDRTS": true,
	"SIDCC": true, "__Secure-1PSIDCC": true, "__Secure-3PSIDCC": true,
}

var (
	reCurlCookieHeader = regexp.MustCompile(`(?i)-H\s+(?:\\?["'])cookie:\s*([^"']+)(?:\\?["'])`)
	reCurlCookieFlag   = regexp.MustCompile(`(?i)(?:^|\s)-b\s+(?:\\?["'])([^"']+)(?:\\?["'])`)
	reCookieHeaderLine = regexp.MustCompile(`(?im)^\s*cookie:\s*(.+?)\s*$`)
)

// ParseCookieInput извлекает нормализованную строку Cookie из произвольного
// ввода пользователя: cURL-команды («Copy as cURL» из DevTools), строки
// «cookie: ...» из заголовков запроса или уже готовой строки «a=b; c=d».
func ParseCookieInput(raw string) (string, error) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if s == "" {
		return "", errors.New("пустой ввод: вставьте cURL запроса AI Studio или строку cookie")
	}
	var cookie string
	switch {
	case reCurlCookieHeader.MatchString(s):
		cookie = reCurlCookieHeader.FindStringSubmatch(s)[1]
	case reCurlCookieFlag.MatchString(s):
		cookie = reCurlCookieFlag.FindStringSubmatch(s)[1]
	case reCookieHeaderLine.MatchString(s):
		cookie = reCookieHeaderLine.FindStringSubmatch(s)[1]
	default:
		// Возможно, это уже готовая строка cookie без префикса.
		if strings.Contains(s, "=") && !strings.ContainsAny(s, "\n{}<>") {
			cookie = s
		}
	}
	cookie = strings.TrimSpace(strings.ReplaceAll(cookie, `\/`, `/`))
	if cookie == "" {
		return "", errors.New("не найден заголовок cookie (нужен cURL с -H 'cookie: ...' или строка cookie: ...)")
	}
	norm, err := NormalizeCookie(cookie)
	if err != nil {
		return "", err
	}
	return norm, nil
}

// NormalizeCookie приводит строку cookie к каноническому виду «k=v; k2=v2».
func NormalizeCookie(raw string) (string, error) {
	parts := strings.Split(raw, ";")
	order := make([]string, 0, len(parts))
	vals := make(map[string]string, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		i := strings.Index(p, "=")
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(p[:i])
		val := strings.TrimSpace(p[i+1:])
		if name == "" || val == "" || strings.ContainsAny(name, " \t\r\n") {
			continue
		}
		if _, seen := vals[name]; !seen {
			order = append(order, name)
		}
		vals[name] = val
	}
	if len(order) == 0 {
		return "", errors.New("cookie не содержит пар name=value")
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		out = append(out, name+"="+vals[name])
	}
	return strings.Join(out, "; "), nil
}

// CookieNames возвращает отсортированные имена cookies (без значений).
func CookieNames(cookie string) []string {
	names := make([]string, 0, 24)
	for _, p := range strings.Split(cookie, ";") {
		p = strings.TrimSpace(p)
		i := strings.Index(p, "=")
		if i <= 0 {
			continue
		}
		names = append(names, p[:i])
	}
	sort.Strings(names)
	return names
}

// cookieValue возвращает значение cookie по имени ("" если нет).
func cookieValue(cookie, name string) string {
	prefix := name + "="
	for _, p := range strings.Split(cookie, ";") {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, prefix) {
			return p[len(prefix):]
		}
	}
	return ""
}

// ValidateAIStudioCookie проверяет, что строка cookie пригодна для веб-сессии
// AI Studio: нужен SAPISID (для SAPISIDHASH-подписи) и сессионные cookies.
func ValidateAIStudioCookie(cookie string) error {
	if cookieValue(cookie, "SAPISID") == "" {
		return errors.New("в cookie нет SAPISID — скопируйте запрос из вкладки Network на aistudio.google.com (там есть заголовок cookie целиком)")
	}
	if cookieValue(cookie, "SID") == "" && cookieValue(cookie, "HSID") == "" && cookieValue(cookie, "__Secure-1PSID") == "" {
		return errors.New("в cookie нет сессионных cookies Google (SID/HSID/__Secure-1PSID) — нужен полный заголовок cookie из запроса AI Studio")
	}
	return nil
}
