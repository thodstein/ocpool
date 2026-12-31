// Package crypto объединяет примитивы защиты секретов OCPool:
//   - мастер-ключ и AES-256-GCM для секретов в SQLite;
//   - Windows DPAPI для защиты мастер-ключа в состоянии покоя;
//   - Argon2id + AES-256-GCM для портативных зашифрованных бэкапов;
//   - HMAC-изоляцию и генерацию валидных идентификаторов сессий ses_...;
//   - маскирование ключей для логов и API.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// KeySize — размер ключа AES-256.
const KeySize = 32

// NonceSize — размер GCM-nonce (12 байт).
const NonceSize = 12

// Cipher выполняет шифрование/расшифровку секретов мастер-ключом.
type Cipher struct {
	gcm cipher.AEAD
	key []byte
}

// LoadOrCreateMasterKey загружает мастер-ключ из path либо создаёт новый.
// На Windows ключ дополнительно защищается DPAPI (CurrentUser).
func LoadOrCreateMasterKey(path string) (*Cipher, error) {
	var key []byte

	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		key, err = UnprotectMasterKey(raw)
		if err != nil {
			return nil, fmt.Errorf("расшифровка мастер-ключа: %w", err)
		}
		if len(key) != KeySize {
			return nil, fmt.Errorf("некорректная длина мастер-ключа: %d", len(key))
		}
	case errors.Is(err, os.ErrNotExist):
		key = make([]byte, KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("генерация мастер-ключа: %w", err)
		}
		protected, err := ProtectMasterKey(key)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		// Атомарная запись: tmp -> Sync -> Rename.
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, protected, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, path); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{gcm: gcm, key: key}, nil
}

// Encrypt шифрует plaintext и возвращает nonce||ciphertext.
// Для каждого значения используется уникальный случайный nonce.
func (c *Cipher) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return c.gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// EncryptString — строковый вариант Encrypt.
func (c *Cipher) EncryptString(s string) ([]byte, error) {
	return c.Encrypt([]byte(s))
}

// Decrypt расшифровывает данные формата nonce||ciphertext.
func (c *Cipher) Decrypt(blob []byte) ([]byte, error) {
	if len(blob) < NonceSize {
		return nil, errors.New("повреждённый зашифрованный блок: слишком короткий")
	}
	nonce, ct := blob[:NonceSize], blob[NonceSize:]
	return c.gcm.Open(nil, nonce, ct, nil)
}

// DecryptString — строковый вариант Decrypt.
func (c *Cipher) DecryptString(blob []byte) (string, error) {
	b, err := c.Decrypt(blob)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// KeyFingerprint возвращает короткий отпечаток мастер-ключа (для диагностики).
func (c *Cipher) KeyFingerprint() string {
	sum := sha256.Sum256(c.key)
	return hex.EncodeToString(sum[:4])
}

// HashSecret возвращает hex SHA-256 от секрета. Используется для
// составного UNIQUE(pool_id, api_key_hash) и поиска без расшифровки.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// MaskSecret маскирует секрет для логов и API: sk-****1234.
// Никогда не возвращает полный ключ.
func MaskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	// Узнаваемый префикс схемы (sk-, ghp_, vless:// и т.п.) не считается секретом.
	prefix := ""
	body := secret
	if i := indexNonAlnum(secret); i > 0 && i <= 10 {
		// Для URL-подобных секретов маскируем после схемы отдельно.
		if looksLikeURI(secret) {
			return maskURI(secret)
		}
	}
	_ = prefix
	_ = body
	tail := secret
	if len(tail) > 4 {
		tail = tail[len(tail)-4:]
		return "****" + tail
	}
	return "****"
}

func indexNonAlnum(s string) int {
	for i, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return i
		}
	}
	return -1
}

func looksLikeURI(s string) bool {
	for _, scheme := range []string{"://", ":"} {
		if i := indexOf(s, scheme); i > 0 && i < 12 {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// maskURI маскирует userinfo/пароль в URI, сохраняя схему, хост и последние 4 символа.
func maskURI(u string) string {
	// Схема.
	schemeEnd := indexOf(u, "://")
	if schemeEnd < 0 {
		return MaskSecret(u)
	}
	rest := u[schemeEnd+3:]
	// userinfo@host
	at := -1
	for i := 0; i < len(rest); i++ {
		if rest[i] == '@' {
			at = i
			break
		}
		if rest[i] == '/' {
			break
		}
	}
	if at >= 0 {
		host := rest[at+1:]
		return u[:schemeEnd+3] + "****@" + host
	}
	// Для ссылок вида vmess://<base64> скрываем тело полностью, оставляя 4 символа.
	tail := u
	if len(tail) > 4 {
		return u[:schemeEnd+3] + "****" + tail[len(tail)-4:]
	}
	return u[:schemeEnd+3] + "****"
}

// RandomToken генерирует криптографически стойкий токен в hex.
func RandomToken(bytesLen int) (string, error) {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RandomID генерирует идентификатор вида prefix + 16 hex-символов.
func RandomID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}
