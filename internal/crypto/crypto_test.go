package crypto

import (
	"strings"
	"testing"
	"time"
)

func TestCipherRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadOrCreateMasterKey(dir + "/master.key.dpapi")
	if err != nil {
		t.Fatalf("LoadOrCreateMasterKey: %v", err)
	}
	secret := "sk-opencode-super-secret-key-1234567890"
	blob, err := c.EncryptString(secret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if string(blob) == secret {
		t.Fatal("секрет не должен храниться в открытом виде")
	}
	got, err := c.DecryptString(blob)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if got != secret {
		t.Fatalf("round-trip mismatch: got %q", got)
	}

	// Повторная загрузка того же ключа (DPAPI/файл).
	c2, err := LoadOrCreateMasterKey(dir + "/master.key.dpapi")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got2, err := c2.DecryptString(blob)
	if err != nil {
		t.Fatalf("decrypt after reload: %v", err)
	}
	if got2 != secret {
		t.Fatal("ключ после перезагрузки не расшифровывает данные")
	}
}

func TestCipherUniqueNonce(t *testing.T) {
	c, _ := LoadOrCreateMasterKey(t.TempDir() + "/k")
	b1, _ := c.EncryptString("same")
	b2, _ := c.EncryptString("same")
	if string(b1) == string(b2) {
		t.Fatal("nonce должен быть уникальным для каждого шифрования")
	}
}

func TestHashAndMask(t *testing.T) {
	h1 := HashSecret("sk-abc")
	h2 := HashSecret("sk-abc")
	h3 := HashSecret("sk-abd")
	if h1 != h2 || h1 == h3 {
		t.Fatal("HashSecret должен быть детерминированным и различать секреты")
	}
	if m := MaskSecret("sk-1234567890abcdef"); m != "****cdef" {
		t.Fatalf("mask = %q", m)
	}
	if m := MaskSecret("vless://uuid@host:443?x=1"); !strings.Contains(m, "****@") {
		t.Fatalf("uri mask = %q, должен скрывать userinfo", m)
	}
	if m := MaskSecret(""); m != "" {
		t.Fatal("пустой секрет маскируется пусто")
	}
}

func TestSessionIDFormatAndIsolation(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rawPrefix := time.Date(2026, 6, 1, 11, 59, 0, 0, time.UTC).UnixMilli()
	raw := "ses_" + formatHex12(rawPrefix) + "0123456789abcdef0123456789abcdef"

	id1 := DeriveSessionID(raw, "acc_111", "salt", now)
	id1Again := DeriveSessionID(raw, "acc_111", "salt", now)
	id2 := DeriveSessionID(raw, "acc_222", "salt", now)

	if !strings.HasPrefix(id1, "ses_") {
		t.Fatalf("нет префикса ses_: %q", id1)
	}
	if id1 != id1Again {
		t.Fatal("ID внутри одного аккаунта должен быть стабильным")
	}
	if id1 == id2 {
		t.Fatal("ID разных аккаунтов должны различаться")
	}

	ts1, ok := ParseSessionTimestamp(id1, now)
	if !ok {
		t.Fatalf("таймстемп %q должен быть валидным", id1)
	}
	ts2, ok := ParseSessionTimestamp(id2, now)
	if !ok {
		t.Fatalf("таймстемп %q должен быть валидным", id2)
	}
	// Сдвиг детерминирован и лежит в [-3600,-1] сек.
	diffSec := (ts2 - ts1) / 1000
	shift1 := AccountShiftSeconds("acc_111")
	shift2 := AccountShiftSeconds("acc_222")
	if shift1 < -3600 || shift1 > -1 || shift2 < -3600 || shift2 > -1 {
		t.Fatalf("сдвиг вне диапазона: %d %d", shift1, shift2)
	}
	if (ts1-rawPrefix)/1000 != shift1 {
		t.Fatalf("ожидался сдвиг %d, получен %d", shift1, (ts1-rawPrefix)/1000)
	}
	if diffSec == 0 && shift1 != shift2 {
		t.Fatal("префиксы разных аккаунтов должны различаться")
	}

	// Сгенерированный с нуля ID тоже валиден.
	fresh := DeriveSessionID("", "acc_333", "salt", now)
	if _, ok := ParseSessionTimestamp(fresh, now); !ok {
		t.Fatalf("свежий ID невалиден: %q", fresh)
	}

	// Случайный HMAC на месте таймстемпа отклоняется.
	bad := "ses_deadbeefcafe" + strings.Repeat("a", 48)
	if _, ok := ParseSessionTimestamp(bad, now); ok {
		t.Fatal("deadbeefcafe не должен считаться валидным таймстемпом")
	}

	// Слишком старый таймстемп отклоняется.
	old := "ses_" + formatHex12(time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()) + strings.Repeat("b", 48)
	if _, ok := ParseSessionTimestamp(old, now); ok {
		t.Fatal("таймстемп 2019 года не должен быть валиден")
	}
}

func formatHex12(ms int64) string {
	const hex = "0123456789abcdef"
	out := make([]byte, 12)
	for i := 11; i >= 0; i-- {
		out[i] = hex[ms&0xf]
		ms >>= 4
	}
	return string(out)
}

func TestSyntheticSessionStable(t *testing.T) {
	a := StableSyntheticSession("model=gpt;hello")
	b := StableSyntheticSession("model=gpt;hello")
	c := StableSyntheticSession("model=gpt;bye")
	if a != b {
		t.Fatal("одинаковый фингерпринт -> одинаковая сессия")
	}
	if a == c {
		t.Fatal("разный фингерпринт -> разная сессия")
	}
	if !strings.HasPrefix(a, "ses_") {
		t.Fatal("синтетическая сессия должна иметь префикс ses_")
	}
}

func TestBackupArgon2AES(t *testing.T) {
	plain := []byte(`{"pools":[1,2,3],"ключ":"значение"}`)
	blob, err := BackupSeal(plain, "correct horse battery")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	got, err := BackupOpen(blob, "correct horse battery")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatal("backup round-trip mismatch")
	}
	if _, err := BackupOpen(blob, "wrong password!!"); err == nil {
		t.Fatal("неверный пароль должен отклоняться")
	}
	if _, err := BackupSeal(plain, "short"); err == nil {
		t.Fatal("короткий пароль должен отклоняться")
	}
}
