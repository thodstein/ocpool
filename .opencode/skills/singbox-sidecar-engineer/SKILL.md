---
name: singbox-sidecar-engineer
description: "Правила интеграции sing-box 1.14+ / sing-box-lx как внешнего sidecar-процесса в OCPool: лицензионная изоляция GPLv3, pinning версий и SHA256, конфиг-схема 1.14 (endpoints для WG/AWG, route inbound->outbound, Reality/Vision/XHTTP/gRPC/WS), порты 20801..20899, парсинг URI, Windows Job Object/Watchdog/Hot Reload. Применять при написании internal/singbox, генераторе конфигов, загрузчике ядер и управлении процессом."
---

# singbox-sidecar-engineer — sidecar sing-box / sing-box-lx

Навык обязателен для `internal/singbox` (парсер URI, генератор конфига, загрузчик ядер, менеджер процесса).
Ядро — **внешний бинарник**, а не Go-зависимость. Все факты схемы ниже подтверждены прогоном
`sing-box check` для зафиксированных версий (см. раздел 1 и `references/`).

## 1. Лицензионная граница и pinning версий (P0)

### 1.1 GPLv3 — никакого импорта

- **ЗАПРЕЩЕНО** добавлять в `go.mod`/импортировать пакеты `github.com/SagerNet/sing-box/...` и
  `github.com/Leadaxe/sing-box-lx/...`. Это GPLv3; статическая линковка сделает OCPool производной работой.
- Взаимодействие — только как с отдельным OS-процессом: генерация JSON-конфига, запуск `sing-box run -c`,
  проверка `sing-box check -c`, опционально локальный Clash API (`experimental.clash_api`) и чтение логов.
- В `go.mod` уже есть только разрешённые библиотеки (`coder/websocket`, `utls`, `x/net`, `x/sys` и т.д.);
  не добавляй sing-box-модули «для структур конфига». Структуры/мапы конфига описываются в самом OCPool
  либо собираются через `map[string]any` + `encoding/json`.

### 1.2 Зафиксированные версии (не `latest`)

| Профиль       | Репозиторий           | Тег              | Windows-ассет                              | SHA256 (zip, проверен 2026-12-31)                                  |
| ------------- | --------------------- | ---------------- | ------------------------------------------ | ------------------------------------------------------------------ |
| `official`    | `SagerNet/sing-box`   | `v1.14.12`       | `sing-box-1.14.12-windows-amd64.zip`       | `9ac21f14aa2b5e7c9f93109959403fcdbce16932af774e134c34f0ee0da89a47` |
| `sing-box-lx` | `Leadaxe/sing-box-lx` | `v1.14.12-lx.65` | `sing-box-1.14.12-lx.65-windows-amd64.zip` | `b2c9f2a65b4b9f6f4c93d627b6eb772d1a975ef7c13076ae827ce72d12eb2e27` |

- Версии по умолчанию должны быть константами в `internal/singbox` (например `DefaultOfficialVersion`,
  `DefaultLXVersion`) и настройками `singbox_core_flavor`, `singbox_binary_path`, `singbox_pinned_version`,
  `auto_update_core` (ключи уже есть в `internal/storage/settings.go`).
- **Не скачивать `latest`**: генератор конфига привязан к схеме конкретной минорной версии; молча обновлённое
  ядро может сломать конфиг. Обновление пина — осознанный PR с повторным `sing-box check` всех шаблонов.
- Ручной путь к локальному `sing-box.exe` в настройках (`singbox_binary_path`) имеет приоритет над скачанным.

### 1.3 Проверка SHA256 (реализовать обязательно)

Источники хеша по убыванию приоритета:

1. **Вшитый pin** (таблица выше) для точной пары «версия + asset name» — главный якорь доверия.
2. **GitHub API asset `digest`** (`GET /repos/{owner}/{repo}/releases/tags/{tag}` →
   `assets[].digest` вида `sha256:<hex>`). Проверено: поле есть у обоих релизов и совпадает с zip.
3. **Файл манифеста релиза**:
   - у `sing-box-lx` это **`SHA256SUMS`** в корне релиза, формат стандартный
     `<hex>  <filename>` (для windows-amd64 строка
     `b2c9f2a6...2e27  sing-box-1.14.12-lx.65-windows-amd64.zip`);
   - у **official `v1.14.12` файла checksums в релизе НЕТ** (проверено по всем 164 ассетам) — не пытайся
     скачать несуществующий `checksums.txt`; используй pin + `digest`.

Алгоритм загрузки:

```text
1. Определить flavor и версию (настройки или авто-выбор по протоколам:
   awg/xhttp/masque -> sing-box-lx, иначе official).
2. Собрать имя ассета под GOOS=windows GOARCH=amd64.
3. Скачать zip во временный файл в data/bin (или TEMP на том же томе).
4. Вычислить SHA256 скачанного файла (crypto/sha256, потоково через io.TeeReader).
5. Сверить с вшитым pin; если pin неизвестен для новой версии — сверить с digest API
   и/или SHA256SUMS; при любом несовпадении: удалить файл, НЕ распаковывать,
   вернуть ошибку и событие в events.Hub + Toast.
6. Распаковать (archive/zip) с защитой от zip-slip: каждый путь чистится через
   filepath.Rel и не должен выходить за целевой каталог.
7. Найти sing-box.exe рекурсивно: в официальном zip он лежит как
   sing-box-1.14.12-windows-amd64\sing-box.exe, в lx — аналогично с lx-версией.
   Не хардкодить один уровень вложенности.
8. Положить исполняемый файл в data/bin/sing-box-<flavor>-<version>.exe (или
   data/bin/sing-box.exe), сохранить рядом metadata.json (flavor, version, sha256, source).
9. Выполнить `<exe> version` и убедиться, что вывод содержит ожидаемую версию.
```

## 2. Схема конфига sing-box 1.14 (проверено `sing-box check`)

Эталонные, реально валидные файлы лежат в `references/`:

- `references/config-1.14.template.json` — official `v1.14.12`: 3 mixed-inbound, VLESS+Reality+WS,
  VLESS+Reality+gRPC, WireGuard endpoint, route, DNS. Прошёл `sing-box check` (exit 0).
- `references/config-lx-amneziawg.template.json` — `sing-box-lx v1.14.12-lx.65`: AmneziaWG как
  WireGuard-endpoint с AWG-полями + VLESS+Reality+XHTTP. Прошёл `sing-box-lx check` (exit 0).

### 2.1 Ключевые факты схемы 1.14 (не устаревшие имена)

- **WireGuard и AmneziaWG — в верхнеуровневой секции `"endpoints"`**, а не в `outbounds`.
- Правила маршрутизации используют поле **`"inbound": ["<tag>"]`**. Поле `inbound_tag` в 1.14
  **неизвестно** (`json: unknown field "inbound_tag"` — проверено).
- Обязателен **`route.default_domain_resolver`** (строка — tag DNS-сервера, например `"dns-local"`),
  иначе check падает с требованием `ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER=true`. Не полагайся на
  deprecated-переменную — генерируй современный DNS/route.
- `record_fragment: true` принимается внутри блока `tls` (Reality/TLS-фрагментация).
- Транспорты: `"type": "ws"` (с `headers.Host`), `"type": "grpc"` (с `service_name`),
  `"type": "xhttp"` (с `path`, `host`, `mode`). **Official v1.14.12 не знает `xhttp`**
  (`unknown transport type: xhttp`) — xhttp/masque/awg конфиги валидируются только lx-ядром.
- Секция DNS в новом стиле: `{"type":"local","tag":"dns-local"}` (и `{"type":"udp",...}` для upstream).

### 2.2 AmneziaWG в sing-box-lx: точная форма

В форке `v1.14.12-lx.65` **нет** отдельного типа endpoint `amneziawg` (ошибка
`unknown endpoint type: amneziawg`). Корректно: endpoint **`"type": "wireguard"`** с плоскими
AWG-полями прямо в этом endpoint-объекте:

```json
{
  "type": "wireguard",
  "tag": "awg-endpoint-1",
  "name": "ocpoolawg1",
  "mtu": 1420,
  "address": ["10.9.0.2/32"],
  "private_key": "<wg private key>",
  "peers": [
    {
      "address": "awg.example.com",
      "port": 54567,
      "public_key": "<wg peer public key>",
      "allowed_ips": ["0.0.0.0/0"],
      "persistent_keepalive_interval": 25
    }
  ],
  "jc": 4,
  "jmin": 50,
  "jmax": 1000,
  "s1": 30,
  "s2": 32,
  "h1": 12345,
  "h2": 23456,
  "h3": 34567,
  "h4": 45678,
  "i1": "",
  "i2": "",
  "i3": "",
  "i4": "",
  "i5": ""
}
```

Параметры `amneziawg-go v3.1`:

- `jc` — число junk-пакетов; `jmin`/`jmax` — диапазон размера junk;
- `s1`/`s2` — размеры junk для init/response;
- `h1..h4` — магические заголовки (uint32);
- `i1..i5` — строковые шаблоны junk для типов сообщений (могут быть пустыми/отсутствовать; реальные
  значения приходят из импортированной `awg://`-ссылки или `.conf`).
- Дополнительно в бинарнике присутствуют поля `masquerade` и `awg_masquerade` (маскарад AWG);
  используй их только если они есть в исходном URI/конфиге.

Набор полей и их типы для конкретной импортированной ссылки сверяй с `sing-box-lx check` — это
единственный стопроцентный критерий для собранного конфига.

### 2.3 VLESS Reality / Vision / транспорты

Обязательные элементы outbound:

- `"flow": "xtls-rprx-vision"` для Vision;
- `tls.enabled=true`, `server_name` (SNI), `utls.enabled=true` с `"fingerprint"` из
  `chrome` | `firefox` | `safari`;
- `tls.reality.enabled=true`, `public_key` (X25519), `short_id`;
- для пост-квантового апгрейда в современных Reality — `X25519MLKEM768` (поддерживается обоими
  ядрами; не выдумывай поле: если сервер требует PQ, используй актуальные поля TLS из документации
  зафиксированной версии и проверяй `check`);
- `record_fragment: true` при необходимости фрагментации TLS;
- транспорт один из: `tcp` (по умолчанию, можно опустить), `ws`, `grpc`, `xhttp` (только lx).

### 2.4 Топология портов и тегов

- Пул портов mixed-inbound: **`127.0.0.1:20801..20899`** (99 портов). Для каждого прокси/узла
  выделяется один порт; соответствие `proxy.id -> local_port` хранится в `proxies.local_port`.
- На каждый узел генерируется ровно один inbound и один outbound/endpoint с предсказуемыми тегами:
  - inbound: `mixed-in-<n>` (или `in-<proxyID>`);
  - outbound/endpoint: `out-<proxyID>` / `ep-<proxyID>`.
- `route.rules` связывает **inbound tag → outbound/endpoint tag** (поле `inbound`, не `inbound_tag`).
- Один sing-box-процесс держит всю N-узловую топологию (N inbound + N outbound/endpoint). Не нужно
  плодить по процессу на узел: это усложнит Job Object и порты.
- Если порт из диапазона занят — пропустить его и взять следующий свободный; фактические порты
  записать в БД и в `data/runtime.json` (для UI и диагностики). Проверку занятости делать до запуска
  ядра (`net.Listen("tcp", "127.0.0.1:port")` с немедленным закрытием либо удержанием listener до
  передачи).

### 2.5 Clash API (опционально, для здоровья и задержек)

Для программной проверки живости и задержек можно сгенерировать:

```json
"experimental": {
  "clash_api": {
    "external_controller": "127.0.0.1:19090",
    "secret": "<случайный локальный секрет>",
    "default_mode": "rule"
  }
}
```

Контроллер строго на loopback, секрет — из `crypto.RandomToken`; в логи секрет не писать. Если Clash API
не используется, здоровье определяется через сам mixed-прокси (HTTP-запрос к IP-чекеру через
`127.0.0.1:208xx`) и разбор логов процесса.

## 3. Поддерживаемые URI и подписки

Парсер (`internal/singbox` или адаптация паттернов `aceberg/unbox`, `gvcgo/vpnparser` — MIT/Apache,
с атрибуцией в `THIRD_PARTY_NOTICES.md`) обязан поддерживать:

| Схема                                            | Протокол               | Особенности                                                                                     |
| ------------------------------------------------ | ---------------------- | ----------------------------------------------------------------------------------------------- |
| `vless://`                                       | VLESS                  | Reality (pbk/sid/fp), Vision (`flow`), XHTTP (`type=xhttp`), gRPC (`type=grpc`), WS (`type=ws`) |
| `vmess://`                                       | VMess                  | base64 JSON и legacy query                                                                      |
| `trojan://`                                      | Trojan                 | SNI, allowInsecure, ws/grpc                                                                     |
| `ss://`                                          | Shadowsocks            | SIP002 и legacy base64; методы из поддерживаемых ядром                                          |
| `hy2://`, `hysteria2://`                         | Hysteria2              | пароль, SNI, obfs                                                                               |
| `tuic://`                                        | TUIC                   | uuid+password, congestion, alpn                                                                 |
| `wg://`                                          | WireGuard              | приватный ключ, peer pubkey, endpoint, allowed_ips, MTU                                         |
| `awg://`                                         | AmneziaWG              | все AWG-параметры (`jc..i5`, маскарад); генерировать wireguard-endpoint с плоскими AWG-полями   |
| `masque://` (и `masque`/Cloudflare WARP-конфиги) | MASQUE                 | только sing-box-lx                                                                              |
| http/https/socks5/socks5h                        | нативные прокси OCPool | **не** через sing-box (см. `internal/netstack`)                                                 |

- URL-подписки (`proxy_subscriptions`, автообновление раз в 24 ч): скачать по https, декодировать
  (base64 или список URI), распарсить каждый узел, пропустить битые строки с подсчётом ошибок,
  сохранить зашифрованные URI (`uri_enc`) через `Cipher`.
- Один и тот же URI можно импортировать повторно: дедуп по `crypto.HashSecret(uri)` в пределах
  подписки/таблицы `proxies` (для прокси нет составного UNIQUE как у ключей — дедуп на уровне импорта).
- Из URI извлекаются только данные конфига; никакого исполнения содержимого.

## 4. Жизненный цикл процесса на Windows

### 4.1 Запуск без окна и привязка к Job Object

- `syscall.SysProcAttr{CreationFlags: 0x08000000 /*CREATE_NO_WINDOW*/}` (для дочернего sing-box).
- Процесс **обязательно** назначается в Job Object с `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, чтобы
  убийство/падение `ocpool.exe` гарантированно убивало `sing-box.exe`. Полный код Job Object — в навыке
  `windows-zero-touch` (раздел про Job Object); sing-box-менеджер использует тот же джоб.
- Рекомендуется создавать процесс в `CREATE_SUSPENDED` (`0x4`), назначать в джоб и затем
  `ResumeThread`, чтобы исключить окно между стартом и назначением.
- `cmd.Dir` — каталог data/bin или data (ядро может писать относительные файлы); конфиг и рабочие
  каталоги — только внутри `Paths.DataDir`.

### 4.2 Watchdog

- Проверка живости процесса каждые **5 c** (`Process.Signal`/`Wait` в отдельной горутине либо
  `cmd.Wait()` + тикер здоровья).
- При неожиданном выходе — перезапуск с экспоненциальным backoff (например 2 c → 5 c → 15 c → 30 c,
  потолок 60 c) и джиттером; после стабильной работы N минут счётчик сбрасывается.
- Серия неудачных перезапусков (например 5 за 5 минут) → состояние ошибки в UI, Toast и событие
  `events.TypeSingbox`; не пытаться перезапускать бесконечно с максимальной частотой.
- Логи ядра собираются в `logs/singbox.log` через `lumberjack` (ротация), в UI — последние строки
  через SSE; секреты (uuid, private_key, password) маскируются перед показом.

### 4.3 Hot Reload — только после успешного `check`

Порядок применения нового конфига (добавление/удаление узла, смена порта, правка маршрута):

1. Сгенерировать **новый** конфиг во временный файл `config.next.json` в том же каталоге.
2. Выполнить `<sing-box.exe> check -c config.next.json` с таймаутом ~10 c.
3. Только при `exit 0`:
   - атомарно заменить `config.json` (`tmp -> Sync -> Rename`);
   - применить конфиг: либо `sing-box run` перезапуском процесса (надёжнее для 1.14 на Windows), либо
     hot reload через Clash API/сигнал, если выбранный способ подтверждён для этой версии;
   - дождаться открытия всех портов (опрос `127.0.0.1:208xx` или Clash API) с таймаутом;
   - обновить `proxies.local_port` и статусы.
4. Если `check` не прошёл — **не трогать работающий конфиг и процесс**, вернуть ошибку с выводом
   `check` в UI/API и лог; временный файл сохранить для диагностики (или удалить после показа).
5. Ручной `POST /api/v1/singbox/restart` делает тот же check-gated рестарт.

### 4.4 Восстановление после сна

По событию resume (см. `windows-zero-touch`) — проверить процесс и порты sing-box; если процесс жив,
но туннель мёртв (IP-чекер не отвечает через mixed-порт) — перезапустить ядро с последним валидным
конфигом; снять ложные `COOLDOWN_PROXY` у аккаунтов.

## 5. Проверка IP и дубликатов

- IP-чекер через каждый mixed-порт: `https://api.ipify.org`, fallback `https://ifconfig.me/ip`,
  `https://1.1.1.1/cdn-cgi/trace` (разбор `ip=`).
- Параллельная проверка всех узлов (`errgroup` с ограничением параллелизма и общим таймаутом).
- Два аккаунта одного пула с одинаковым внешним IP → предупреждение в UI (критично для обхода RPM);
  статусы `HEALTHY/UNHEALTHY/UNKNOWN/DISABLED` — в `proxies.status`.
- Задержка (`latency_ms`) — через замер IP-чекера или Clash API delay; хранить в `proxies.latency_ms`.

## 6. Чек-лист

- [ ] sing-box не импортируется как Go-модуль; взаимодействие только через процесс/JSON/API.
- [ ] Версии и SHA256 зафиксированы; загрузчик проверяет хеш до распаковки; zip-slip защищён.
- [ ] WG/AWG — в `endpoints`; в 1.14 правило использует `inbound`; задан `default_domain_resolver`.
- [ ] AWG в lx — `type:"wireguard"` + плоские `jc/jmin/jmax/s1/s2/h1..h4/i1..i5`; xhttp/masque — только lx.
- [ ] Порты 20801..20899, теги inbound/outbound предсказуемы, route связывает каждую пару.
- [ ] `CREATE_NO_WINDOW` + Job Object kill-on-close + Watchdog с backoff.
- [ ] Любой релоад — только после зелёного `sing-box check`; невалидный конфиг не останавливает рабочий.
- [ ] Секреты конфига замаскированы в логах/SSE/API; конфиг на диске — в защищённом каталоге данных.
- [ ] После убийства `ocpool.exe` дочерний sing-box гарантированно умирает (проверить в диспетчере задач).

## 7. Команды проверки

Сборка/ветеринария всего модуля (singbox-пакет появляется в Фазе 3):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...; go vet ./...
```

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./internal/singbox/...
```

Проверка сгенерированного OCPool конфига установленным ядром (путь к ядру и конфигу — фактические):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $sb = if (Test-Path ".\data\bin\sing-box.exe") { ".\data\bin\sing-box.exe" } else { "$env:LOCALAPPDATA\OCPool\bin\sing-box.exe" }; & $sb version; & $sb check -c ".\data\bin\config.json"; Write-Host "CHECK_EXIT=$LASTEXITCODE"
```

Валидация эталонных шаблонов из этого навыка зафиксированными ядрами (если ядра ещё не скачаны OCPool;
команда использует временно распакованные проверенные бинарники; при их отсутствии сначала выполнить
загрузку через OCPool или `gh release download`):

```powershell
. D:\ocpool-dev.ps1; $off = (Get-ChildItem -Recurse D:\tmp\sb-off\ext -Filter sing-box.exe -ErrorAction SilentlyContinue | Select-Object -First 1).FullName; if ($off) { & $off check -c "D:\OpenCode Free Pool\ocpool\.opencode\skills\singbox-sidecar-engineer\references\config-1.14.template.json"; Write-Host "OFFICIAL_TEMPLATE_EXIT=$LASTEXITCODE" } else { Write-Host "official core not staged in D:\tmp\sb-off" }
```

```powershell
. D:\ocpool-dev.ps1; $lx = (Get-ChildItem -Recurse D:\tmp\sb-lx\ext -Filter sing-box.exe -ErrorAction SilentlyContinue | Select-Object -First 1).FullName; if ($lx) { & $lx check -c "D:\OpenCode Free Pool\ocpool\.opencode\skills\singbox-sidecar-engineer\references\config-lx-amneziawg.template.json"; Write-Host "LX_TEMPLATE_EXIT=$LASTEXITCODE" } else { Write-Host "lx core not staged in D:\tmp\sb-lx" }
```

Ручная проверка скачанного релизного ассета и его SHA256 (пример для official pin):

```powershell
. D:\ocpool-dev.ps1; $z = "D:\tmp\sb-off\sing-box-1.14.12-windows-amd64.zip"; if (Test-Path $z) { (Get-FileHash $z -Algorithm SHA256).Hash.ToLower() } else { Write-Host "zip not staged" }
```

Поиск случайного импорта GPL-пакетов в исходниках (ожидается пустой вывод):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Select-String -Path go.mod,internal\**\*.go -Pattern 'SagerNet/sing-box|Leadaxe/sing-box-lx' | Select-Object Path,LineNumber,Line
```

Кроссплатформенная компиляция генератора/парсера (без Windows-специфики в парсинге URI):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; $env:GOOS="linux"; go build ./internal/singbox/...; $code=$LASTEXITCODE; Remove-Item Env:GOOS; exit $code
```
