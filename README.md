# OCPool (OpenCode Free Pool)

Автономный локальный **ротатор бесплатных аккаунтов OpenCode (Go / Zen Free)**, ускоритель RPM/TTFB и прокси-оркестратор для OpenCode. Один исполняемый файл `ocpool.exe`, без Python, Node.js, Docker и установщиков. Целевая ОС — Windows 10/11 x64.

> **Главный инвариант изоляции платных сессий.** OCPool **никогда** не изменяет встроенные провайдеры `opencode` / `opencode-go`, файл `auth.json` и глобальные переменные окружения (`OPENCODE_API_KEY`, `HTTP_PROXY`, `HTTPS_PROXY`). Изоляция достигается только добавлением кастомного провайдера `opencode-free-pool` в `opencode.json` / `opencode.jsonc`; платные сессии продолжают работать напрямую даже при выключенном OCPool.

---

## Возможности

- **Мульти-пулы**: `zen` — встроенный фри-пул по умолчанию (`strict_round_robin`, только бесплатные модели `*-free`, upstream `https://opencode.ai/inference/go/openai/v1`), `go` — платные модели подписки OpenCode Go (`https://opencode.ai/zen/go/v1`), плюс пользовательские пулы с произвольным upstream.
- **Free-only пул** (`free_only`): пропускает только бесплатные модели (`*-free`, например `iceman-contributor-free`); платные модели, дублирующийся/нестроковый `model`, неподдерживаемые POST-эндпоинты, точечный `GET /models/{id}`, операции `/responses/{id}` и WebSocket `/responses` отклоняются локально (HTTP 400, без вызова upstream и без расхода квоты). `GET /models` фильтрует выдачу до бесплатных моделей (кэш хранит сырой ответ, фильтрация применяется при каждой отдаче).
- **Пул-маршрутизатор (мульти-роутер)**: если у пула есть источники (`pool_sources`: `base_url` + ключ + карта моделей «модель клиента → модель источника» + приоритет + опциональный прокси), пул агрегирует `/models` всех активных источников и обслуживает `POST /chat/completions`, `/responses`, `/messages` с **автоматическим переключением**: источники перебираются по приоритету, при 429/401/403/402/5xx/сети/ошибке первого SSE-чанка запрос прозрачно уходит на следующий, а отказ учитывается **по паре «источник + модель»**: отказ одной модели (например, 429 Google по RPM-лимиту `gemini-3.5-flash-lite`) не блокирует остальные модели источника, сам источник в БД остаётся `ACTIVE` с `last_error`; `401` помечает весь источник `INVALID` до ручного сброса. Из 429-ответа Google извлекаются точное время разблокировки (`Please retry in 42.09s`) и RPM-лимит модели (`limit: 15 … per minute`), после чего запросы к этой модели разводятся по скользящему окну в минуту (пейсинг) вместо повторных 429; выученные лимиты сохраняются в настройках (`router_model_rpm`) и переживают перезапуск OCPool. API: `GET/POST /api/v1/pools/{id}/sources`, `PUT/DELETE /api/v1/sources/{id}`, `POST /api/v1/sources/{id}/reset`; сброс источника снимает cooldown и выученные лимиты его моделей; в `/api/v1/logs` источник виден как `account_label`. В Web UI — страница «Источники (роутер)»: модели и состояние источников выбранного пула, сброс cooldown, включение/выключение.
- **Протоколы**: OpenAI Chat Completions, OpenAI Responses API (HTTP/SSE и WebSocket), Anthropic Messages, `GET /models` (кэш 15 минут).
- **Ротация**: стратегии `burst_sticky` (по умолчанию), `sticky_failover`, `strict_round_robin`, `least_used`, `weighted_cycle` — переключаются на лету из Web UI и трея.
- **High-Throughput**: упреждающий Sliding Window RPM-лимитер с автообучением, EWMA TTFB (`alpha = 0.3`), `max_concurrent_per_key`, pre-warm keep-alive соединений, опциональный «Турбо-дубль» (Hedged Requests).
- **Прозрачный failover**: pre-stream повтор на другом ключе при `429/402/401/403/400-политике-ключа/5xx` и сетевых ошибках; инспекция первого SSE-чанка; Per-Chunk Idle Timeout (120 с); OOM Guard 16 МиБ на запрос / 128 МиБ глобально; `http.Client.Timeout = 0`.
- **Честное автообучение RPM**: `learned_rpm_limit = K-1` только для коротких 429; оконные квоты (`FreeUsageLimitError`/`GoUsageLimitError`, `Retry-After` > 60 с) RPM-лимит не снижают; 429 «inference service is overloaded» — transient-пауза без обучения; 402 `FREE_LIMIT` (короткий лимит частоты у бесплатных шлюзов вроде Pollinations) — rate limit с коротким backoff, а не квота до полуночи; «Сбросить cooldown» очищает и автообученный лимит.
- **Конечный автомат ключа**: `ACTIVE`, `SOFT_RPM_PAUSED`, `COOLDOWN_RATE_LIMIT`, `COOLDOWN_QUOTA`, `COOLDOWN_FREE_TIER_BLOCK` (403 FreeTierError не помечает ключ как INVALID!), `COOLDOWN_TRANSIENT` (+ Circuit Breaker: 3×5xx → 5 минут), `COOLDOWN_PROXY`, `DRAINING`, `INVALID`, `DISABLED`.
- **Сессии**: HMAC-изоляция `x-opencode-session` между аккаунтами с валидным 12-hex timestamp-префиксом (`ses_<12hex_ts><hmac>`), стабильность внутри аккаунта, синтетические ID для сторонних клиентов.
- **dual_auth_headers**: реальный ключ одновременно в `Authorization: Bearer` и `x-api-key`; бережный проброс заголовков OpenCode; валидация `User-Agent`; `include_usage` только для `/chat/completions` (тела `/messages` и `/responses` не изменяются).
- **Сеть и IP**: изолированный `http.Transport` на каждый ключ; `direct` / `http(s)` / `socks5(h)`; опциональный uTLS Chrome; IP-чекер с поиском дубликатов; Sleep/Wake recovery.
- **sing-box sidecar** (опционально): `vless` (Reality/Vision/XHTTP/gRPC/WS), `vmess`, `trojan`, `ss`, `hy2`, `tuic`, `wg`, `awg` (AmneziaWG 3.x через форк `sing-box-lx`), `masque`; зафиксированные версии с проверкой SHA256, схема `endpoints` для WG/AWG, Job Object + Watchdog + Hot Reload только после `sing-box check`.
- **Интеграция с OpenCode**: автопоиск `opencode.jsonc/json` (+ `OPENCODE_CONFIG_DIR`), неразрушающий JSONC-патчинг через `tidwall/sjson` с «железным» guard-ом неизменности чужих секций, бэкапы (до 5), diff-превью, откат, Zen Model Drift Detection.
- **Web UI** (`http://127.0.0.1:18080`): 100% офлайн (Tailwind + Alpine.js вшиты через `embed.FS`, без CDN), мастер первого запуска на 3 шага, дашборд с KPI и «Кольцом ключей», тёмная/светлая тема, русский/английский (i18n), SSE Live Logs, CSRF-защита, опциональный пароль.
- **AI Studio (встроенный чат)**: страница чата прямо в Web UI — выбор модели пула по умолчанию, диалог с историей, размышления модели, ошибки; запросы идут через тот же data plane (`POST /api/v1/playground/chat` → `/pool/{default}/v1/chat/completions`), т.е. с ротацией ключей/источников, cooldown и автоматическим переключением.
- **Google AI Studio без API-ключа** (`internal/aistudio`): модели AI Studio (Gemini Neon / Helium / Hydrogen / Carbon, Gemini 3.8 Flash, Gemma 4 и др.) через вашу веб-сессию Google. Cookies (из cURL запроса `ListModels`, скопированного в DevTools) шифруются в SQLite; OCPool поднимает отдельное окно Chrome с изолированным профилем (`data/aistudio-chrome`, профиль пользователя не трогается), инжектит cookies через CDP и отправляет промпты в Playground AI Studio, забирая ответ из `GenerateContent`. После входа мост сам забирает свежие (ротированные Google) cookies в хранилище и переиспользует сессию профиля — повторно копировать cURL при каждом запуске не нужно. **Вызов инструментов (tool-calling)**: модели AI Studio работают в агентских сессиях OpenCode — OCPool передаёт в промпт каталог `tools` (JSON Schema) и историю `tool_calls`/`tool`-результатов, а JSON-вызовы из ответа модели превращает в OpenAI `tool_calls` (обычный и stream-ответы); модели провайдера в `opencode.jsonc` помечаются `tool_call: true`, чтобы OpenCode отдавал локальные инструменты (read/edit/write/shell/…). Модели автоматически добавляются источником `AI Studio` в пул-маршрутизатор и в провайдер `opencode-free-pool` (работают и в OpenCode, и во встроенном чате). API: `GET /api/v1/aistudio/status`, `POST /api/v1/aistudio/connect`, `POST /api/v1/aistudio/refresh`, `POST /api/v1/aistudio/disconnect`; внутренний OpenAI-совместимый эндпоинт `/ai-studio/v1/*` защищён локальным токеном. Web UI — страница «Google AI Studio».
- **Google AI Studio по API-ключу (free tier)** — источник `Google AI Studio API` пула-маршрутизатора поверх официального OpenAI-совместимого эндпоинта Google (`https://generativelanguage.googleapis.com/v1beta/openai`) с ключом из AI Studio («Get API key»). Основной путь для агентских сессий OpenCode: нативный tool-calling (`finish_reason=tool_calls`, `thought_signature` пробрасывается как `extra_content` и возвращается клиентом), стриминг, 0.7–4 с на ход у flash-lite/flash-моделей; доступны `gemini-3.1-flash-lite`, `gemini-3.5-flash-lite`, `gemini-flash-lite-latest`, `gemini-flash-latest`, `gemini-3-flash-preview`, `gemini-3.1-flash-lite-preview`, `gemini-3.5-flash`, `gemini-3.6-flash`, `gemini-3.7-flash`, `gemini-3.8-flash`, `gemini-4-hydrogen`, `gemini-helium`, `gemini-4-helium`, `gemma-4-26b-a4b-it`, `gemma-4-31b-it`. Модели `gemini-4-neon`, `gemini-4-carbon`, `gemini-pro-latest` на free tier недоступны (`limit: 0` в 429 — нужен платный план) и в источник не добавляются. Ключ хранится зашифрованным (в API — только маска), модели попадают в `opencode-free-pool` с `tool_call: true` после синка конфига. Добавление: Web UI → «Источники (роутер)» или `POST /api/v1/pools/router/sources` с `name`, `base_url`, `api_key`, `model_map`, `priority`.
- **Windows Zero-Touch**: Single Instance Mutex, системный трей (4 состояния иконки), автозапуск `HKCU\...\Run --minimized`, Toast-уведомления, `WM_POWERBROADCAST`, Port Conflict Guard с авто-фолбэком и ре-синком baseURL.
- **Обновление в 1 клик** из Web UI и трея: GitHub Releases (публичный и приватный репозиторий через PAT), строгая проверка SHA256 по `checksums.txt`, безопасная замена exe (`sing-box` Job Object → `wal_checkpoint(TRUNCATE)` → остановка HTTP и освобождение Mutex → замена → запуск `--cleanup-old`).
- **Безопасность**: мастер-ключ под Windows DPAPI (`data/master.key.dpapi`), AES-256-GCM для секретов в SQLite, Argon2id + AES-256-GCM для `.ocpool-backup`, Zero-Leak (ключи и пароли только в маске `****1234`), биндинг строго на `127.0.0.1`.

---

## Быстрый старт

1. Запустите `ocpool.exe` (двойной клик). Откроется браузер с мастером первого запуска на 3 шага:
   1. Вставьте API-ключи OpenCode и выберите пул (`Go` / `Zen Free`).
   2. Выберите «Без прокси» или вставьте прокси/VLESS/AWG ссылки (ядро `sing-box` скачается автоматически при необходимости).
   3. Подтвердите изоляцию платных сессий и нажмите «Применить и начать работу» — OCPool сам найдёт `opencode.jsonc/json`, сделает бэкап и добавит провайдера `opencode-free-pool`.
2. В OpenCode выберите модель через `/models` — платные модели `opencode/*` и `opencode-go/*` работают напрямую, бесплатные — через пул (`opencode-free-pool/*`, только `*-free` модели). Встроенный пул `zen` уже настроен на рабочий эндпоинт бесплатных моделей и режим «только бесплатные модели»; при обновлении со старой версии он мигрирует автоматически.
3. Порт по умолчанию: `18080` (занят → авто-фолбэк на свободный порт с уведомлением и пересинхронизацией baseURL).

Запуск с флагами:

```
ocpool.exe                 # GUI, трей, открыть Web UI
ocpool.exe --minimized     # только трей (используется автозапуском)
ocpool.exe --portable      # данные рядом с exe (data/, bin/, logs/)
ocpool.exe --console       # открыть отладочную консоль
ocpool.exe --version       # вывести версию
ocpool.exe --data-dir PATH # переопределить каталог данных
```

**Портативный режим**: создайте пустой файл `portable.flag` рядом с `ocpool.exe` (или передайте `--portable`) — все данные будут храниться рядом с программой. Иначе — `%LOCALAPPDATA%\OCPool\`.

---

## Сборка

### Локально в 1 клик

- **`BUILD.bat`** — запускает `scripts/build.ps1`: `go vet ./...`, `go test -race ./...` (при наличии gcc; иначе обычный `go test` с предупреждением), вшивает иконку и Version Info через `go-winres`, собирает `dist\ocpool.exe` (GUI, `CGO_ENABLED=0`, `-trimpath`, `-H=windowsgui`) и `dist\ocpool-console.exe`, дублирует их как `ocpool-windows-amd64.exe` / `ocpool-windows-amd64-console.exe`, генерирует `dist\checksums.txt` (SHA256) и открывает `dist\` в Проводнике.
- **`RELEASE.bat`** — интерактивно спрашивает версию (Enter = автоинкремент patch-версии от последнего тега), запускает полную сборку, коммитит изменения, ставит аннотированный git-тег, пушит `main` и тег, публикует GitHub Release с тремя ассетами и русским списком изменений.

Требования: Go 1.23+ (проверено на 1.27.5), git, `gh` (авторизованный, для RELEASE). `go-winres` устанавливается автоматически (`go install github.com/tc-hib/go-winres@latest`). Для `go test -race` локально нужен gcc в PATH (MinGW-w64).

### GitHub Actions (кнопка «Run workflow»)

Workflow `.github/workflows/release.yml` («Build & Release OCPool») запускается:

- автоматически при пуше любого тега `v*`;
- вручную: **Actions → Build & Release OCPool → Run workflow** с полями:
  - `version` (например `v1.0.1`; пусто = взять из тега или `v1.0.0-dev.<run>`);
  - `publish_release` (boolean, по умолчанию `true`);
  - `prerelease` (boolean, по умолчанию `false`).

Шаги: `go vet ./...` → `go test -race ./...` → `go-winres` → сборка `ocpool-windows-amd64.exe` (GUI) и `ocpool-windows-amd64-console.exe` с `CGO_ENABLED=0`, `-trimpath` и инъекцией версии/коммита/даты и `DefaultRepo=${{ github.repository }}` → `checksums.txt` → `actions/upload-artifact` → публикация релиза на вкладке Releases.

---

## Обновление в 1 клик

- Web UI (шапка/Настройки): «Проверить обновления» → «Обновить сейчас (1 клик)»; прогресс скачивания отображается по SSE.
- Трей: «Проверить обновления» / «Обновить сейчас (1 клик)».
- Фоновая автопроверка раз в 24 часа + Toast при появлении новой версии.
- Приватный репозиторий: укажите GitHub Token (PAT) в Настройках (хранится зашифрованным; скачивание через GitHub API с `Accept: application/octet-stream`).
- Перед заменой SHA256 скачанного exe строго сверяется с `checksums.txt` из того же релиза; при несовпадении обновление немедленно отменяется.
- Последовательность замены: остановка `sing-box` (Job Object) → `PRAGMA wal_checkpoint(TRUNCATE)` и закрытие SQLite → остановка HTTP и освобождение Named Mutex → `ocpool.exe` → `ocpool.exe.old` + перенос нового файла → запуск `ocpool.exe --cleanup-old` → старый процесс завершается.

---

## Скриншоты структуры Web UI

- **Дашборд**: KPI (активные ключи, RPM, TTFB, предотвращённые 429 + failover), профиль скорости, тумблер «Турбо-дубль», «Кольцо ключей» (RPM-окно, EWMA TTFB, cooldown, операции тест/сброс/drain).
- **Аккаунты**: таблица, фильтр по пулу, добавление/редактирование, массовый импорт `label,key,proxy_uri`, тест ключа (валидность, заголовки лимитов, TTFB), сброс cooldown.
- **Прокси и IP**: список, массовый импорт URI, «Проверить все» с внешним IP/страной/задержкой и подсветкой дубликатов IP, установка/обновление/перезапуск ядра sing-box с прогрессом.
- **Интеграция OpenCode**: поиск конфигов, выбор файла, визуальный diff, применение, откат, список бэкапов, проверка дрейфа моделей.
- **Живые логи**: SSE-поток и история запросов с фильтрами и пагинацией.
- **Настройки**: язык, тема, порт, uTLS, уведомления, автозапуск, dual auth, модели hedge, PAT, пароль администратора, обновления, экспорт/импорт `.ocpool-backup`, диагностический ZIP.

---

## REST API

Data Plane (для OpenCode; токен `local_proxy_token` в `Authorization: Bearer` или `x-api-key`):

| Метод | Путь                           | Описание                                                                 |
| :---- | :----------------------------- | :----------------------------------------------------------------------- |
| ANY   | `/v1/{path...}`                | Пул по умолчанию                                                         |
| ANY   | `/pool/{pool_id}/v1/{path...}` | Конкретный пул (`go`, `zen`, custom)                                     |
| GET   | `/health`                      | `{"status":"ok","active_accounts":N,"total_accounts":M,"current_rpm":K}` |

Admin API (`/api/v1`, только loopback, CSRF-проверка Origin/Referer для небезопасных методов, опциональный пароль):

| Метод    | Путь                                                                  | Описание                                                                |
| :------- | :-------------------------------------------------------------------- | :---------------------------------------------------------------------- |
| GET      | `/api/v1/dashboard`                                                   | Сводка: пулы, ключи, RPM, TTFB, спасённые 429/failover, статус sing-box |
| CRUD     | `/api/v1/pools`, `/api/v1/pools/{id}`                                 | Пулы и переключение стратегий                                           |
| CRUD     | `/api/v1/accounts`, `/api/v1/accounts/{id}`                           | Аккаунты (ключи всегда в маске)                                         |
| POST     | `/api/v1/accounts/bulk`                                               | Массовый импорт ключей                                                  |
| POST     | `/api/v1/accounts/{id}/test`                                          | Тестовый запрос ключа (валидность, лимиты, TTFB)                        |
| POST     | `/api/v1/accounts/{id}/reset-cooldown`                                | Возврат ключа в `ACTIVE`                                                |
| CRUD     | `/api/v1/proxies`, `/api/v1/proxies/{id}`                             | Прокси и VPN-ссылки                                                     |
| POST     | `/api/v1/proxies/bulk`, `/api/v1/proxies/test-all`                    | Массовый импорт / параллельная проверка IP и дубликатов                 |
| GET/POST | `/api/v1/singbox/status`, `/install`, `/restart`, `/start`, `/stop`   | Sidecar sing-box (установка с прогрессом)                               |
| GET/POST | `/api/v1/opencode/detect`, `/backups`, `/drift`, `/sync`, `/rollback` | Интеграция OpenCode                                                     |
| GET      | `/api/v1/logs`, `/api/v1/logs/stream`                                 | История запросов и SSE Live Logs                                        |
| GET/PUT  | `/api/v1/settings`                                                    | Настройки (секреты не возвращаются)                                     |
| POST     | `/api/v1/backup/export`, `/api/v1/backup/import`                      | Зашифрованный `.ocpool-backup`                                          |
| GET      | `/api/v1/diagnostics/bundle`                                          | ZIP с логами и конфигом без секретов                                    |
| GET/POST | `/api/v1/update/check`, `/api/v1/update/apply`                        | Проверка и установка обновлений (SSE-прогресс)                          |
| GET/POST | `/api/v1/version`, `/api/v1/auth/login`                               | Версия и вход по паролю администратора                                  |

---

## Архитектура репозитория

```
ocpool/
├── cmd/ocpool/              # main.go, флаги, платформенные хелперы, winres/
├── internal/
│   ├── config/              # пути, portable-режим, сиды пулов
│   ├── crypto/              # DPAPI, AES-256-GCM, Argon2id, ses_<12hex><hmac>
│   ├── storage/             # modernc.org/sqlite, схема, репозитории, Async Batch Writer
│   ├── rotator/             # 5 стратегий, Sliding Window RPM, EWMA, FSM, breaker, fallback
│   ├── proxy/               # HTTP/SSE/WS data plane, pre-stream failover, OOM guard, hedge
│   ├── netstack/            # per-key transport, uTLS, pre-warm, IP-чекер, wake-detector
│   ├── singbox/             # URI-парсер, конфиг 1.14 (endpoints), загрузчик ядра, watchdog
│   ├── opencode/            # detect, sjson-патчер V1/V2, guard, бэкапы, diff, drift
│   ├── api/                 # REST Admin API, SSE, CSRF, auth
│   ├── web/                 # раздача embed.FS
│   ├── tray/                # Windows-трей (4 состояния иконки), меню
│   ├── autostart/           # HKCU\...\Run
│   ├── instance/            # Named Mutex
│   ├── toast/               # Windows Toast
│   ├── power/               # WM_POWERBROADCAST
│   ├── updater/             # GitHub Releases, PAT, SHA256, атомарная замена exe
│   ├── events/              # шина событий SSE
│   └── version/             # Version/Commit/BuildDate (ldflags)
├── web/                     # оффлайн Web UI (index.html, app.js, styles.css, vendor/)
├── scripts/                 # build.ps1, release.ps1
├── tools/genicon/           # генератор иконок для go-winres
├── .github/workflows/       # release.yml (tag + workflow_dispatch)
├── .opencode/skills/        # 6 проектных навыков агента
├── AGENTS.md                # архитектурные правила для ИИ-агентов
├── THIRD_PARTY_NOTICES.md   # атрибуция open-source компонентов
├── BUILD.bat / RELEASE.bat
└── go.mod / go.sum
```

### Схема базы данных

SQLite (`data/ocpool.db`, `WAL`, `foreign_keys=ON`, `busy_timeout=5000`): таблицы `pools`, `proxies`, `accounts` (составной `UNIQUE(pool_id, api_key_hash)` — один и тот же ключ можно добавить в `go` и `zen`), `request_logs` (автоочистка старше 14 дней), `settings`, `proxy_subscriptions`.

Запись логов и инкремент счётчиков идут **не синхронно** в HTTP-горутине: кольцевой канал → батчи по 50 событий или каждые 500 мс → выделенное writer-соединение (`SetMaxOpenConns(1)`) + отдельный пул чтения. Это исключает `SQLITE_BUSY` под высокой нагрузкой.

---

## Тесты и проверки

```powershell
go vet ./...
go test -race -count=1 ./...
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"; go build ./...
```

Покрытие (все тесты проходят под `-race`):

- `internal/crypto` — AES-GCM, DPAPI/файл, маскирование, Argon2id-бэкап, формат `ses_...` (валидный 12-hex таймстемп, сдвиг аккаунта, стабильность, отклонение случайного HMAC и старого времени).
- `internal/config` — `IsFreeModelID` (`*-free`) и встроенные пулы (`zen` — `free_only` и рабочий free-эндпоинт, `go` — обычный пул).
- `internal/storage` — CRUD пулов/аккаунтов/прокси/источников (`pool_sources`: ключ шифруется, `model_map`, приоритет, прокси, состояние/cooldown/счётчики), `free_only` (создание/обновление/чтение), миграция старой БД без колонки `free_only`, `MigrateZenPool` (legacy-URL → рабочий free-эндпоинт + `free_only`, идемпотентно, не перетирает пользовательский `free_only`), сброс `learned_rpm_limit` в `ResetCooldown`, составной UNIQUE, настройки, batch-writer под 100 горутинами (2000 событий, 0 потерь, 0 `SQLITE_BUSY`), статистика.
- `internal/proxy` (router mode) — `/models` объединением карт источников, маршрутизация по модели с переписыванием `model` под источник, автоматическое переключение по приоритету, cooldown пары «источник + модель» по классу отказа (`DecideCooldown`, in-memory, `router_limit.go`) с Retry-хинтом и RPM-пейсингом из 429-ответа Google, `INVALID` при 401, обычный 400 — клиенту без переключения, WS `/responses` и `/responses/{id}` — явный отказ (501/404).
- `internal/rotator` — 5 стратегий, 15 RPM на 5 ключах × 3 RPM, изоляция сессий, FSM (429/402/403 FreeTier/401/3×5xx breaker), автообучение `K-1` только для коротких 429 (оконная квота с `Retry-After` > 60 с или `FreeUsageLimitError`/`GoUsageLimitError` в теле RPM не обучает), `ClassifyBadRequest`: 400 «trains on request data» → ключевой блок, прочие 400 (даже со словами-маркерами) → `KindClient`, отключённый пул → `ErrPoolDisabled`, EWMA `alpha=0.3`, cross-pool fallback, истёкший cooldown → trial.
- `internal/proxy` — pre-stream failover 429, 403 FreeTier ≠ INVALID, 400 политики ключа → failover (обычный 400 — без ретрая, тело целиком, в т.ч. > 64 КиБ), free-only пул (платные модели, дублирующийся/нестроковый `model`, неподдерживаемые эндпоинты, `/responses/{id}` и WS `/responses` отклоняются 400 без вызова upstream; форматы ошибок OpenAI/Anthropic; фильтрация `/models` fail-closed, сырой кэш + фильтрация при отдаче, корректный `Content-Length`), ошибочный первый SSE-чанк, сессии между ключами, dual-auth/UA/`include_usage` (и неизменность `/messages`, `/responses`), Per-Chunk Idle Timeout, Hedged Requests (победа быстрого ключа + отмена медленного), 15 RPM без 429, учёт usage, 50 горутин, OOM Guard, `/health`.
- `internal/netstack` — wake-detector, кэш/пересборка транспортов, схемы прокси, IP-чекер с fallback.
- `internal/singbox` — парсер всех схем (`vless`/`vmess`/`trojan`/`ss`/`hy2`/`tuic`/`wg`/`awg`/`masque`), подписки, `BuildConfig` (endpoints для WG/AWG, route, ошибка official+awg).
- `internal/opencode` — V1/V2, сохранение комментариев JSONC, BOM, неприкосновенность встроенных `opencode`/`opencode-go`, guard, бэкапы/ротация/восстановление, diff, detect с `OPENCODE_CONFIG_DIR`, drift.
- `internal/updater` — SemVer-сравнение, парсинг checksums, успешное обновление (Prepare → замена → spawn `--cleanup-old`), отказ при несовпадении SHA256 без замены, «последняя версия».

---

## Безопасность

- Мастер-ключ: 32 байта, хранится только в зашифрованном Windows DPAPI виде (`data/master.key.dpapi`).
- Секреты в SQLite (`api_key_enc`, `uri_enc`, `url_enc`) — AES-256-GCM с уникальным 12-байтным nonce.
- Zero-Leak: `GET /api/v1/accounts` и `/proxies` не содержат расшифрованных ключей/URI (только маски), логи и SSE не содержат секретов, диагностический ZIP редактирует секреты.
- Сервер слушает только `127.0.0.1`; Admin API проверяет `Origin`/`Referer` (CSRF) и поддерживает опциональный пароль администратора.
- Ключи не передаются в sing-box и наоборот; ядро `sing-box` / `sing-box-lx` используется строго как внешний бинарный sidecar (GPLv3-изоляция, пакеты ядра не импортируются в `go.mod`).

---

## Проектные навыки агента

В `.opencode/skills/` зафиксированы 6 навыков (см. `AGENTS.md`): `go-proxy-high-throughput`, `opencode-protocol-guard`, `singbox-sidecar-engineer`, `windows-zero-touch`, `offline-web-ui`, `github-release-devops`.

---

## Лицензия

MIT. Сторонние компоненты и их лицензии — в [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
