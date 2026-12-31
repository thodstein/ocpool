# Готовые блоки провайдера `opencode-free-pool` (V1/V2)

Это reference к навыку `opencode-protocol-guard`. Структуры — образец для генерации через
`tidwall/sjson`; не копируй комментарии в боевой файл через `json.Marshal` (комментарии пишет только
пользовательский JSONC, а sjson их сохраняет). Значение `apiKey` — **локальный токен OCPool**
(`local_proxy_token`), а не ключ OpenCode.

## V2: `opencode.jsonc` (современная схема, providers во множественном числе)

Путь патча: `providers.opencode-free-pool`.

```jsonc
{
  // ...существующие секции пользователя НЕ ТРОГАЕМ...
  "providers": {
    // Встроенные провайдеры opencode и opencode-go остаются как есть.
    "opencode-free-pool": {
      "name": "OCPool Free Pool (Go + Zen)",
      "canonical": "opencode-go", // для zen-пула: "opencode"
      "settings": {
        // Фактический порт берётся из data/runtime.json (auto_port_fallback).
        "baseURL": "http://127.0.0.1:18080/pool/go/v1",
        "apiKey": "<local_proxy_token>",
      },
      // ВАЖНО: поле "models" не перезаписываем без явной команды пользователя,
      // иначе OpenCode V2 ограничит выбор моделей только этим списком.
    },
    "opencode-free-pool-zen": {
      "name": "OCPool Zen Free",
      "canonical": "opencode",
      "settings": {
        "baseURL": "http://127.0.0.1:18080/pool/zen/v1",
        "apiKey": "<local_proxy_token>",
      },
    },
  },
}
```

Правила V2:

- `canonical` обязателен: `opencode-go` для go-маршрута (`/zen/go/v1` или fallback
  `/inference/go/openai/v1`), `opencode` для zen (`/zen/v1`).
- `settings.baseURL` и `settings.apiKey` — внутри `settings`, не на верхнем уровне провайдера.
- Если порт изменился через Port Conflict Guard — точечно обновляется только
  `providers.opencode-free-pool.settings.baseURL` (и zen-аналог), остальной файл не переписывается.

## V1: старый формат (`provider` в единственном числе)

Путь патча: `provider.opencode-free-pool`.

```jsonc
{
  "provider": {
    "opencode-free-pool": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "OCPool Free Pool",
      "options": {
        "baseURL": "http://127.0.0.1:18080/pool/go/v1",
        "apiKey": "<local_proxy_token>",
      },
      // Для V1 список моделей может быть синхронизирован с GET /models
      // по явному действию пользователя (кнопка sync), не при скрытом патче.
      "models": {},
    },
  },
}
```

> Точное имя пакета/полей V1 сверяй с версией OpenCode, установленной у пользователя
> (`opencode --version` и локальная схема конфига). Если схема V1 использует `options.baseURL` —
> патчим `provider.opencode-free-pool.options.baseURL`; если вариант с `baseURL` на верхнем уровне —
> используем фактически найденный в существующем файле паттерн. Перед записью обязателен `dry_run` diff.

## Минимальный набор sjson-путей

```text
# V2 go
providers.opencode-free-pool.canonical                 = "opencode-go"
providers.opencode-free-pool.settings.baseURL          = "http://127.0.0.1:<port>/pool/go/v1"
providers.opencode-free-pool.settings.apiKey          = "<local_proxy_token>"

# V2 zen
providers.opencode-free-pool-zen.canonical            = "opencode"
providers.opencode-free-pool-zen.settings.baseURL     = "http://127.0.0.1:<port>/pool/zen/v1"
providers.opencode-free-pool-zen.settings.apiKey      = "<local_proxy_token>"

# V1
provider.opencode-free-pool.options.baseURL           = "http://127.0.0.1:<port>/pool/go/v1"
provider.opencode-free-pool.options.apiKey            = "<local_proxy_token>"
```

## Чек-лист после патча

1. Файл парсится после снятия комментариев (`github.com/tidwall/jsonc` → `gjson.Valid`).
2. Все исходные строки-комментарии вне добавленной ветки сохранены (сравнение текста).
3. `providers.opencode` и `providers.opencode-go` (V2) / `provider.opencode` (V1) не изменились.
4. Бэкап `<file>.ocpool.bak.<YYYYMMDD-HHMMSS>` создан до записи; хранится не более 5.
5. Запись атомарна: `*.tmp` → `Sync()` → `Rename()`.
6. После смены порта baseURL пересинхронизирован; в `data/runtime.json` лежит фактический порт.
