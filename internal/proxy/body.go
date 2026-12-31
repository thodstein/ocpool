package proxy

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
)

// Параметры буферизации тел запросов (ТЗ п.4.2.18).
const (
	defaultPerRequestLimit = 16 << 20  // 16 МиБ на запрос
	defaultGlobalLimit     = 128 << 20 // 128 МиБ суммарно
)

// bodyGuard управляет буферизацией тел с глобальным лимитом RAM и sync.Pool.
type bodyGuard struct {
	perRequest int64
	globalMax  int64
	current    atomic.Int64
	pool       sync.Pool
}

func newBodyGuard(perRequest, globalMax int64) *bodyGuard {
	if perRequest <= 0 {
		perRequest = defaultPerRequestLimit
	}
	if globalMax <= 0 {
		globalMax = defaultGlobalLimit
	}
	g := &bodyGuard{perRequest: perRequest, globalMax: globalMax}
	g.pool.New = func() any { return new(bytes.Buffer) }
	return g
}

// acquire пытается занять n байт глобального бюджета.
func (g *bodyGuard) acquire(n int64) bool {
	for {
		cur := g.current.Load()
		if cur+n > g.globalMax {
			return false
		}
		if g.current.CompareAndSwap(cur, cur+n) {
			return true
		}
	}
}

func (g *bodyGuard) release(n int64) {
	g.current.Add(-n)
}

// bufferedBody — результат чтения тела.
type bufferedBody struct {
	data        []byte
	buf         *bytes.Buffer // возвращается в пул после использования
	guarded     bool          // нужно ли release(n)
	size        int64
	passThrough bool      // тело нельзя буферизовать — поток идёт напрямую
	reader      io.Reader // для pass-through (может включать уже прочитанный префикс)
}

// Release возвращает буфер в пул и освобождает глобальный бюджет.
func (b *bufferedBody) Release(g *bodyGuard) {
	if b == nil {
		return
	}
	if b.guarded {
		g.release(b.size)
	}
	if b.buf != nil {
		b.buf.Reset()
		g.pool.Put(b.buf)
	}
}

// ReadBody решает, буферизовать ли тело, и читает его.
//   - Если тело маленькое и глобальный бюджет позволяет — читает полностью (для retry).
//   - Если тело большое или бюджет исчерпан — возвращает passThrough=true и reader,
//     который можно передать в запрос без retry.
//
// contentLength — значение Content-Length (может быть -1).
func (g *bodyGuard) ReadBody(r io.Reader, contentLength int64) (*bufferedBody, error) {
	// Явно большое тело — сразу pass-through.
	if contentLength > g.perRequest {
		return &bufferedBody{passThrough: true, reader: r}, nil
	}

	// Известная длина: проверяем глобальный бюджет до чтения.
	if contentLength >= 0 {
		if !g.acquire(contentLength) {
			return &bufferedBody{passThrough: true, reader: r}, nil
		}
		buf := g.pool.Get().(*bytes.Buffer)
		buf.Reset()
		_, err := io.CopyN(buf, r, contentLength)
		if err != nil && err != io.EOF {
			g.release(contentLength)
			buf.Reset()
			g.pool.Put(buf)
			return nil, err
		}
		return &bufferedBody{
			data:    buf.Bytes(),
			buf:     buf,
			guarded: true,
			size:    contentLength,
		}, nil
	}

	// Неизвестная длина (chunked): читаем до лимита+1, чтобы детектировать превышение.
	buf := g.pool.Get().(*bytes.Buffer)
	buf.Reset()
	lr := io.LimitReader(r, g.perRequest+1)
	n, err := io.Copy(buf, lr)
	if err != nil {
		buf.Reset()
		g.pool.Put(buf)
		return nil, err
	}
	if n > g.perRequest {
		// Тело больше лимита: восстанавливаем поток как префикс + остаток.
		prefix := append([]byte(nil), buf.Bytes()...)
		buf.Reset()
		g.pool.Put(buf)
		return &bufferedBody{
			passThrough: true,
			reader:      io.MultiReader(bytes.NewReader(prefix), r),
		}, nil
	}
	// Помещаем фактический размер в глобальный бюджет.
	if !g.acquire(n) {
		// Бюджет исчерпан — но мы уже прочитали в пул-буфер; отдаём данные как
		// одноразовый pass-through reader без retry и без удержания бюджета.
		data := buf.Bytes()
		return &bufferedBody{
			passThrough: true,
			reader:      bytes.NewReader(data),
			buf:         buf,
		}, nil
	}
	return &bufferedBody{
		data:    buf.Bytes(),
		buf:     buf,
		guarded: true,
		size:    n,
	}, nil
}
