//go:build windows

package crypto

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modCrypt32         = syscall.NewLazyDLL("crypt32.dll")
	modKernel32        = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtect   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotect = modCrypt32.NewProc("CryptUnprotectData")
	procLocalFree      = modKernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(d []byte) *dataBlob {
	if len(d) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{cbData: uint32(len(d)), pbData: &d[0]}
}

func (b *dataBlob) toBytes() []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

// ProtectMasterKey шифрует мастер-ключ через DPAPI (CurrentUser).
// Дополнительная энтропия привязывает блоб к приложению OCPool.
func ProtectMasterKey(key []byte) ([]byte, error) {
	entropy := []byte("OCPool-master-key-v1")
	in := newBlob(key)
	out := &dataBlob{}
	ent := newBlob(entropy)
	r, _, err := procCryptProtect.Call(
		uintptr(unsafe.Pointer(in)),
		0,
		uintptr(unsafe.Pointer(ent)),
		0,
		0,
		0x1, // CRYPTPROTECT_UI_FORBIDDEN
		uintptr(unsafe.Pointer(out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return out.toBytes(), nil
}

// UnprotectMasterKey расшифровывает DPAPI-блоб мастер-ключа.
func UnprotectMasterKey(blob []byte) ([]byte, error) {
	entropy := []byte("OCPool-master-key-v1")
	in := newBlob(blob)
	out := &dataBlob{}
	ent := newBlob(entropy)
	r, _, err := procCryptUnprotect.Call(
		uintptr(unsafe.Pointer(in)),
		0,
		uintptr(unsafe.Pointer(ent)),
		0,
		0,
		0x1, // CRYPTPROTECT_UI_FORBIDDEN
		uintptr(unsafe.Pointer(out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return out.toBytes(), nil
}
