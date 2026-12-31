package singbox

import "sync"

// tailBuffer — потокобезопасный буфер последних max байт вывода процесса.
// Реализует io.Writer и используется как cmd.Stdout/cmd.Stderr, чтобы при
// падении sing-box сохранить хвост лога для Status.LastError.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

// newTailBuffer создаёт кольцевой буфер заданного максимального размера.
func newTailBuffer(max int) *tailBuffer {
	if max <= 0 {
		max = maxLogTail
	}
	return &tailBuffer{max: max}
}

// Write добавляет байты, при превышении лимита оставляя только хвост.
func (t *tailBuffer) Write(p []byte) (int, error) {
	if t == nil || len(p) == 0 {
		return len(p), nil
	}
	t.mu.Lock()
	t.buf = append(t.buf, p...)
	if t.max > 0 && len(t.buf) > t.max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	t.mu.Unlock()
	return len(p), nil
}

// String возвращает сохранённый хвост вывода.
func (t *tailBuffer) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
