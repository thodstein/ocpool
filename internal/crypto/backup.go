package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

// Параметры Argon2id для портативных бэкапов (ТЗ п.38).
const (
	backupMagic   = "OCPOOLBK1"
	backupVersion = byte(1)
	argonTime     = 3
	argonMemory   = 64 * 1024 // 64 МиБ
	argonThreads  = 4
	argonKeyLen   = 32
	backupSaltLen = 16
)

// BackupSeal шифрует данные бэкапа паролем: Argon2id -> AES-256-GCM.
// Формат: magic(9) | ver(1) | saltLen(2) | salt | nonce(12) | ciphertext.
func BackupSeal(plaintext []byte, password string) ([]byte, error) {
	if len(password) < 8 {
		return nil, errors.New("пароль бэкапа должен содержать минимум 8 символов")
	}
	salt := make([]byte, backupSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plaintext, []byte(backupMagic))

	out := make([]byte, 0, len(backupMagic)+1+2+len(salt)+len(nonce)+len(ct))
	out = append(out, []byte(backupMagic)...)
	out = append(out, backupVersion)
	saltLen := make([]byte, 2)
	binary.BigEndian.PutUint16(saltLen, uint16(len(salt)))
	out = append(out, saltLen...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// BackupOpen расшифровывает бэкап, созданный BackupSeal.
func BackupOpen(blob []byte, password string) ([]byte, error) {
	magicLen := len(backupMagic)
	if len(blob) < magicLen+3 {
		return nil, errors.New("повреждённый файл бэкапа: слишком короткий")
	}
	if string(blob[:magicLen]) != backupMagic {
		return nil, errors.New("неизвестный формат бэкапа OCPool")
	}
	pos := magicLen
	if blob[pos] != backupVersion {
		return nil, fmt.Errorf("неподдерживаемая версия бэкапа: %d", blob[pos])
	}
	pos++
	saltLen := int(binary.BigEndian.Uint16(blob[pos : pos+2]))
	pos += 2
	if saltLen <= 0 || pos+saltLen > len(blob) {
		return nil, errors.New("повреждённый файл бэкапа: некорректная соль")
	}
	salt := blob[pos : pos+saltLen]
	pos += saltLen

	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(blob) < pos+ns {
		return nil, errors.New("повреждённый файл бэкапа: отсутствует nonce")
	}
	nonce := blob[pos : pos+ns]
	ct := blob[pos+ns:]
	plain, err := gcm.Open(nil, nonce, ct, []byte(backupMagic))
	if err != nil {
		return nil, errors.New("неверный пароль или повреждённый бэкап")
	}
	return plain, nil
}
