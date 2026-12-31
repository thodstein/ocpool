//go:build windows

// Package instance реализует Single Instance Named Mutex Windows.
package instance

import (
	"errors"

	"golang.org/x/sys/windows"
)

// MutexName — имя Named Mutex (ТЗ п.4.7).
const MutexName = `Local\OCPool_SingleInstance_v1`

// Lock — удерживаемый Named Mutex.
type Lock struct {
	h windows.Handle
}

// Acquire пытается захватить Named Mutex. Если другой экземпляр уже запущен,
// возвращает (nil, false, nil).
func Acquire(name string) (*Lock, bool, error) {
	if name == "" {
		name = MutexName
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, false, nil
		}
		// CreateMutex может вернуть ERROR_ALREADY_EXISTS как ошибку в некоторых обёртках.
		return nil, false, err
	}
	// Проверяем, не был ли мьютекс создан другим процессом.
	if err := windows.GetLastError(); err == windows.ERROR_ALREADY_EXISTS {
		_ = windows.CloseHandle(h)
		return nil, false, nil
	}
	return &Lock{h: h}, true, nil
}

// Release освобождает мьютекс (вызывается перед самозаменой exe).
func (l *Lock) Release() {
	if l != nil && l.h != 0 {
		_ = windows.ReleaseMutex(l.h)
		_ = windows.CloseHandle(l.h)
		l.h = 0
	}
}
