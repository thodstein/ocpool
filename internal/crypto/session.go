package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// SessionPrefix — обязательный префикс идентификатора сессии OpenCode.
const SessionPrefix = "ses_"

// sessionTimestampHexLen — длина 12-hex префикса миллисекундного таймстемпа.
const sessionTimestampHexLen = 12

// maxTimestampSkew — допустимое отклонение таймстемпа сессии от текущего времени (~1 год).
const maxTimestampSkew = 366 * 24 * time.Hour

// AccountShiftSeconds возвращает детерминированный сдвиг в диапазоне [-3600, -1]
// секунд для идентификатора аккаунта. Сдвиг одинаков для аккаунта между запусками
// (стабильность Prompt Cache внутри аккаунта) и различается между аккаунтами.
func AccountShiftSeconds(accountID string) int64 {
	sum := sha256.Sum256([]byte("ocpool-session-shift:" + accountID))
	v := binary.BigEndian.Uint64(sum[:8])
	// v % 3600 лежит в [0, 3599]; -3600 + остаток => [-3600, -1].
	return -3600 + int64(v%3600)
}

// ParseSessionTimestamp извлекает и валидирует 12-hex таймстемп из ses_-ID.
// Возвращает миллисекунды и true, если префикс присутствует, корректно
// декодируется и лежит в пределах ~1 года от текущего времени.
func ParseSessionTimestamp(sessionID string, now time.Time) (int64, bool) {
	body := strings.TrimPrefix(sessionID, SessionPrefix)
	if len(body) < sessionTimestampHexLen {
		return 0, false
	}
	raw := body[:sessionTimestampHexLen]
	ts, err := strconv.ParseInt(raw, 16, 64)
	if err != nil || ts <= 0 {
		return 0, false
	}
	// Правдоподобный диапазон: не раньше 2020 года и не дальше года в будущем.
	if ts < 1577836800000 { // 2020-01-01 UTC в мс
		return 0, false
	}
	t := time.UnixMilli(ts)
	if delta := now.Sub(t); delta > maxTimestampSkew || delta < -maxTimestampSkew {
		return 0, false
	}
	return ts, true
}

// DeriveSessionID строит изолированный идентификатор сессии для конкретного аккаунта.
//
// Формат (ТЗ п.4.4.3):
//
//		ses_<12_hex_валидного_таймстемпа><hmac_suffix>
//
//	 1. За основу берётся валидный 12-hex префикс входящей сессии либо текущее время;
//	 2. К таймстемпу применяется детерминированный сдвиг аккаунта [-3600,-1] сек;
//	 3. Суффикс — HMAC-SHA256(local_session_salt, raw_session_id + ":" + account_id).
//
// Внутри аккаунта результат стабилен (Prompt Cache работает), между аккаунтами
// сессии не коррелируют, а первые 12 hex всегда кодируют правдоподобное время.
func DeriveSessionID(rawSessionID, accountID, salt string, now time.Time) string {
	base := now.UnixMilli()
	if ts, ok := ParseSessionTimestamp(rawSessionID, now); ok {
		base = ts
	}
	shiftMs := AccountShiftSeconds(accountID) * 1000
	ts := base + shiftMs
	// Сдвиг отрицательный и небольшой — таймстемп остаётся валидным.
	prefix := strconv.FormatInt(ts, 16)
	if len(prefix) < sessionTimestampHexLen {
		prefix = strings.Repeat("0", sessionTimestampHexLen-len(prefix)) + prefix
	}
	if len(prefix) > sessionTimestampHexLen {
		prefix = prefix[len(prefix)-sessionTimestampHexLen:]
	}

	mac := hmac.New(sha256.New, []byte(salt))
	mac.Write([]byte(rawSessionID))
	mac.Write([]byte(":"))
	mac.Write([]byte(accountID))
	sum := mac.Sum(nil)
	// 48 hex суффикса (24 байта HMAC) — достаточно для антикорреляции.
	suffix := hex.EncodeToString(sum)[:48]
	return SessionPrefix + prefix + suffix
}

// StableSyntheticSession создаёт стабильный сырой идентификатор сессии для
// стороннего клиента, не приславшего x-opencode-session. Вход — хеш начала
// диалога (модель + первые сообщения), поэтому одна беседа получает один ID.
func StableSyntheticSession(conversationFingerprint string) string {
	sum := sha256.Sum256([]byte("ocpool-synthetic:" + conversationFingerprint))
	return SessionPrefix + hex.EncodeToString(sum[:])[:32]
}

// HashSession возвращает необратимый хеш сырой сессии для хранения в логах
// (в request_logs.session_hash не попадает сам идентификатор).
func HashSession(rawSessionID string) string {
	sum := sha256.Sum256([]byte(rawSessionID))
	return hex.EncodeToString(sum[:16])
}
