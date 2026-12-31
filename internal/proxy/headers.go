package proxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"ocpool/internal/config"
)

// hopByHop — заголовки, которые нельзя проксировать (RFC 7230 + прокси-заголовки).
var hopByHop = map[string]bool{
	"Connection":          true,
	"Proxy-Connection":    true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// clientHeaders — заголовки клиента, которые бережно пробрасываются в upstream.
var passthroughHeaders = map[string]bool{
	"Accept":             true,
	"Accept-Encoding":    true,
	"Accept-Language":    true,
	"Content-Type":       true,
	"Anthropic-Version":  true,
	"Anthropic-Beta":     true,
	"Openai-Beta":        true,
	"X-Opencode-Client":  true,
	"X-Opencode-Request": true,
	"X-Opencode-Project": true,
	"X-Request-Id":       true,
	"Idempotency-Key":    true,
	"Cache-Control":      true,
	"Prompt-Cache-Key":   true,
	"Cache-Control-Key":  true,
}

var semverRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// validUserAgent проверяет semver в User-Agent: требуется >= 1.17.0 или 2.x.
// Блокируются пустые и стандартные Go-агенты.
func validUserAgent(ua string) bool {
	ua = strings.TrimSpace(ua)
	if ua == "" || strings.HasPrefix(ua, "Go-http-client") || strings.Contains(ua, "git-describe") {
		return false
	}
	m := semverRe.FindStringSubmatch(ua)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major >= 2 {
		return true
	}
	if major == 1 && minor >= 17 {
		return true
	}
	return false
}

// ensureUserAgent возвращает валидный UA: клиентский, если он корректен, иначе дефолт.
func ensureUserAgent(incoming string) string {
	if validUserAgent(incoming) {
		return incoming
	}
	return config.DefaultUserAgent
}

// isAnthropicPath определяет маршрут Anthropic Messages.
func isAnthropicPath(suffix string, h http.Header) bool {
	if strings.Contains(suffix, "/messages") {
		return true
	}
	return h.Get("Anthropic-Version") != ""
}

// applyUpstreamHeaders строит заголовки upstream-запроса.
//   - удаляет локальную авторизацию и hop-by-hop;
//   - подставляет реальный ключ (dual auth по умолчанию);
//   - изолирует x-opencode-session и prompt-cache-key;
//   - валидирует User-Agent;
//   - бережно пробрасывает клиентские заголовки OpenCode.
func applyUpstreamHeaders(dst, src http.Header, realKey, sessionID, accountID, cacheSalt, poolID string, dualAuth bool) {
	// Сначала копируем разрешённые заголовки.
	for k, vals := range src {
		if hopByHop[k] {
			continue
		}
		if isLocalAuthHeader(k) {
			continue
		}
		if passthroughHeaders[http.CanonicalHeaderKey(k)] || passthroughHeaders[k] {
			for _, v := range vals {
				dst.Add(k, v)
			}
		}
	}

	// Удаляем возможные следы локального токена и старую сессию.
	dst.Del("Authorization")
	dst.Del("X-Api-Key")
	dst.Del("X-Opencode-Session")
	dst.Del("X-Session-Id")

	// Авторизация реальным ключом.
	anthropic := dst.Get("Anthropic-Version") != ""
	if dualAuth {
		dst.Set("Authorization", "Bearer "+realKey)
		dst.Set("X-Api-Key", realKey)
	} else if anthropic {
		dst.Set("X-Api-Key", realKey)
		dst.Set("Authorization", "Bearer "+realKey)
	} else {
		dst.Set("Authorization", "Bearer "+realKey)
		dst.Set("X-Api-Key", realKey)
	}

	// Сессия — всегда валидный изолированный ID (никогда не пустой).
	if sessionID != "" {
		dst.Set("X-Opencode-Session", sessionID)
	}

	// User-Agent.
	dst.Set("User-Agent", ensureUserAgent(src.Get("User-Agent")))

	// Профиль совместимости x-opencode-client для zen, если клиент не прислал.
	if dst.Get("X-Opencode-Client") == "" {
		if poolID == "zen" {
			dst.Set("X-Opencode-Client", "opencode-zen-compat/2.0")
		} else {
			dst.Set("X-Opencode-Client", "opencode/2.0")
		}
	}

	// Изоляция prompt-cache-key между аккаунтами (антикорреляция).
	if ck := dst.Get("Prompt-Cache-Key"); ck != "" {
		dst.Set("Prompt-Cache-Key", isolateCacheKey(ck, accountID, cacheSalt))
	}
	if ck := dst.Get("Cache-Control-Key"); ck != "" {
		dst.Set("Cache-Control-Key", isolateCacheKey(ck, accountID, cacheSalt))
	}

	// Не отправляем клиентские Accept-Encoding в виде, ломающем чтение?
	// Go transport сам управляет gzip и прозрачно распаковывает; если клиент
	// явно прислал Accept-Encoding: gzip, Go не будет авто-распаковывать.
	// Для SSE/стримов кодирование не используется; оставляем как есть, но
	// убираем Accept-Encoding для корректной инспекции первого чанка.
	dst.Del("Accept-Encoding")
}

func isLocalAuthHeader(k string) bool {
	ck := http.CanonicalHeaderKey(k)
	return ck == "Authorization" || ck == "X-Api-Key"
}

// isolateCacheKey возвращает HMAC-изолированный ключ кэша.
func isolateCacheKey(raw, accountID, salt string) string {
	mac := hmac.New(sha256.New, []byte(salt))
	mac.Write([]byte(raw))
	mac.Write([]byte(":"))
	mac.Write([]byte(accountID))
	return "ocp_" + hex.EncodeToString(mac.Sum(nil))[:32]
}

// removeHopByHop удаляет hop-by-hop заголовки из ответа upstream перед отправкой клиенту.
func removeResponseHopByHop(h http.Header) {
	for k := range h {
		if hopByHop[k] {
			h.Del(k)
		}
	}
	// Дополнительно: Content-Length ответа для стрима не должен форсироваться.
}
