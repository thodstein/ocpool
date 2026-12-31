# THIRD_PARTY_NOTICES — OCPool

OCPool распространяется под лицензией MIT. Ниже перечислены сторонние компоненты,
используемые в проекте, их лицензии и назначение. Все перечисленные Go-модули
подключены как независимые библиотеки; их тексты лицензий доступны в соответствующих
модулях (`go.sum`, кэш модулей Go).

## Go-зависимости (вшиваются в бинарник)

| Компонент                                                        | Версия          | Лицензия     | Назначение                                                      |
| :--------------------------------------------------------------- | :-------------- | :----------- | :-------------------------------------------------------------- |
| `modernc.org/sqlite`                                             | v1.64.0         | BSD-3-Clause | Pure-Go SQLite (без CGO)                                        |
| `github.com/tidwall/sjson`                                       | v1.2.14         | MIT          | Неразрушающее точечное редактирование JSON/JSONC                |
| `github.com/tidwall/gjson`                                       | v1.22.3         | MIT          | Быстрое чтение JSON/JSONC                                       |
| `github.com/tidwall/jsonc`                                       | v0.3.4          | MIT          | Снятие комментариев JSONC для валидации/чтения                  |
| `github.com/coder/websocket`                                     | v1.8.17         | ISC          | WebSocket-проксирование Responses API (pure Go)                 |
| `github.com/refraction-networking/utls`                          | v1.8.2          | BSD-3-Clause | Опциональная имитация TLS-отпечатка Chrome (`HelloChrome_Auto`) |
| `fyne.io/systray`                                                | v1.12.3         | Apache-2.0   | Системный трей Windows (pure WinAPI)                            |
| `golang.org/x/sys`                                               | v0.51.0         | BSD-3-Clause | Windows API: DPAPI, Job Object, Named Mutex, реестр, окна       |
| `golang.org/x/net`                                               | v0.65.0         | BSD-3-Clause | SOCKS5/HTTP-прокси-диалеры                                      |
| `golang.org/x/crypto`                                            | v0.62.0         | BSD-3-Clause | Argon2id для портативных бэкапов                                |
| `gopkg.in/natefinch/lumberjack.v2`                               | v2.2.1          | MIT          | Ротация логов                                                   |
| `github.com/godbus/dbus/v5`                                      | v5.1.0          | BSD-2-Clause | Транзитивная зависимость `fyne.io/systray` (Linux-сборка)       |
| `github.com/google/uuid`                                         | v1.6.0          | BSD-3-Clause | Транзитивная зависимость `modernc.org/sqlite`                   |
| `github.com/dustin/go-humanize`                                  | v1.1.0          | MIT          | Транзитивная зависимость `modernc.org/sqlite`                   |
| `github.com/mattn/go-isatty`                                     | v0.0.24         | MIT          | Транзитивная зависимость `modernc.org/sqlite`                   |
| `github.com/ncruces/go-strftime`                                 | v1.1.0          | MIT          | Транзитивная зависимость `modernc.org/sqlite`                   |
| `github.com/remyoudompheng/bigfft`                               | v0.0.0-20230129 | BSD-3-Clause | Транзитивная зависимость `modernc.org/sqlite`                   |
| `github.com/andybalholm/brotli`                                  | v1.0.6          | MIT          | Транзитивная зависимость `refraction-networking/utls`           |
| `github.com/klauspost/compress`                                  | v1.17.4         | BSD-3-Clause | Транзитивная зависимость `refraction-networking/utls`           |
| `github.com/tidwall/match`, `github.com/tidwall/pretty`          | v1.2.3 / v1.4.0 | MIT          | Транзитивные зависимости `sjson`/`gjson`                        |
| `modernc.org/libc`, `modernc.org/mathutil`, `modernc.org/memory` | —               | BSD-3-Clause | Транзитивные зависимости `modernc.org/sqlite`                   |

## Внедрённые фронтенд-компоненты (offline, `web/vendor/`)

| Компонент                                   | Версия | Лицензия | Назначение                                      |
| :------------------------------------------ | :----- | :------- | :---------------------------------------------- |
| Alpine.js (`alpine.min.js`)                 | 3.14.8 | MIT      | Реактивность Web UI                             |
| Tailwind CSS (browser build, `tailwind.js`) | 3.4.17 | MIT      | Утилитарные CSS-классы (вшит локально, без CDN) |

## Внешние бинарные sidecar-компоненты (НЕ вшиваются, НЕ линкуются)

| Компонент             | Зафиксированная версия | Лицензия | Примечание                                                                                                  |
| :-------------------- | :--------------------- | :------- | :---------------------------------------------------------------------------------------------------------- |
| `SagerNet/sing-box`   | v1.14.12               | GPLv3    | Скачивается OCPool отдельно как внешний процесс; пакеты НЕ импортируются в `go.mod` и не линкуются с OCPool |
| `Leadaxe/sing-box-lx` | v1.14.12-lx.65         | GPLv3    | Форк для AmneziaWG 3.x / XHTTP / MASQUE; используется так же — только как внешний бинарный sidecar          |

OCPool взаимодействует с ядром исключительно через CLI (`sing-box check`, `sing-box run`) и
локальные mixed-inbound порты `127.0.0.1:20801..20899`, сохраняя лицензионную независимость.

## Инструменты сборки

| Инструмент                                                       | Назначение                                                    | Лицензия     |
| :--------------------------------------------------------------- | :------------------------------------------------------------ | :----------- |
| `github.com/tc-hib/go-winres`                                    | Вшивание иконки и Version Info/манифеста в PE-ресурсы Windows | MIT          |
| Go toolchain (`go-winres` использует `github.com/tc-hib/winres`) | Сборка                                                        | BSD-3-Clause |

## Изученные open-source источники (по разделу 9 ТЗ)

Следующие проекты изучались как источники архитектурных паттернов; код OCPool написан
самостоятельно, прямого копирования файлов не выполнялось:

- `github.com/ArsalanDotMe/switchboard-go` (MIT) — архитектура Go-прокси для OpenCode, классификация кодов ошибок.
- `github.com/samosa-ai-com/opencode-go-multi-auth` — логика ротации, cooldown, обхода `403 FreeTierError`.
- `github.com/aceberg/unbox`, `github.com/gvcgo/vpnparser` — подходы к парсингу VPN-ссылок в структуры sing-box (реализованы собственным парсером `internal/singbox/parser.go`).
- `github.com/SagerNet/sing-box`, `github.com/Leadaxe/sing-box-lx` — схема конфигурации 1.14 (`endpoints`, AWG, XHTTP, Reality), только как внешние бинарники.

## Лицензии сторонних компонентов

- **MIT**: полный текст — https://opensource.org/license/mit
- **BSD-2-Clause / BSD-3-Clause**: https://opensource.org/license/bsd-2-clause / https://opensource.org/license/bsd-3-clause
- **ISC**: https://opensource.org/license/isc-license-txt
- **Apache-2.0**: https://www.apache.org/licenses/LICENSE-2.0
- **GPLv3** (только внешние бинарники sing-box): https://www.gnu.org/licenses/gpl-3.0.html

Все copyright-уведомления принадлежат соответствующим авторам и сохраняются в исходных
модулях/файлах вендоров.
