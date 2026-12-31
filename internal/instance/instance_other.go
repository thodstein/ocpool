//go:build !windows

// Package instance — кроссплатформенная реализация без Named Mutex.
package instance

// MutexName — имя мьютекса (используется как основа lock-файла).
const MutexName = "OCPool_SingleInstance_v1"

// Lock — удерживаемая блокировка.
type Lock struct {
	release func()
}

// Acquire на не-Windows всегда успешен (целевая платформа продукта — Windows).
func Acquire(_ string) (*Lock, bool, error) {
	return &Lock{}, true, nil
}

// Release освобождает блокировку.
func (l *Lock) Release() {
	if l != nil && l.release != nil {
		l.release()
		l.release = nil
	}
}
