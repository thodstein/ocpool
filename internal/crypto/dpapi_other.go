//go:build !windows

package crypto

// На не-Windows платформах (используются для кроссплатформенной совместимости
// ядра и тестов на Linux CI) DPAPI отсутствует. Мастер-ключ хранится в файле
// с правами 0600 (права выставляет вызывающий код при создании файла);
// целевая ОС продукта — Windows, где используется настоящая DPAPI.
func ProtectMasterKey(key []byte) ([]byte, error) {
	return key, nil
}

func UnprotectMasterKey(blob []byte) ([]byte, error) {
	return blob, nil
}
