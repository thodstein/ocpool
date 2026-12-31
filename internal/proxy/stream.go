package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// usageTracker извлекает токены из SSE-потока, не буферизуя весь ответ.
// Хранит только скользящий хвост последних 64 КиБ — usage приходит в финальных событиях.
type usageTracker struct {
	tail       []byte
	prompt     int
	completion int
}

const usageTailMax = 64 << 10

func (u *usageTracker) write(p []byte) {
	u.tail = append(u.tail, p...)
	if len(u.tail) > usageTailMax {
		u.tail = u.tail[len(u.tail)-usageTailMax:]
	}
	// Обрабатываем полные строки из хвоста.
	for {
		idx := bytes.IndexByte(u.tail, '\n')
		if idx < 0 {
			break
		}
		line := u.tail[:idx]
		u.tail = u.tail[idx+1:]
		u.parseLine(line)
	}
}

func (u *usageTracker) parseLine(line []byte) {
	s := strings.TrimSpace(string(line))
	if !strings.HasPrefix(s, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(s, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	if !gjson.Valid(payload) {
		return
	}
	// OpenAI chat/responses.
	if v := gjson.Get(payload, "usage.prompt_tokens"); v.Exists() {
		u.prompt = maxInt(u.prompt, int(v.Int()))
	}
	if v := gjson.Get(payload, "usage.completion_tokens"); v.Exists() {
		u.completion = maxInt(u.completion, int(v.Int()))
	}
	if v := gjson.Get(payload, "usage.input_tokens"); v.Exists() {
		u.prompt = maxInt(u.prompt, int(v.Int()))
	}
	if v := gjson.Get(payload, "usage.output_tokens"); v.Exists() {
		u.completion = maxInt(u.completion, int(v.Int()))
	}
	// Anthropic message_start / message_delta.
	if v := gjson.Get(payload, "message.usage.input_tokens"); v.Exists() {
		u.prompt = maxInt(u.prompt, int(v.Int()))
	}
	if v := gjson.Get(payload, "usage.output_tokens"); v.Exists() {
		u.completion = maxInt(u.completion, int(v.Int()))
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// streamResult — итог передачи потока клиенту.
type streamResult struct {
	promptTokens     int
	completionTokens int
	idleTimedOut     bool
	clientCanceled   bool
	bytesWritten     int64
}

// copyStream немедленно флашит каждый чанк и следит за простоем между чанками.
// onChunk (если задан) получает каждый чанк для учёта usage/логов.
// idleCtx отменяется при idle-таймауте (это отменяет и upstream-запрос).
func copyStream(dst http.ResponseWriter, src io.Reader, idle time.Duration, idleCancel context.CancelFunc, clientCtx context.Context, onChunk func([]byte)) streamResult {
	flusher, _ := dst.(http.Flusher)
	buf := make([]byte, 32*1024)
	chunks := make(chan readResult, 16)
	stop := make(chan struct{})
	defer close(stop)

	go func() {
		for {
			n, err := src.Read(buf)
			if n > 0 {
				data := make([]byte, n)
				copy(data, buf[:n])
				select {
				case chunks <- readResult{data: data}:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case chunks <- readResult{err: err}:
				case <-stop:
				}
				return
			}
		}
	}()

	tracker := &usageTracker{}
	var written int64
	timer := time.NewTimer(idle)
	defer timer.Stop()

	for {
		select {
		case <-clientCtx.Done():
			return streamResult{promptTokens: tracker.prompt, completionTokens: tracker.completion, clientCanceled: true, bytesWritten: written}
		case <-timer.C:
			if idleCancel != nil {
				idleCancel()
			}
			return streamResult{promptTokens: tracker.prompt, completionTokens: tracker.completion, idleTimedOut: true, bytesWritten: written}
		case c := <-chunks:
			if len(c.data) > 0 {
				n, werr := dst.Write(c.data)
				written += int64(n)
				if onChunk != nil {
					onChunk(c.data)
				}
				tracker.write(c.data)
				if flusher != nil {
					flusher.Flush()
				}
				if werr != nil {
					return streamResult{promptTokens: tracker.prompt, completionTokens: tracker.completion, clientCanceled: true, bytesWritten: written}
				}
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idle)
			}
			if c.err != nil {
				if c.err == io.EOF {
					return streamResult{promptTokens: tracker.prompt, completionTokens: tracker.completion, bytesWritten: written}
				}
				// Контекст отменён idle-таймаутом или клиентом.
				return streamResult{promptTokens: tracker.prompt, completionTokens: tracker.completion, bytesWritten: written}
			}
		}
	}
}

type readResult struct {
	data []byte
	err  error
}

// firstEventReader возвращает первый SSE-чанк/событие и reader для продолжения.
// Мы читаем до первого двойного перевода строки (конец первого события) либо
// до maxPrefix, чтобы не буферизовать большой ответ.
func readFirstSSEEvent(body io.Reader) (prefix []byte, rest io.Reader, err error) {
	const maxPrefix = 64 << 10
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, rerr := body.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if idx := indexEventEnd(buf); idx >= 0 {
				cut := idx
				prefix = buf[:cut]
				tail := buf[cut:]
				return prefix, io.MultiReader(bytes.NewReader(tail), body), nil
			}
			if len(buf) >= maxPrefix {
				return buf, body, nil
			}
		}
		if rerr != nil {
			if rerr == io.EOF && len(buf) > 0 {
				return buf, bytes.NewReader(nil), nil
			}
			return buf, body, rerr
		}
	}
}

// indexEventEnd ищет конец первого SSE-события: "\n\n" или "\r\n\r\n".
func indexEventEnd(b []byte) int {
	if i := bytes.Index(b, []byte("\n\n")); i >= 0 {
		return i + 2
	}
	if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
		return i + 4
	}
	return -1
}
