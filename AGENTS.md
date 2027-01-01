# AGENTS.md — OCPool (OpenCode Free Pool)

Инструкции и архитектурные правила для ИИ-агентов и разработчиков, сопровождающих проект.

## 1. Что это за проект

OCPool — автономная локальная утилита для Windows (Go 1.23+, pure Go, `CGO_ENABLED=0`), которая
объединяет пул бесплатных аккаунтов OpenCode (Go / Zen Free) в единый локальный API-эндпоинт
`http://127.0.0.1:18080/pool/{go|zen}/v1/*` (алиас `/v1/*` = пул по умолчанию), ротирует ключи,
упреждающе обходит RPM-лимиты, изолирует сессии и при необходимости управляет sidecar-ядром
`sing-box`. Web UI встроен в exe через `embed.FS`.

## 2. Жёсткие инварианты (нарушение недопустимо)

1. **Изоляция платных сессий.** НИКОГДА не изменять встроенные провайдеры `opencode` /
   `opencode-go` в конфигурации OpenCode, файл `auth.json` и глобальные переменные окружения
   (`OPENCODE_API_KEY`, `HTTP_PROXY`, `HTTPS_PROXY`). Патчер `internal/opencode` меняет только
   ветку `providers.opencode-free-pool` (V2) или `provider.opencode-free-pool` (V1) и обязан
   проходить `verifyNonDestructive` (все прочие секции и соседние провайдеры семантически
   неизменны). Любое расхождение → патч отменяется, файл не пишется.
2. **Запрещённые технологии.** Никакого Python, Node.js, npm, Electron, Bun в рантайме и
   скриптах сборки. Никакого CGO в Windows-бинарнике (`CGO_ENABLED=0`). Никаких внешних CDN
   в Web UI: все CSS/JS/иконки — в `web/vendor` и через `embed.FS`.
3. **GPLv3-изоляция sing-box.** Пакеты `sing-box` / `sing-box-lx` НЕЛЬЗЯ добавлять в `go.mod` и
   импортировать. Ядро — только внешний sidecar-процесс (`internal/singbox` генерирует JSON и
   управляет процессом).
4. **Zero-Leak.** Ключи и пароли прокси НИКОГДА не попадают в открытом виде в логи, SSE,
   GET-ответы API и диагностический ZIP. Маски: `****1234`; URI-секреты — `****@host`.
   `storage.Account.APIKey` и `storage.ProxyNode.URI` имеют `json:"-"` и не сериализуются.
5. **Запуск и забыл.** `ocpool.exe` — один файл; данные в `%LOCALAPPDATA%\OCPool\` либо рядом
   с exe при `--portable` / `portable.flag`.
6. **Без заглушек.** Запрещены TODO/FIXME, «not implemented», моки вместо логики, отключённые
   тесты, пустые catch, закомментированный код, debug-вывод в продакшн-коде.

## 3. Проектные навыки (`.opencode/skills/`)

Перед изменениями в соответствующей области загрузите (прочитайте) профильный навык:

| Область                                                                  | Навык                                                |
| :----------------------------------------------------------------------- | :--------------------------------------------------- |
| Data plane: HTTP/SSE/WS прокси, буферы, таймауты, `-race`                | `.opencode/skills/go-proxy-high-throughput/SKILL.md` |
| Протокол OpenCode: заголовки, сессии `ses_`, dual-auth, FreeTier, JSONC  | `.opencode/skills/opencode-protocol-guard/SKILL.md`  |
| sing-box 1.14+/lx: endpoints WG/AWG, Reality, Job Object, pinning        | `.opencode/skills/singbox-sidecar-engineer/SKILL.md` |
| Windows-интеграция: DPAPI, Mutex, Job, реестр, Toast, power, self-update | `.opencode/skills/windows-zero-touch/SKILL.md`       |
| Оффлайн Web UI: embed, Alpine/Tailwind, SSE, CSRF, i18n, a11y            | `.opencode/skills/offline-web-ui/SKILL.md`           |
| Сборка/релизы: BUILD.bat, release.yml, SemVer, checksums, Self-Updater   | `.opencode/skills/github-release-devops/SKILL.md`    |

## 4. Карта пакетов

- `cmd/ocpool` — точка входа, флаги (`--console --minimized --portable --cleanup-old --version --data-dir --port`), сборка сервисов, port guard, wake-recovery, трей, фоновые циклы.
- `internal/config` — пути, portable-режим, сиды пулов `go`/`zen`, `DefaultUserAgent = opencode/2.0.21`.
- `internal/crypto` — DPAPI (`crypt32.dll`), AES-256-GCM, Argon2id-бэкапы, `DeriveSessionID` → `ses_<12hex_ts><hmac>`, маски.
- `internal/storage` — SQLite (`modernc.org/sqlite`, WAL, writer `MaxOpenConns=1` + read pool), схема из 6 таблиц, `Recorder` (батчи 50 / 500 мс, кольцевой канал 16384).
- `internal/rotator` — `Engine`: 5 стратегий, `slidingWindow` (60 с / 60 мин), EWMA `alpha=0.3`, FSM (`DecideCooldown`), Circuit Breaker, cross-pool fallback, автообучение `K-1`, runtime-снимки.
- `internal/proxy` — `Handler`: маршрутизация `/v1` и `/pool/{id}/v1`, `bodyGuard` (16 МиБ/запрос, 128 МиБ глобально, pass-through), инъекция `include_usage` только в `/chat/completions`, `readFirstSSEEvent` + `IsSSEErrorChunk`, `copyStream` (idle-таймаут 120 с), hedge, WebSocket `/responses`, кэш `/models` 15 мин.
- `internal/aistudio` — Google AI Studio без API-ключа: разбор cookies из cURL, прямой `ListModels` (SAPISIDHASH), фильтр чат-моделей, браузерный мост Chrome/CDP (отдельный профиль `data/aistudio-chrome`, `Network.setCookies`, `localStorage.promptModel`, перехват `GenerateContent`, экспорт ротированных cookies), эмуляция tool-calling (каталог `tools` + история `tool_calls`/`tool` в промпте, парсер JSON-вызовов → OpenAI `tool_calls`), источник `AI Studio` в роутере и внутренний OpenAI-совместимый эндпоинт `/ai-studio/v1/*`.
- `internal/netstack` — `Manager` per-key транспортов (`http.Transport` с `ResponseHeaderTimeout=180s`, `IdleConnTimeout=90s`), uTLS через `DialTLSContext`, `Warm`, `CheckIP`, `WakeDetector`.
- `internal/singbox` — `ParseURI`/`ParseSubscription`, `BuildConfig` (1.14, `endpoints` для WG/AWG, `route.default_domain_resolver`), `EnsureCore` (пины `1.14.12` / `1.14.12-lx.65`, SHA256), `Manager` (порты 20801..20899, `check`, watchdog, Job Object).
- `internal/opencode` — `Detect`, `PreviewPatch`/`ApplyPatch`/`RemoveProvider`/`RestoreBackup`, `ListBackups` (≤5), `UnifiedDiff`, `CompareModels`, `FetchUpstreamModels`.
- `internal/api` — REST `/api/v1/*`, SSE `/logs/stream`, CSRF (Origin/Referer loopback), опциональный пароль (`X-Admin-Token`), редакция секретов в `/settings`.
- `internal/web` — раздача `web/` (embed), SPA-fallback, запрет листинга каталогов.
- `internal/tray` — `fyne.io/systray` (только `//go:build windows`), 4 цветовых состояния ICO, меню стратегий, автозапуск, обновления.
- `internal/autostart` / `internal/instance` / `internal/toast` / `internal/power` — Windows-интеграции с `*_other.go` для Linux-сборки/тестов.
- `internal/updater` — `DefaultRepo` (ldflags), GitHub Releases API, PAT, `Accept: application/octet-stream`, `parseChecksums`, SHA256-проверка, `Apply` (Prepare → `.old` → `--cleanup-old`).
- `internal/events` — неблокирующая шина для SSE.
- `web/` — `index.html`, `app.js` (Alpine, i18n ru/en), `styles.css`, `vendor/` (Alpine 3.14.8, Tailwind 3.4.17).

## 5. Ключевые проектные решения

- **Сессии**: `crypto.DeriveSessionID(raw, accountID, salt, now)`: 12-hex мс-таймстемп (из входящего
  валидного префикса или `now`) + детерминированный сдвиг аккаунта `[-3600, -1]` сек + 48 hex
  `HMAC-SHA256(salt, raw+":"+accountID)`. Никогда не отправлять пустой `x-opencode-session`.
- **Классификация ошибок**: `rotator.ClassifyFailure` — `403 FreeTierError`/WAF → `KindFreeTierBlock`
  (2 мин, НЕ INVALID); `401` и явные auth-ошибки → `KindInvalidAuth`; `429`/`FreeUsageLimitError` →
  `KindRateLimit`; `402`/quota → `KindQuota` (до 00:00 UTC, проба раз в 60 мин); `5xx`/сеть →
  `KindTransient` (30с→2м→5м; 3×5xx → breaker 5 мин); прокси → `KindProxy` (20с).
- **RPM**: `EffectiveRPMLimit` = индивидуальный `rpm_soft_limit` → `pool.rpm_soft_limit_default` →
  `learned_rpm_limit`. При достижении окна — `SOFT_RPM_PAUSED` до освобождения слота; при коротком
  429 — автообучение `learned = K - 1` (оконные квоты с `Retry-After` > 60 с и маркерами
  `FreeUsageLimitError`/`GoUsageLimitError` RPM не обучают; 429 «inference service is overloaded» —
  `KindTransient`). «Сбросить cooldown» очищает и `learned_rpm_limit` (сначала в памяти движка).
- **Фри-пул `zen`** (`free_only = 1`, пул по умолчанию, `strict_round_robin`): upstream
  `https://opencode.ai/inference/go/openai/v1` (прежний `https://opencode.ai/zen/v1` с API-ключами
  отвечает 429 `FreeUsageLimitError`; `storage.MigrateZenPool` переводит legacy-пул при старте и после
  импорта бэкапа), пропускает только модели `*-free` (`config.IsFreeModelID`, модель читается через
  `encoding/json` — last-wins для дублей ключей), платные модели и неподдерживаемые запросы
  (`POST /models`, `GET /models/{id}`, `/responses/{id}`, WS `/responses`) отклоняет 400 локально,
  `GET /models` фильтрует до бесплатных моделей (fail-closed). 400 «trains on request data» — ключевой
  блок (`rotator.ClassifyBadRequest` → `KindFreeTierBlock`, failover на другой ключ); прочие 400 —
  `KindClient` без штрафа ключу. Отключённый пул (`enabled=false`) не обслуживает запросы (`ErrPoolDisabled`).
- **Пул-маршрутизатор** (`pool_sources`, таблица создаётся миграцией): пул с ≥1 источником обслуживается
  `proxy/router.go` — `/models` = объединение `model_map` активных источников; `POST /chat/completions`,
  `/responses`, `/messages` маршрутизируются по модели (priority ASC), модель переписывается под источник,
  при отказе (429/401/403/402/5xx/сеть/ошибка первого SSE-чанка) запрос прозрачно уходит на следующий
  источник. **Cooldown — по паре «источник + модель»** (`proxy/router_limit.go`, in-memory): отказ одной
  модели не блокирует остальные модели источника, источник в БД остаётся `ACTIVE` с `last_error`
  (модели-уровневый `DecideCooldown`); `401` → `INVALID` всего источника до ручного reset. Из 429-ответа
  Google извлекаются `Please retry in Ns` (точный until вместо дефолтных 60 с) и RPM-лимит
  (`metric: …_requests, limit: N … per minute`) — далее запросы к этой модели разводятся по скользящему
  окну в минуту (`waitModelSlot`), чтобы не повторять 429; выученные лимиты сохраняются в настройке
  `router_model_rpm` (JSON «sourceID|model» → RPM) и загружаются при старте. При всех моделях в cooldown —
  503 `no_source` с `Retry-After`. Ручной reset/update/delete источника (`api.Deps.OnSourceReset`)
  сбрасывает in-memory cooldown и выученные лимиты его моделей. Ключи источников шифруются, в API только
  маска. WebSocket `/responses` и `/responses/{id}` в router-режиме не поддерживаются (501/404).
  API: `/api/v1/pools/{id}/sources`, `/api/v1/sources/{id}`, `…/reset`.
- **Google AI Studio API** (free tier): источник `Google AI Studio API` — обычный OpenAI-совместимый
  источник роутера с `base_url=https://generativelanguage.googleapis.com/v1beta/openai` и ключом из AI Studio
  («Get API key»). Нативный tool-calling: Google требует возвращать `thought_signature` из
  `tool_calls[].extra_content.google.thought_signature` в следующем запросе (иначе 400) — OpenCode 2.3+
  его сохраняет; при потере допустим плейсхолдер `skip_thought_signature_validator`. `gemini-4-neon`,
  `gemini-4-carbon`, `gemini-pro-latest` на free tier имеют `limit: 0` (429) — в источник не включаются.
  Веб-мост `AI Studio` (без ключа) остаётся отдельным источником и для агентских задач не используется.
- **Патчинг OpenCode**: `tidwall/sjson` по сырому JSONC (комментарии сохраняются), BOM снимается,
  бэкап `*.ocpool.bak.<YYYYMMDD-HHMMSS>` (≤5), атомарная запись tmp → Sync → Rename, затем
  обязательная проверка `verifyNonDestructive`.
- **Schema sing-box 1.14**: WireGuard/AmneziaWG — в `endpoints`, правило `route.rules` →
  `inbound` (не `inbound_tag`), обязателен `route.default_domain_resolver`; AWG в `sing-box-lx` —
  `type: "wireguard"` с плоскими `jc/jmin/jmax/s1/s2/h1..h4/i1..i5`; official не знает `xhttp`.

## 6. Команды

```powershell
# Типизация/линт/тесты (CGO нужен только для -race, не для бинарника)
go vet ./...
$env:CGO_ENABLED="1"; go test -race -count=1 ./...

# Кросс-сборка Windows без CGO
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"; go build ./...

# Полная локальная сборка (go-winres + оба exe + checksums)
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1 -NoOpen

# Публикация релиза
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\release.ps1
```

## 7. Правила изменений

- Windows-код — только в `*_windows.go` (`//go:build windows`), кроссплатформенные аналоги — в
  `*_other.go`; `go test ./...` должен собираться и проходить на Linux (CI).
- Меняете логику — добавляйте/обновляйте тесты (`_test.go`), особенно инварианты изоляции,
  Zero-Leak, FSM, failover и SHA256-проверку обновлений.
- Обновили зависимости — актуализируйте `THIRD_PARTY_NOTICES.md`.
- Не коммитьте `dist/`, `data/`, `*.exe`, `*.syso`, `*.db`, `*.key`, `*.dpapi`, `*.log`, `*.old`.
- Перед завершением задачи: `go vet ./...`, `go test -race ./...`, `CGO_ENABLED=0 go build ./...`,
  проверка отсутствия секретов/TODO/заглушек.
