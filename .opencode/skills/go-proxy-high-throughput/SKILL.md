---
name: go-proxy-high-throughput
description: "Правила реализации высоконагруженного HTTP/SSE/WebSocket-прокси OCPool (internal/proxy, internal/netstack, internal/rotator): OOM-guard буферов, нулевая буферизация SSE, idle-timeout, failover, ring-buffer RPM, EWMA, atomic-метрики и утечки горутин. Применять при написании и ревью data plane, транспортов, стриминга и ротации."
---

# go-proxy-high-throughput — высоконагруженный прокси и data plane OCPool

Навык обязателен при работе с `internal/proxy`, `internal/netstack`, `internal/rotator`, а также с SSE/WebSocket,
буферизацией тел, таймаутами, ретраями и метриками. Цель: прокси не должен быть узким местом, не должен течь
памятью/горутинами и не должен «вечно висеть» на молчащем апстриме.

## 0. Карта уже существующего кода — использовать, не дублировать

Перед новой реализацией перечитай эти файлы и расширяй их, а не создавай параллельные типы:

- `internal/config/config.go` — `DefaultHost=127.0.0.1`, `DefaultPort=18080`, `SeedPools()` (пулы `go` и `zen`),
  `FallbackGoBaseURL`, `UpstreamHost="opencode.ai"`, `DefaultUserAgent="opencode/2.0.21"`, `MinSupportedOCVersion="1.17.0"`.
- `internal/rotator/window.go` — `slidingWindow` (срез меток, retention 60 мин, методы `add/count/oldestInWindow`).
  Для горячего 60-секундного RPM-окна на ключ допустимо заменить внутреннее представление на ring фиксированной
  ёмкости (см. раздел 6), сохранив семантику методов.
- `internal/rotator/metrics.go` — `Metrics` с `atomic.Int64`: `Saved429`, `FailoverRescues`, `HedgeWins`,
  `ProactivePauses`, `CooldownTransitions`; снимок через `Snapshot()`. Новые счётчики добавлять сюда же.
- `internal/rotator/state.go` — `ClassifyFailure(FailureInfo) FailureKind`, `DecideCooldown(...)`,
  `IsSSEErrorChunk([]byte)`, `RetryAfterDuration`, `RateResetDuration`, `EffectiveRPMLimit`. Не писать вторую
  классификацию ошибок в пакете proxy.
- `internal/events/events.go` — `events.Hub`: `Publish` **никогда не блокирует** горячий путь (drop при полном
  буфере подписчика, счётчик `DroppedCount`). SSE Live Logs и дашборд — только через этот хаб.
- `internal/storage/recorder.go` — `Recorder.Record(RecordEvent)` неблокирующий (буфер 16384, batch 50,
  flush 500 мс). **Запрещено** делать INSERT/UPDATE `request_logs`/`accounts` синхронно в горутине запроса.
- `internal/storage/storage.go` — writer-пул на 1 соединение, reader до 8; `Store.Checkpoint` перед заменой exe.

Маршруты data plane (ТЗ п.7.1): `ANY /v1/{path...}` → пул по умолчанию;
`ANY /pool/{pool_id}/v1/{path...}` → конкретный пул; `GET /health`. Управляющий API — `/api/v1/...`.

## 1. Жёсткие правила (P0, нарушение = блок PR)

1. **Общий `http.Client.Timeout` всегда `0`** для прокси-клиентов. Общий таймаут убьёт длинные SSE-стримы и
   reasoning-модели. Используются только гранулярные таймауты транспорта и idle-watchdog (раздел 4).
2. **SSE не буферизуется.** Каждый прочитанный чанк немедленно пишется клиенту и флашится
   (`http.Flusher.Flush()`). Никаких `io.ReadAll` тела ответа, никаких буферов «на весь стрим».
3. **Тело запроса буферизуется только для pre-stream retry** и только через `sync.Pool` + глобальный
   atomic-лимит. Лимит запроса — **16 МиБ**, глобальный лимит параллельных буферов — **128 МиБ**.
   Превышение → **pass-through без retry** (раздел 2).
4. **Отмена апстрима при уходе клиента:** каждый исходящий запрос создаётся с контекстом, производным от
   `r.Context()` (`ctx, cancel := context.WithCancel(r.Context())`; `defer cancel()`). Никаких фоновых
   `context.Background()` для запросов, привязанных к соединению клиента.
5. **Per-Chunk Idle Timeout = 120 c** (`stream_idle_timeout_sec`, настраивается). Таймер сбрасывается после
   каждого полученного от апстрима чанка. Сработал — отменяем upstream-контекст, закрываем тело, помечаем
   ключ `KindTransient` (штраф через `DecideCooldown`), клиенту при возможности пишем ошибку.
6. **После первого байта/чанка, отправленного клиенту, retry запрещён.** Все ретраи и смена ключа — только до
   коммита ответа (статус + заголовки + первый SSE-событийный блок).
7. **Один `http.Transport` на пару «аккаунт + прокси»** (минимум — на аккаунт). Транспорты не шарится между
   API-ключами (изоляция соединений и IP). У каждого транспорта свой `MaxIdleConnsPerHost` и свой
   `IdleConnTimeout: 90s`.
8. **Каждая горутина имеет владельца и путь завершения:** контекст, `errgroup` или `WaitGroup` + `Close()`.
   Запрещены горутины «навсегда» без отмены. Тесты на утечки обязательны (раздел 8).
9. **Метрики горячего пути — только `atomic`** (или существующий `rotator.Metrics`); никаких мьютексов вокруг
   инкремента счётчика на каждый запрос. События в `events.Hub` и `Recorder` — только неблокирующие.
10. **Никаких `panic` в горутинах прокси.** Обязателен `defer recover()` на границе горутины с записью в лог
    через `slog` и инкрементом метрики; упавшая горутина не должна ронять процесс.

## 2. OOM Guard: буферы тел запросов (16 МиБ / 128 МиБ)

### 2.1 Учёт глобального лимита

```go
package proxy

import (
    "errors"
    "sync/atomic"
)

const (
    maxBodyPerRequest = 16 << 20  // 16 МиБ на одно тело
    maxBodyGlobal     = 128 << 20 // 128 МиБ на все параллельные буферы
)

var (
    errBodyTooLarge  = errors.New("body exceeds 16 MiB request buffer limit")
    errGlobalBufLimit = errors.New("global 128 MiB buffer budget exhausted")
)

// bodyBudget — глобальный учёт занятой буферами памяти.
// Использовать один экземпляр на процесс (globalBodyBudget).
type bodyBudget struct{ used atomic.Int64 }

// charge резервирует n байт. CAS-цикл исключает превышение лимита при гонке.
func (b *bodyBudget) charge(n int64) bool {
    if n <= 0 {
        return true
    }
    for {
        cur := b.used.Load()
        if cur+n > maxBodyGlobal {
            return false
        }
        if b.used.CompareAndSwap(cur, cur+n) {
            return true
        }
    }
}

func (b *bodyBudget) release(n int64) {
    if n <= 0 {
        return
    }
    b.used.Add(-n)
}

var globalBodyBudget bodyBudget
```

### 2.2 Пул буферов и чтение тела

Буферы берутся из `sync.Pool`; в пул возвращается только буфер, который больше не нужен всем попыткам
(тело переиспользуется для нескольких попыток через `bytes.NewReader(body)`).

```go
var bodyPool = sync.Pool{
    New: func() any {
        // Стартовая ёмкость 32 КиБ; bytes.Buffer сам вырастет до нужного размера.
        return new(bytes.Buffer)
    },
}

// readRequestBody решает судьбу тела ДО начала чтения там, где это возможно.
// Возврат:
//   - data != nil  — тело безопасно буферизовано; вызывающий обязан releaseBody(data);
//   - passThrough == true — буферизация невозможна/запрещена: проксировать потоково БЕЗ retry.
func readRequestBody(r *http.Request) (data []byte, release func(), passThrough bool, err error) {
    // 1) Известная длина: дешёвый и точный путь.
    if r.ContentLength > 0 {
        if r.ContentLength > maxBodyPerRequest {
            return nil, nil, true, nil // >16 МиБ — всегда pass-through
        }
        if !globalBodyBudget.charge(r.ContentLength) {
            return nil, nil, true, nil // глобальный бюджет исчерпан — pass-through без retry
        }
        buf := bodyPool.Get().(*bytes.Buffer)
        buf.Reset()
        buf.Grow(int(r.ContentLength))
        _, err := io.CopyN(buf, r.Body, r.ContentLength)
        if err != nil {
            globalBodyBudget.release(r.ContentLength)
            bodyPool.Put(buf)
            return nil, nil, false, err
        }
        b := buf.Bytes()
        return b, func() {
            globalBodyBudget.release(int64(len(b)))
            buf.Reset()
            bodyPool.Put(buf)
        }, false, nil
    }

    // 2) ContentLength == 0 (пустое тело).
    if r.ContentLength == 0 {
        return nil, func() {}, false, nil
    }

    // 3) ContentLength < 0 (chunked): читаем с жёстким капом 16 МиБ + 1 байт.
    //    Если кап превышен или глобальный бюджет кончился в процессе —
    //    переходим в pass-through УЖЕ ПРОЧИТАННОГО ПРЕФИКСА + оставшегося тела
    //    через io.MultiReader; такой запрос нельзя ретраить.
    return readChunkedCapped(r.Body) // см. раздел 2.3
}
```

Правила:

- `release` вызывается **ровно один раз** после завершения всех попыток (включая hedge и failover), обычно
  `defer release()` в обработчике.
- Для chunked-тела нельзя сначала полностью прочитать, а потом решать: используйте `io.LimitReader` и
  инкрементальный `charge` по мере роста; при отказе бюджета — префикс уже в памяти, поэтому дальше поток:
  `upstreamBody = io.MultiReader(bytes.NewReader(prefix), r.Body)`, и **никаких повторных попыток**.
- Тело ответа апстрима в память не читается никогда, кроме первого SSE-события для инспекции (раздел 5).

### 2.3 Запрет на retry в pass-through

Если тело ушло в pass-through, флаг `retryAllowed=false`. Pre-stream failover для такого запроса запрещён:
нельзя перечитать клиентский `r.Body` второй раз. Допустима только одна попытка; обрыв — ошибка клиенту.

## 3. Транспорты и таймауты

Канонический конструктор транспорта (per-key):

```go
func newKeyTransport(proxyURL *url.URL, useUTLS bool) (*http.Transport, error) {
    dialer := &net.Dialer{
        Timeout:   15 * time.Second, // DialContext
        KeepAlive: 30 * time.Second,
    }
    tr := &http.Transport{
        DialContext:           dialer.DialContext,
        TLSHandshakeTimeout:  15 * time.Second,
        ResponseHeaderTimeout: 180 * time.Second, // reasoning-модели могут долго думать до первого байта
        IdleConnTimeout:      90 * time.Second,
        MaxIdleConns:          16,
        MaxIdleConnsPerHost:   8, // прогрев HTTP/2 keep-alive на ключ
        MaxConnsPerHost:       0, // без искусственного потолка; конкуренцию ограничивает rotator
        ForceAttemptHTTP2:     true,
        // Ответы не сжимаем повторно: OpenCode шлёт/принимает JSON и SSE;
        // при необходимости brotli/gzip обрабатывает существующая зависимость.
    }
    if proxyURL != nil {
        // http/https/socks5/socks5h dialer через golang.org/x/net/proxy.
        // Для socks5h DNS резолвится на прокси (remote DNS).
        if err := configureProxyDialer(tr, proxyURL); err != nil {
            return nil, err
        }
    }
    if useUTLS {
        // refraction-networking/utls: HelloChrome_Auto для direct/http/socks5 транспортов.
        // uTLS включается ТОЛЬКО по настройке use_utls_chrome (SettingUseUTLS),
        // не для sing-box-исходящих (там fingerprint настраивается в конфиге ядра).
        configureUTLS(tr)
    }
    return tr, nil
}

// Клиент без общего таймаута — обязательно.
func newKeyClient(tr *http.Transport) *http.Client {
    return &http.Client{Transport: tr, Timeout: 0}
}
```

Матрица таймаутов (менять только через настройки, с сохранением значений по умолчанию):

| Параметр                                             | Значение | Где          |
| ---------------------------------------------------- | -------- | ------------ |
| `DialContext.Timeout`                                | 15 c     | transport    |
| `TLSHandshakeTimeout`                                | 15 c     | transport    |
| `ResponseHeaderTimeout`                              | 180 c    | transport    |
| `http.Client.Timeout`                                | **0**    | client       |
| `IdleConnTimeout`                                    | 90 c     | transport    |
| Per-Chunk Idle (`stream_idle_timeout_sec`)           | 120 c    | SSE watchdog |
| Ожидание свободного ключа (`max_wait_exhausted_sec`) | 15 c     | rotator      |
| Hedge delay (`hedge_delay_ms`)                       | 4000 мс  | hedge        |

При пробуждении Windows (см. навык `windows-zero-touch`) вызывается `CloseIdleConnections()` для всех
per-key транспортов — иначе мёртвые keep-alive соединения дадут ложные таймауты.

## 4. SSE: нулевая буферизация и Per-Chunk Idle Timeout

Правильный паттерн — постоянный pump в отдельной горутине, пул буферов, таймер простоя, отмена через контекст.
Таймер сбрасывается на **каждый** чанк; 120 c тишины считаются обрывом.

```go
var sseBufPool = sync.Pool{New: func() any { b := make([]byte, 32<<10); return &b }}

var ErrStreamIdle = errors.New("upstream stream idle timeout")

// pumpSSE копирует src -> dst без буферизации всего стрима, флашит каждый чанк
// и следит за простоем. Возврат ErrStreamIdle означает, что ключ должен получить
// transient-штраф; вызывающий обязан cancel() upstream-контекста и закрыть body.
func pumpSSE(ctx context.Context, dst http.ResponseWriter, src io.Reader, idle time.Duration) error {
    fl, _ := dst.(http.Flusher)

    type job struct {
        buf *[]byte
        n   int
        err error
    }
    jobs := make(chan job, 8)

    pumpCtx, stopPump := context.WithCancel(ctx)
    defer stopPump()

    go func() {
        for {
            bp := sseBufPool.Get().(*[]byte)
            buf := *bp
            n, err := src.Read(buf)
            select {
            case jobs <- job{buf: bp, n: n, err: err}:
            case <-pumpCtx.Done():
                sseBufPool.Put(bp)
                return
            }
            if err != nil {
                return
            }
        }
    }()

    timer := time.NewTimer(idle)
    defer timer.Stop()

    for {
        timer.Reset(idle)
        select {
        case <-ctx.Done():
            return ctx.Err() // клиент ушёл — upstream уже отменён через родительский ctx
        case <-timer.C:
            return ErrStreamIdle // молчание между чанками дольше idle
        case j := <-jobs:
            if j.n > 0 {
                if _, werr := dst.Write((*j.buf)[:j.n]); werr != nil {
                    sseBufPool.Put(j.buf)
                    return werr // клиент закрылся
                }
                if fl != nil {
                    fl.Flush() // немедленно, каждый чанк
                }
            }
            sseBufPool.Put(j.buf)
            if j.err != nil {
                if errors.Is(j.err, io.EOF) {
                    return nil
                }
                return j.err
            }
        }
    }
}
```

Требования:

- Перед первым `Write` заголовки ответа уже должны быть закоммичены (см. раздел 5 про инспекцию первого чанка).
- Если `Flusher` недоступен (тестовый `ResponseRecorder` без flush) — это не причина буферизовать: в проде
  `http.ResponseWriter` реализует `Flusher`; в тестах использовать `httptest.NewRecorder` и вручную вызывать
  flush или тестовый `Flusher`.
- Для WebSocket (`github.com/coder/websocket`) действует тот же принцип: контекст чтения с idle-таймером,
  `websocket.Close` при выходе, никаких накоплений сообщений; `Connection: Upgrade` пробрасывается только при
  валидном handshake (см. `opencode-protocol-guard`).

## 5. Pre-Stream Failover и инспекция первого SSE-чанка

### 5.1 Когда можно ретраить

До отправки ответа клиенту повтор на другом ключе разрешён для:

- статусов `429, 401, 402, 403, 500, 502, 503, 504, 529`;
- сетевых ошибок (`dial`, `connection reset`, `EOF` до заголовков);
- срабатывания idle-watchdog **до** первого чанка;
- SSE-ответа `200`, если **первое событие** содержит маркеры ошибки.

`max_retries` по умолчанию = число активных ключей в пуле, но не более **10**. Каждая попытка — через
`rotator`-выбор следующего ключа; один и тот же ключ в рамках одного входящего запроса не используется дважды
(если только это не единственный ключ и retry разрешён политикой).

### 5.2 Инспекция первого SSE-события

Для `Content-Type: text/event-stream` при `200 OK`:

1. Читаем из апстрима до первого разделителя события (`\n\n`), но не более ограниченного префикса (например,
   64 КиБ) и с тем же idle-таймером 120 c.
2. Проверяем через `rotator.IsSSEErrorChunk(prefix)` (маркеры: `"type":"error"`, `FreeUsageLimitError`,
   `rate_limit_error`, `insufficient_quota`, `overloaded_error`).
3. Если ошибка — **клиенту ничего не отправляем**: классифицируем через `rotator.ClassifyFailure`
   (`FailureInfo{Status:200, Body: prefix}`), применяем `DecideCooldown`, увеличиваем
   `Metrics.FailoverRescues` и повторяем на другом ключе.
4. Если событие чистое — коммитим статус/заголовки, пишем префикс, `Flush()`, дальше — `pumpSSE`.

Буфер первого события — временный, не путать с OOM-буфером тела запроса; он ограничен и живёт только до
коммита.

### 5.3 Отмена и hedge

Для hedge («Турбо-дубль»):

- Копия запроса запускается только для моделей из `hedge_models` (или быстрых не-reasoning моделей), только
  если в пуле есть второй свободный `ACTIVE` ключ с другим прокси/IP и `hedge_enabled=true`.
- Задержка `hedge_delay_ms` (по умолчанию 4000). Побеждает первый валидный поток; контекст проигравшего
  немедленно `cancel()`, его тело закрывается, соединение возвращается в пул.
- Учитывать победу в `Metrics.HedgeWins`; в `request_logs.hedged=1` — через `Recorder`, не синхронно.

## 6. Sliding Window RPM (ring buffer), EWMA, atomic

### 6.1 Кольцо меток для RPM

Фиксированная ёмкость (например, 2048 меток на ключ — с запасом для free-tier RPM; при необходимости
ёмкость задаётся константой). Кольцо не аллоцирует на горячем пути после инициализации.

```go
package rotator

import (
    "sync"
    "time"
)

// rpmRing — потокобезопасное кольцо меток времени запросов одного ключа.
// Хранит монотонные unix-nano; старые метки перезаписываются.
type rpmRing struct {
    mu    sync.Mutex
    slots []int64
    head  int // индекс самой старой занятой ячейки
    size  int // число занятых ячеек
}

func newRPMRing(capacity int) *rpmRing {
    if capacity < 64 {
        capacity = 64
    }
    return &rpmRing{slots: make([]int64, capacity)}
}

func (r *rpmRing) add(now time.Time) {
    r.mu.Lock()
    if r.size == len(r.slots) {
        // Кольцо полно: затираем самую старую метку, сдвигаем head.
        r.slots[r.head] = now.UnixNano()
        r.head = (r.head + 1) % len(r.slots)
    } else {
        idx := (r.head + r.size) % len(r.slots)
        r.slots[idx] = now.UnixNano()
        r.size++
    }
    r.mu.Unlock()
}

// countSince возвращает число меток не старше d. Заодно лениво вытесняет старые.
func (r *rpmRing) countSince(now time.Time, d time.Duration) int {
    cutoff := now.Add(-d).UnixNano()
    r.mu.Lock()
    defer r.mu.Unlock()
    n := 0
    for i := 0; i < r.size; i++ {
        idx := (r.head + i) % len(r.slots)
        if r.slots[idx] >= cutoff {
            n++
        }
    }
    return n
}

// oldest возвращает самую старую метку в окне (для расчёта момента освобождения слота).
func (r *rpmRing) oldest(now time.Time, d time.Duration) (time.Time, bool) {
    cutoff := now.Add(-d).UnixNano()
    r.mu.Lock()
    defer r.mu.Unlock()
    for i := 0; i < r.size; i++ {
        idx := (r.head + i) % len(r.slots)
        if ts := r.slots[idx]; ts >= cutoff {
            return time.Unix(0, ts), true
        }
    }
    return time.Time{}, false
}
```

Правила применения:

- 60-секундное окно RPM: `countSince(now, time.Minute)`. Если достигнут `EffectiveRPMLimit(account, pool)`
  или заголовок `x-ratelimit-remaining-requests == 0` — ключ в `SOFT_RPM_PAUSED` до `oldest(...)+60s`;
  инкремент `Metrics.ProactivePauses` и `Metrics.Saved429`.
- Заголовки `x-ratelimit-limit-requests`, `x-ratelimit-remaining-requests`, `x-ratelimit-reset-requests`,
  `x-ratelimit-remaining-tokens` читаются после каждого ответа и обновляют `learned_rpm_limit` (автообучение:
  если сервер ответил 429 после K запросов в минуту, `learned_rpm_limit = K-1`).
- Для `least_used` нужно 60-минутное окно — существующий `slidingWindow` в `window.go`; не смешивать его с
  RPM-кольцом и не плодить третьи реализации.

### 6.2 EWMA TTFB (alpha = 0.3)

```go
type ewmaTTFB struct {
    mu     sync.Mutex
    value  float64
    seeded bool
}

func (e *ewmaTTFB) Observe(ttfbMS float64) float64 {
    const alpha = 0.3
    e.mu.Lock()
    defer e.mu.Unlock()
    if !e.seeded {
        e.value, e.seeded = ttfbMS, true
    } else {
        e.value = alpha*ttfbMS + (1-alpha)*e.value
    }
    return e.value
}
```

Хранить значение в `accounts.ewma_ttfb_ms` (через batch/периодический flush, не на каждый чих); в выборе
ключа (`burst_sticky` spillover, `least_used` при равенстве нагрузки) приоритет — минимальному EWMA.

### 6.3 События и логирование

- Живые события — только `events.Hub.Publish(...)` (типы `TypeRequest`, `TypeSwitch`, `TypeState`,
  `TypeDashboard` и т.д.). `Publish` не блокирует; не добавлять в него синхронных подписчиков с тяжёлой работой.
- Структурированный лог — `log/slog`; секреты только через `crypto.MaskSecret` / `crypto.HashSession`.
- Метрики дашборда собираются из atomic-снимков + агрегатов БД; не хранить «текущий RPM» как обычное поле
  без atomic/мьютекса.

## 7. Горячий путь: что запрещено

- Синхронные SQL-запросы в обработчике прокси (всё через `Recorder`).
- `http.Get`/`http.Post` с дефолтным `http.DefaultClient` (у него нет нужных таймаутов и общий транспорт).
- `io.ReadAll` тела ответа апстрима (кроме ограниченной инспекции первого SSE-события и JSON-ошибок до
  коммита — с лимитом, например 1 МиБ).
- Создание нового `http.Transport` на каждый запрос (утечка idle-соединений и потеря keep-alive).
- Логирование полных `Authorization`, `x-api-key`, `x-opencode-session`, `prompt_cache_key`, тел с ключами.
- Отправка события в канал без `select/default` на горячем пути (см. `events.Hub` и `Recorder`).
- Ретрай после того, как клиенту отправлен хотя бы один байт ответа.
- Общий `context.Background()` для запросов, живущих в рамках клиентского соединения.

## 8. Тестирование под `-race` и проверка утечек

Обязательные тесты для `internal/proxy` (когда пакет создаётся):

1. Mock upstream на `httptest.Server`: обычный JSON, SSE-поток с задержками между чанками, «молчащий»
   сервер (проверка idle 120 c — в тесте подменить таймаут на ~50 мс через конфиг), ошибки 429/402/403/500.
2. 50–100 параллельных горутин через `errgroup`; прогон с `-race`; проверка отсутствия гонок и блокировок.
3. OOM-guard: параллельные тела >128 МиБ суммарно → часть идёт в pass-through, `used` возвращается к 0
   после завершения; тело >16 МиБ сразу pass-through.
4. Failover: первый ключ отдаёт 429 до стрима → клиент получает ответ второго ключа и ровно один коммит;
   SSE-ошибка в первом чанке → прозрачный повтор; ошибка после первого чанка → без ретрая.
5. Hedge: медленный ключ #1 (задержка > hedge_delay), быстрый #2 → ответ #2, контекст #1 отменён
   (проверить через `ctx.Done()` на mock-сервере).
6. Утечка горутин: `before := runtime.NumGoroutine()`, серия запросов, `Shutdown` серверов и транспортов,
   `Eventually` (опрос в течение 2 c) → `runtime.NumGoroutine()` возвращается к `before` с допуском на
   runtime-горутины.
7. Ring RPM: параллельные `add`/`countSince` под `-race`; граничные случаи пустого/полного кольца;
   вытеснение старых меток.

Шаблон проверки утечки:

```go
func TestNoGoroutineLeak(t *testing.T) {
    before := runtime.NumGoroutine()
    // ... поднять сервер, сделать N запросов, закрыть клиентов и транспорты ...
    deadline := time.Now().Add(2 * time.Second)
    for time.Now().Before(deadline) {
        if runtime.NumGoroutine() <= before+2 { // допуск на фоновые горутины runtime
            return
        }
        time.Sleep(20 * time.Millisecond)
    }
    t.Fatalf("goroutine leak: before=%d after=%d", before, runtime.NumGoroutine())
}
```

## 9. Чек-лист перед завершением задачи по этому навыку

- [ ] `go build ./...` и `go vet ./...` зелёные.
- [ ] `go test -race ./...` зелёный (локально включить CGO: dev-скрипт ставит `CGO_ENABLED=0`, а race требует gcc;
      в `D:\tools\mingw64\bin` уже есть gcc — поэтому для теста переопределить `$env:CGO_ENABLED="1"`).
- [ ] Нет нового `http.Client{}` без `Timeout:0`-осознанности и гранулярных таймаутов.
- [ ] SSE флашится каждый чанк; idle-таймер и отмена апстрима работают.
- [ ] Буферы тел проходят через `bodyBudget` + `sync.Pool`; все `release` парны; pass-through не ретраится.
- [ ] Все горутины имеют контекст/WaitGroup; тест на утечки и `-race` пройдены.
- [ ] Метрики atomic, события через `events.Hub`, записи БД через `Recorder`.
- [ ] Секреты не попадают в логи/SSE/ошибки (маскирование через `crypto`).
- [ ] Кроссплатформенная компиляция не сломана (`GOOS=linux go build ./...`).

## 10. Команды проверки

Все команды локального PowerShell начинаются с подключения dev-окружения (перенос `GOCACHE/GOMODCACHE/TEMP`
на диск D:). Префикс обязателен в этой машине.

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...
```

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go vet ./...
```

Race-тесты (поверх dev-скрипта включаем CGO для race-детектора; gcc уже в PATH через скрипт):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./...
```

Только пакет прокси/ротатора с подробным выводом:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 -v ./internal/proxy/... ./internal/rotator/...
```

Проверка отсутствия утечек и гонок в конкретном тесте:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 -run "TestSSE|TestFailover|TestHedge|TestRPM|TestLeak" ./internal/proxy/... ./internal/rotator/...
```

Кроссплатформенная компиляция (проверка build-тегов; после проверки вернуть GOOS):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; $env:GOOS="linux"; go build ./...; $code=$LASTEXITCODE; Remove-Item Env:GOOS; exit $code
```

Проверка форматирования (вывод должен быть пустым):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; gofmt -l internal cmd
```

Нагрузочный прогон smoke (после появления `cmd/ocpool` и запуска на 18080; 200 параллельных запросов):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 -run TestHighThroughput -v ./internal/proxy/...
```
