---
name: opencode-protocol-guard
description: "Строгие правила совместимости с протоколом OpenCode для OCPool: нерушимая изоляция встроенных провайдеров и auth.json, валидация User-Agent, HMAC-изоляция x-opencode-session, dual auth заголовки, защита от 403 FreeTierError, матрица заголовков, запрет правки тел /messages и /responses, неразрушающий JSONC-патчинг. Применять при изменении proxy-заголовков, сессий, авторизации, JSONC-патчера и интеграции с opencode.json."
---

# opencode-protocol-guard — гвард протокола OpenCode

Навык обязателен для `internal/proxy`, `internal/opencode`, заголовков, авторизации, сессий и патчинга
`opencode.json`/`opencode.jsonc`. Цена ошибки здесь — сломанные **платные** сессии пользователя или массовый
`403 FreeTierError`/`400 MissingSessionID`. Любое правило этого навыка — P0.

Каноническая реализация уже частично существует:

- `internal/crypto/session.go` — `DeriveSessionID(rawSessionID, accountID, salt, now)`,
  `AccountShiftSeconds(accountID)`, `ParseSessionTimestamp(id, now)`, `StableSyntheticSession(fp)`,
  `HashSession(raw)`, константа `SessionPrefix = "ses_"`.
- `internal/config/config.go` — `DefaultUserAgent = "opencode/2.0.21"`, `MinSupportedOCVersion = "1.17.0"`,
  `SeedPools()` (go: `https://opencode.ai/zen/go/v1`, canonical `opencode-go`, dual auth;
  zen: `https://opencode.ai/zen/v1`, canonical `opencode`, dual auth), `FallbackGoBaseURL`.
- `internal/rotator/state.go` — `ClassifyFailure`, `DecideCooldown`, маркеры `FreeTierError`,
  `IsSSEErrorChunk`.
- `internal/storage/settings.go` — `SettingSessionSalt = "local_session_salt"`,
  `SettingDualAuthPools = "dual_auth_pools"`.

Расширяй эти места, не создавай параллельных алгоритмов.

## 1. Главный инвариант изоляции платных сессий (нельзя нарушать никогда)

OCPool — **только добавляющий** прокси. Он не имеет права перехватывать или изменять существующий трафик
встроенных провайдеров.

### 1.1 Запрещено (абсолютный список)

- Изменять, удалять, переименовывать, «чинить» встроенные провайдеры `opencode` и `opencode-go` в любом
  `opencode.json`/`opencode.jsonc`.
- Читать с целью перезаписи или изменять файл `auth.json` OpenCode (допускается только чтение для
  диагностики? — **нет**: по умолчанию не читать и не парсить `auth.json` вообще; OCPool работает только со
  своими ключами из БД).
- Изменять глобальные/пользовательские переменные окружения `OPENCODE_API_KEY`, `HTTP_PROXY`, `HTTPS_PROXY`,
  `ALL_PROXY`, `NO_PROXY` в системе, в shell-профилях или в окружении запускаемого OpenCode.
- Подменять системный прокси Windows (WinINET) или глобальные настройки сети ради перехвата трафика
  `opencode.ai`.
- Прописывать OCPool как системный/глобальный HTTP-прокси. Единственная точка входа — кастомный провайдер
  с `baseURL` на `http://127.0.0.1:<порт>/...`.
- Трогать любые файлы OpenCode, кроме `opencode.json`/`opencode.jsonc` (и только ветки
  `providers.opencode-free-pool` (V2) / `provider.opencode-free-pool` (V1)).

### 1.2 Разрешённый механизм изоляции

- Добавляется **отдельный** кастомный провайдер `opencode-free-pool` (для пула `go`; для zen может
  использоваться `opencode-free-pool-zen` — см. `config.SeedPools()`).
- `baseURL` указывает на локальный OCPool: `http://127.0.0.1:18080/pool/go/v1` и
  `http://127.0.0.1:18080/pool/zen/v1` (порт — фактический из `data/runtime.json`, с учётом fallback).
- Выбор между платным `opencode`/`opencode-go` и бесплатным пулом остаётся за пользователем через
  штатный выбор модели в OpenCode. OCPool не меняет дефолтную модель и не делает себя провайдером по умолчанию
  за пределами своей ветки.
- При выключенном/удалённом OCPool конфиг OpenCode обязан оставаться валидным, а платные модели — работать
  напрямую. Поэтому патчер никогда не удаляет чужие секции и не оставляет битый JSONC.

### 1.3 Железный тест изоляции (обязателен для `internal/opencode`)

Для каждой найденной копии `opencode.jsonc`/`opencode.json`:

1. Снять хеш и бэкап до патча.
2. Применить sync (dry-run и real).
3. Утвердить: все байты/комментарии вне ветки `opencode-free-pool` идентичны исходнику (сравнение через
   JSONC-разбор + текстовые блоки комментариев; см. раздел 8).
4. Откатить через rollback и убедиться, что файл побайтово равен бэкапу (для rollback из бэкапа) либо что
   удалена только добавленная ветка, а пользовательские правки внутри неё сохранены по политике.
5. Отдельный тест: в конфиге уже есть `providers.opencode` и `providers.opencode-go` с ключами и
   комментариями — после патча они не меняются ни на символ.

## 2. User-Agent: semver-гвард

Сервер OpenCode требует корректный semver в `User-Agent`: версия **>= 1.17.0** либо мажор **2.x**.
Строки вида `Go-http-client/1.1` и `git-describe...` **блокируются** (вызывают отказ).

### 2.1 Правила

- Входящий `User-Agent` проверяется до отправки апстрима.
- Если UA отсутствует, содержит `Go-http-client`, начинается/содержит `git-describe`, либо его версия меньше
  `1.17.0` и не является мажором `2` — подставляется `config.DefaultUserAgent` (`opencode/2.0.21`).
- Допускается автоопределение установленного OpenCode через `opencode --version` (с таймаутом ~2 c и
  кэшированием), но при любой ошибке/несемвере — жёсткий fallback на `opencode/2.0.21`. Сетевые вызовы для
  определения версии запрещены.
- Валидный клиентский UA пробрасывается как есть (не перезаписывать рабочий `opencode/x.y.z`).

### 2.2 Канонический проверяльщик

```go
package proxy

import (
    "regexp"
    "strconv"
    "strings"

    "ocpool/internal/config"
)

// uaVersionRe вытаскивает версию после первого '/': opencode/1.18.3,
// opencode/2.0.21, а также возможные суффиксы (-rc.1 и т.п. отрезаем).
var uaVersionRe = regexp.MustCompile(`/(\d+)\.(\d+)\.(\d+)`)

// sanitizeUserAgent возвращает UA, безопасный для отправки в opencode.ai.
func sanitizeUserAgent(in string) string {
    ua := strings.TrimSpace(in)
    low := strings.ToLower(ua)
    if ua == "" ||
        strings.Contains(low, "go-http-client") ||
        strings.Contains(low, "git-describe") ||
        strings.HasPrefix(low, "git/") {
        return config.DefaultUserAgent
    }
    m := uaVersionRe.FindStringSubmatch(ua)
    if m == nil {
        // Нет semver после '/': неизвестный клиент — не рискуем.
        return config.DefaultUserAgent
    }
    major, _ := strconv.Atoi(m[1])
    minor, _ := strconv.Atoi(m[2])
    patch, _ := strconv.Atoi(m[3])

    if major == 2 {
        return ua // любая 2.x
    }
    if major == 1 && (minor > 17 || (minor == 17 && patch >= 0)) {
        // >= 1.17.0 (учитываем и будущие 1.18+).
        if minor > 17 || patch >= 0 {
            return ua
        }
    }
    if major > 2 {
        return ua // будущие мажоры не понижаем
    }
    return config.DefaultUserAgent
}
```

> Примечание: условие `minor == 17 && patch >= 0` всегда истинно для распарсенной версии; оставляйте
> сравнение явным и расширяйте при появлении 3.x. Не используйте внешний semver-пакет без необходимости:
> регулярного выражения и числового сравнения достаточно.

Тесты (table-driven) обязательны: `opencode/1.17.0`, `opencode/1.17.5`, `opencode/1.18.0`, `opencode/2.0.21`,
`opencode/3.1.0` — пропуск; `opencode/1.16.9`, `Go-http-client/1.1`, `git-describe v1.2.3`, `curl/8.0`,
пустая строка — замена на fallback.

## 3. `x-opencode-session`: формат и HMAC-изоляция (защита 403 и корреляции)

### 3.1 Точный формат

```
ses_<12_hex_валидного_мс_таймстемпа><hmac_suffix>
```

- Префикс `ses_` (константа `crypto.SessionPrefix`).
- Первые **12 hex-символов после `ses_`** — миллисекундный таймстемп в hex, правдоподобный в пределах ~1 года
  (см. `crypto.ParseSessionTimestamp`: нижняя граница 2020-01-01 UTC, окно ±366 дней).
- К таймстемпу применяется **детерминированный сдвиг по account_id в диапазоне `[-3600, -1]` сек**
  (`crypto.AccountShiftSeconds`: `-3600 + sha256("ocpool-session-shift:"+accountID)[:8] % 3600`).
- Суффикс — `HMAC-SHA256(local_session_salt, raw_session_id + ":" + account_id)` (в текущей реализации
  первые 48 hex = 24 байта HMAC; этого достаточно для антикорреляции).
- Соль берётся из настройки `local_session_salt` (`SettingSessionSalt`); при отсутствии генерируется
  `crypto.RandomToken(32)` и сохраняется через `SetSetting`. Соль не покидает машину и не логируется.

### 3.2 Правила использования

- **Никогда** не отправлять один и тот же сырой `x-opencode-session` под разными API-ключами. Для каждой
  пары «входящая сессия + выбранный аккаунт» идентификатор строится через `crypto.DeriveSessionID`.
- Внутри одного аккаунта результат **стабилен** между запросами и рестартами (соль постоянна) — это сохраняет
  Prompt Cache.
- Если клиент прислал `x-opencode-session` или `X-Session-Id` — используем его как `rawSessionID` (после
  валидации таймстемпа; невалидный префикс не мешает HMAC, но за основу времени берётся `time.Now()`).
- Если сессии нет вообще — синтезируем стабильный ID через `crypto.StableSyntheticSession(fingerprint)` по
  хешу начала диалога (модель + первые сообщения); **запрещено** отправлять пустой/отсутствующий заголовок
  на `opencode.ai` (иначе `400 MissingSessionID`).
- В логи и `request_logs.session_hash` попадает только `crypto.HashSession(raw)` (16 hex), но не сам ID.
- Входящие заголовки регистронезависимы: Go `Header.Get` сам нормализует канонические имена; проверяйте оба
  варианта через единый хелпер.

```go
func incomingSessionID(h http.Header) string {
    if s := h.Get("x-opencode-session"); s != "" {
        return s
    }
    return h.Get("X-Session-Id") // Header.Get с канонизацией найдёт и x-session-id
}
```

### 3.3 Что запрещено в сессиях

- Ставить на позицию первых 12 hex случайный HMAC/рандом — edge-гейт OpenCode валидирует таймстемп и даёт
  `403`.
- Использовать один глобальный сдвиг времени для всех аккаунтов (метки должны различаться между аккаунтами).
- Менять соль `local_session_salt` при каждом запуске — это убьёт стабильность и Prompt Cache.
- Логировать производный `ses_...` в полный лог (можно только хеш и/или account_id).

### 3.4 Обязательные тесты

- Формат: `strings.HasPrefix(id, "ses_")`, длина префиксной части, `ParseSessionTimestamp` принимает
  полученный таймстемп.
- Стабильность: `DeriveSessionID(raw, acc, salt, t)` дважды с одинаковыми аргументами → одинаковый ID.
- Различие аккаунтов: для `accA != accB` ID различаются; сдвиги лежат в `[-3600,-1]`.
- Правдоподобие: распарсенный таймстемп отличается от `now` не более чем на год и не уходит ниже 2020 года.
- Смена соли меняет суффикс, но не ломает формат таймстемпа.

## 4. Аутентификация: локальный токен и dual auth

### 4.1 Вход в OCPool

- Клиент OpenCode предъявляет локальный токен `local_proxy_token` (`storage.SettingLocalProxyToken`).
- Принимаются оба варианта: `Authorization: Bearer <token>` и `x-api-key: <token>`.
- Сравнение токена — константновременное (`crypto/subtle.ConstantTimeCompare`).
- Локальный токен **удаляется** из исходящего запроса и никогда не пересылается в `opencode.ai`.

### 4.2 Исходящая аутентификация реальным ключом аккаунта

- Реальный ключ выбранного аккаунта вставляется в заголовки по политике пула.
- `dual_auth_headers` **включён по умолчанию для пулов `go` и `zen`** (`config.SeedPools()[...].DualAuth`,
  настройка `dual_auth_pools`): ключ одновременно идёт в:
  - `Authorization: Bearer <real_key>`
  - `x-api-key: <real_key>`
- Для маршрутов `/messages` (Anthropic) и при наличии `anthropic-version` ключ обязательно присутствует в
  `x-api-key`; для OpenAI-маршрутов — в `Authorization`. Dual-режим закрывает обе совместимости.
- Если dual auth отключён для кастомного пула — применяется канонический для протокола заголовок, но оба
  заголовка локальной аутентификации всё равно сначала проверяются на входе.

```go
func applyUpstreamAuth(h http.Header, realKey string, dual bool, anthropic bool) {
    h.Del("Authorization")
    h.Del("x-api-key")
    if dual {
        h.Set("Authorization", "Bearer "+realKey)
        h.Set("x-api-key", realKey)
        return
    }
    if anthropic {
        h.Set("x-api-key", realKey)
        return
    }
    h.Set("Authorization", "Bearer "+realKey)
}
```

## 5. Защита от `403 FreeTierError`

- `403` с телом `FreeTierError`/`free_tier_error`/`FreeTierUsageError` **или** с признаками Cloudflare WAF
  (`cf-mitigated`, `challenge`, `just a moment`, `attention required`) — это **НЕ `INVALID`**.
- Состояние — `COOLDOWN_FREE_TIER_BLOCK` ровно на **2 минуты** (с джиттером ±15% в `DecideCooldown`), затем
  ключ снова участвует в ротации.
- Неизвестный `403` (не распознан как явная auth-ошибка) тоже трактуется как `KindFreeTierBlock`, а не
  `KindInvalidAuth` — ложная блокировка ключа хуже короткого cooldown.
- В `INVALID` (`COOLDOWN` не назначается, ключ исключён до вмешательства) уходят только `401` и `403` с
  явными маркерами `invalid_api_key`, `invalid_authentication`, `unauthorized`, `account_suspended`,
  `invalid token`, `authentication_error`.
- UI обязан показать предупреждение для free-tier блока: проверить корректность `x-opencode-client`
  (и сопутствующих клиентских заголовков) и/или сменить IP/прокси для этого ключа.
- Классификация уже реализована в `rotator.ClassifyFailure` — не дублировать; при необходимости расширять
  только списки маркеров в `state.go`.

## 6. Матрица заголовков

### 6.1 Бережно пробрасывать клиентские заголовки OpenCode

Сохранять и передавать на апстрим (если пришли):

- `User-Agent` (после санитизации, раздел 2);
- `x-opencode-client`, `x-opencode-request`, `x-opencode-project`;
- `x-opencode-session` / `X-Session-Id` — **после изоляции** (раздел 3);
- `anthropic-version`, `anthropic-beta`;
- `OpenAI-Beta`;
- `Accept`, `Content-Type`;
- `cache_control` / `cache-control`, `prompt_cache_key` / `prompt-cache-key` (последний — после HMAC-изоляции,
  раздел 6.3);
- заголовки `x-ratelimit-*` ответа читать для ротатора, но клиенту их можно пробрасывать как есть (они не
  секреты).

### 6.2 Hop-by-hop и транспортные заголовки

Удаляются из запроса и ответа по правилам RFC 7230 / `net/http`:

- `Connection` (кроме валидного WebSocket upgrade, см. ниже), `Keep-Alive`, `Proxy-Authenticate`,
  `Proxy-Authorization`, `TE`, `Trailer`, `Trailers`, `Transfer-Encoding`, `Upgrade` (кроме WS).
- Дополнительно не пробрасывать входящие `Authorization`/`x-api-key` как есть — они заменяются (раздел 4).
- Не пробрасывать `Cookie`/`Set-Cookie` между клиентом и `opencode.ai` через прокси (у локального API своя
  модель авторизации; куки апстрима не нужны).

### 6.3 `prompt_cache_key` — изоляция

Заголовок `prompt_cache_key` (и `prompt-cache-key`) при переключении аккаунтов изолируется HMAC по
`(raw_key + ":" + account_id)` с той же солью `local_session_salt`:

```go
func isolateCacheKey(raw, accountID, salt string) string {
    if raw == "" {
        return ""
    }
    mac := hmac.New(sha256.New, []byte(salt))
    mac.Write([]byte(raw))
    mac.Write([]byte(":"))
    mac.Write([]byte(accountID))
    return hex.EncodeToString(mac.Sum(nil))[:32]
}
```

Цель — исключить корреляцию одного кэш-ключа между разными аккаунтами; внутри аккаунта значение стабильно.

### 6.4 WebSocket: `Connection`/`Upgrade`

`Connection: Upgrade` и `Upgrade: websocket` сохраняются **только** если handshake валиден:

- заголовок `Upgrade` содержит `websocket` (case-insensitive);
- `Connection` содержит `upgrade`;
- есть `Sec-WebSocket-Key` и совпадает версия (`Sec-WebSocket-Version: 13`);
- маршрут действительно относится к Responses API WebSocket.

Иначе эти заголовки удаляются, и запрос идёт как обычный HTTP. Проксирование WS — через
`github.com/coder/websocket` (pure Go), с теми же контекстом, idle-таймаутом и отменой, что и SSE.

## 7. Тела запросов: что можно менять, а что — категорически нет

### 7.1 Единственная разрешённая модификация тела

Только для `POST .../chat/completions` (OpenAI Chat Completions), только при `"stream": true` и только для
внедрения учёта использования:

```json
"stream_options": { "include_usage": true }
```

Правила:

- Внедрять через `tidwall/sjson` (или `sjson.SetBytes`) в **буферизованное** тело до отправки.
- После изменения тела **обязательно** пересчитать `Content-Length` и обновить заголовок
  (`req.ContentLength = int64(len(newBody))`, `req.Header.Set("Content-Length", strconv.Itoa(len(newBody)))`).
- Если `stream_options.include_usage` уже задан — не менять и не дублировать.
- Если тело не парсится как JSON или это не chat/completions — **не трогать тело**.

```go
func injectIncludeUsage(body []byte, path string) ([]byte, bool, error) {
    if !strings.HasSuffix(path, "/chat/completions") {
        return body, false, nil // ЗАПРЕЩЕНО для /messages и /responses
    }
    if !gjson.GetBytes(body, "stream").Bool() {
        return body, false, nil // только стрим
    }
    if gjson.GetBytes(body, "stream_options.include_usage").Exists() {
        return body, false, nil
    }
    out, err := sjson.SetBytes(body, "stream_options.include_usage", true)
    if err != nil {
        return body, false, err
    }
    return out, true, nil
}
```

### 7.2 Полный запрет на модификацию

- `POST .../messages` (Anthropic) — тело не изменяется **никогда** (никаких `stream_options`, никаких
  инъекций); иначе сервер отвечает `400`.
- `POST .../responses` (OpenAI Responses, HTTP и WebSocket) — тело не изменяется. Для WS сообщения не
  переписываются на лету (кроме маршрутизации на выбранный ключ на уровне handshake/заголовков).
- Любые другие sub-paths тела проксируются байт-в-байт.

### 7.3 Ответы

- Тела ответов не переписываются (кроме прозрачной замены ключа на этапе **до** отправки ответа клиенту,
  то есть повторного запроса; уже отправленные байты не откатываются).
- `Content-Encoding` (gzip/br) не распаковывается и не пережимается, если прокси не инспектирует первый
  SSE-чанк; для инспекции первого чанка распаковка выполняется только для чтения маркеров, клиенту уходят
  оригинальные закодированные байты либо корректно пересобранный поток с правильными заголовками
  (без `Content-Encoding`, если прокси сам распаковал и передаёт открытый текст). Не оставляйте
  `Content-Encoding: gzip` при передаче распакованного тела.

## 8. Неразрушающий JSONC-патчинг `opencode.json`/`opencode.jsonc`

### 8.1 Поиск файлов (приоритет)

1. `%USERPROFILE%\.config\opencode\opencode.jsonc`, затем `opencode.json`.
2. `%APPDATA%\opencode\opencode.jsonc` / `opencode.json`.
3. `%LOCALAPPDATA%\opencode\opencode.jsonc` / `opencode.json`.
4. `$OPENCODE_CONFIG_DIR` (если задан) — оба расширения.
5. Проектные конфиги, добавленные пользователем в UI (хранятся в настройках/БД).

### 8.2 Бэкапы

- Перед каждой записью — копия рядом: `<file>.ocpool.bak.<YYYYMMDD-HHMMSS>` (например
  `opencode.jsonc.ocpool.bak.20261231-153012`).
- Хранить не более **5** последних бэкапов на файл; старые удалять только после успешной новой записи.
- Бэкап содержит оригинальные байты (включая комментарии и форматирование).

### 8.3 Патчинг только через sjson, без round-trip

- Чтение для проверок/preview: `github.com/tidwall/jsonc` (снять комментарии) → `gjson`.
- Запись: `github.com/tidwall/sjson` поверх **оригинальных байт** — это сохраняет комментарии и форматирование
  максимально близко к оригиналу. **Запрещено** `json.Unmarshal` в map/struct с последующим `json.Marshal`
  (комментарии и порядок полей будут уничтожены).
- Патчить только пути:
  - V2: `providers.opencode-free-pool` (и `providers.opencode-free-pool-zen`);
  - V1: `provider.opencode-free-pool` (единственное число!).
- Атомарная запись: во временный файл в **том же каталоге** (`<name>.tmp-<pid>`), `f.Sync()`, закрыть,
  `os.Rename(tmp, target)` (rename атомарен в пределах тома и на Windows для нового файла; поверх существующего
  rename в Go на Windows поддерживается через ReplaceFile — при необходимости использовать
  `golang.org/x/sys/windows.ReplaceFile` либо удаление+rename с предварительным бэкапом).
- После записи обязательно перечитать файл и проверить: JSONC парсится, нужная ветка содержит корректный
  `baseURL`, чужие ветки и комментарии на месте.

### 8.4 Содержимое провайдера (V2/V1)

- **V2**: обязательно `"canonical": "opencode-go"` для go-пула (или `"opencode"` для zen) и
  `"settings": { "baseURL": "...", "apiKey": "<local_proxy_token>" }`. Поле `models` **не перезаписывать**
  без явного действия пользователя: иначе OpenCode V2 ограничит выбор моделей только перечисленными.
- **V1**: список моделей может автосинхронизироваться с `GET /models` (кэш 15 минут), но только по явному
  согласию/кнопке sync; базовый патч не должен ломать существующий `models`.
- `apiKey` в провайдере — это **локальный токен OCPool**, а не реальный ключ OpenCode.

Готовые блоки для вставки — в `references/provider-blocks.jsonc` (скопируй структуру полей; комментарии в
реальном JSONC допустимы, но sjson-пути должны совпадать).

### 8.5 Preview/diff и откат

- `POST /api/v1/opencode/sync` с `dry_run=true` возвращает предполагаемый текст и diff, ничего не записывая.
- Rollback: либо восстановление выбранного бэкапа побайтово, либо точечное удаление ветки
  (`sjson.Delete` по пути провайдера) с последующей атомарной записью; удаление только своей ветки.
- Zen Model Drift: раз в 12 часов сверять `/models` upstream с моделями в конфиге; при расхождении — баннер в
  UI и кнопка синхронизации; автоматически конфиг не переписывать.

## 9. Чек-лист протокольного гварда

- [ ] Встроенные `opencode`/`opencode-go`, `auth.json`, глобальные proxy/API-переменные не изменяются (есть
      тест на побайтовую неприкосновенность).
- [ ] UA санитизируется; fallback `opencode/2.0.21`; `Go-http-client`/`git-describe` не проходят.
- [ ] `x-opencode-session` всегда валидного формата, изолирован по аккаунту, стабилен внутри аккаунта; в логах
      только хеш.
- [ ] Локальный токен проверяется и удаляется; dual auth включён для go/zen.
- [ ] `403 FreeTierError` → `COOLDOWN_FREE_TIER_BLOCK` 2 мин, не INVALID.
- [ ] Проброшены все нужные `x-opencode-*`/`anthropic-*`/`OpenAI-Beta` заголовки; hop-by-hop удалены; WS
      upgrade — только валидный.
- [ ] `include_usage` внедряется только в `/chat/completions` stream с пересчётом Content-Length; тела
      `/messages` и `/responses` не тронуты.
- [ ] `prompt_cache_key` изолирован HMAC.
- [ ] JSONC патчится только через sjson поверх оригинала, с бэкапом, atomic write и проверкой после записи.

## 10. Команды проверки

Сборка и статика:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...; go vet ./...
```

Все тесты с race (для `-race` включаем CGO; gcc доступен через dev-скрипт):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./...
```

Только протокольные пакеты (сессии, классификация, JSONC-патчер):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 -v ./internal/crypto/... ./internal/rotator/... ./internal/opencode/...
```

Проверка конкретных векторов сессий и UA (после появления тестов с такими именами):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 -run "TestDeriveSession|TestSession|TestSanitizeUA|TestJSONC|TestProvider" ./...
```

Быстрая ручная проверка JSONC-патча без запуска всего приложения — через существующий экспериментальный тест
пакета `internal/opencode` (он печатает результат sjson):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -count=1 -v ./internal/opencode/...
```

Проверка, что в исходниках нет запрещённых модификаций `auth.json` и глобальных переменных (поиск по коду):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Select-String -Path internal\*.go,internal\**\*.go -Pattern 'auth\.json','OPENCODE_API_KEY','HTTP_PROXY','SetEnvironmentVariable' | Select-Object Path,LineNumber,Line
```

Ожидание: совпадения только в комментариях/тестах с явным запретом или в коде детекции (чтение `OPENCODE_CONFIG_DIR`
допустимо); любая запись `SetEnvironmentVariable("HTTP_PROXY"...)` или запись в `auth.json` — блок.

Кроссплатформенная компиляция (JSONC/крипто-пакеты не должны быть windows-only):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; $env:GOOS="linux"; go build ./...; $code=$LASTEXITCODE; Remove-Item Env:GOOS; exit $code
```
