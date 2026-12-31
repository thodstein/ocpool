---
name: github-release-devops
description: "Правила CI/CD и релизов OCPool: GitHub Actions release.yml (теги v* и workflow_dispatch), go vet/test -race, go-winres, две Windows-сборки CGO_ENABLED=0, имена ассетов и checksums.txt, локальные BUILD.bat/RELEASE.bat/scripts/*.ps1, SemVer и Self-Updater через GitHub Releases (публичные/приватные репо, PAT, octet-stream, SHA256). Применять для .github/workflows, scripts/build.ps1, RELEASE/BUILD, internal/updater и публикации релизов."
---

# github-release-devops — CI/CD, релизы и самообновление

Навык обязателен для `.github/workflows/release.yml`, `scripts/build.ps1`, `BUILD.bat`, `RELEASE.bat`,
`internal/updater` и любых действий с тегами/релизами. Цель: воспроизводимый релиз `v1.0.0` с двумя
Windows-бинарниками и `checksums.txt`, который локально и в CI собирается одинаково, а встроенный
Self-Updater безопасно обновляет работающий exe.

Готовые копируемые артефакты лежат в `references/`:

- `references/release.yml` → `.github/workflows/release.yml`;
- `references/build.ps1` → `scripts/build.ps1`;
- `references/release.ps1` → `scripts/release.ps1`;
- `references/BUILD.bat` → `BUILD.bat`;
- `references/RELEASE.bat` → `RELEASE.bat`.

Это эталоны Фазы 6: workflow и скрипты ссылаются на `./cmd/ocpool`, который появляется вместе с main-пакетом.

## 1. Версионирование и теги

- Строгий SemVer с префиксом `v`: `v1.0.0`, `v1.0.1`, `v1.1.0`, `v2.0.0`; пре-релизы — `v1.1.0-rc.1`.
- Первый публичный релиз — **`v1.0.0`**.
- Тег аннотированный: `git tag -a v1.0.0 -m "OCPool v1.0.0"`.
- Версия сборки — в `internal/version` (уже есть переменные `Version`, `Commit`, `BuildDate`;
  дефолт `v1.0.0-dev`). Через `-ldflags -X` подставляются точные значения.
- Репозиторий для обновлений — `internal/updater.DefaultRepo` (создаётся в Фазе 6), значение
  `owner/repo` вшивается флагом `-X ocpool/internal/updater.DefaultRepo=...`. В CI это
  `${{ github.repository }}`, локально — из `git remote` или параметра `-Repo`.
- Не ставить тег на непроверенный коммит: сначала локально зелёные `go vet`, `go test -race`,
  обе сборки и проверка запуска console-бинарника.

## 2. GitHub Actions: `.github/workflows/release.yml`

Полный проверенный эталон — `references/release.yml`. Ключевые требования:

### 2.1 Триггеры и права

```yaml
on:
  push:
    tags: ["v*"]
  workflow_dispatch:
    inputs:
      version: { required: true, type: string }
      publish_release: { required: false, type: boolean, default: true }
      prerelease: { required: false, type: boolean, default: false }

permissions:
  contents: write
```

- Никаких более широких прав (`id-token`, `packages` и т.п.) без явной нужды.
- Один job `windows-release` на `ubuntu-latest` (там есть gcc для race); таймаут ~30 минут.

### 2.2 Шаги (порядок обязателен)

1. `actions/checkout@v4` с `fetch-depth: 0` (полная история и теги для changelog).
2. `actions/setup-go@v5` с `go-version-file: go.mod`, `cache: true`. В `go.mod` сейчас `go 1.27.5`;
   не хардкодить версию в workflow — источник истины `go.mod`.
3. `go install github.com/tc-hib/go-winres@v0.3.3` (пин версии; локально установлен v0.3.3).
4. `go vet ./...`.
5. `CGO_ENABLED=1 go test -race -count=1 ./...` (gcc на ubuntu предустановлен; race требует cgo).
6. `go-winres make` в `cmd/ocpool`, если есть `cmd/ocpool/winres/winres.json` (step `if: hashFiles(...)`).
7. Resolve версии: для push-тега — `GITHUB_REF_NAME`, для dispatch — `inputs.version`; валидация
   SemVer regex; вычисление `build_date` в RFC3339 UTC.
8. Сборка двух артефактов с `CGO_ENABLED=0 GOOS=windows GOARCH=amd64`, `-trimpath`:
   - GUI: `-ldflags "-s -w -H=windowsgui <X-флаги>"` → `dist/ocpool-windows-amd64.exe`;
   - console: `-ldflags "-s -w <X-флаги>"` (без `-H=windowsgui`) → `dist/ocpool-windows-amd64-console.exe`.
   - X-флаги: `ocpool/internal/version.Version`, `.Commit` (`${{ github.sha }}`), `.BuildDate`,
     `ocpool/internal/updater.DefaultRepo=${{ github.repository }}`.
9. `sha256sum ocpool-windows-amd64.exe ocpool-windows-amd64-console.exe > checksums.txt`
   (формат `<hash>  <filename>`, два пробела).
10. Русский `dist/RELEASE_NOTES.md`: заголовок `## OCPool <ver>`, секция `### Что нового` с
    `git log` от предыдущего тега, секции установки и проверки SHA256, встроенный checksums.
11. `actions/upload-artifact@v4` (`ocpool-windows-dist`, `dist/*`, `if-no-files-found: error`).
12. Публикация через `gh release create` (предустановлен, токен `secrets.GITHUB_TOKEN`):
    ассеты — оба exe + `checksums.txt`; `--title "OCPool <ver>"`, `--notes-file`; `--prerelease`
    для `inputs.prerelease` или версий с суффиксом `-...`; `--target $GITHUB_SHA` для dispatch.
    Если релиз уже существует (повторный прогон) — `gh release upload ... --clobber`, а не падение.

Допускается `softprops/action-gh-release@v2` с теми же файлами и русским body, но эталон использует
`gh`, чтобы не зависеть от стороннего action.

### 2.3 Чего в workflow быть не должно

- Никаких `npm`/Node-сборок фронтенда: CSS уже скомпилирован и лежит в `web/vendor`.
- Никаких загрузок sing-box в релизные ассеты: ядро скачивается самим OCPool по пинам из навыка
  `singbox-sidecar-engineer`.
- Никаких `latest` для go-winres и других tool-экшенов без пина мажора/версии.
- Никаких коммитов в репозиторий из CI (кроме явно разрешённого бота для отдельных задач; релиз
  публикует ассеты, а не пушит код).

## 3. Локальные BUILD.bat / RELEASE.bat / scripts

### 3.1 `BUILD.bat`

Тонкий лаунчер в корне: `powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\build.ps1" %*`,
проверка `%ERRORLEVEL%`, `pause` для двойного клика. Логика — в `scripts/build.ps1`.

`build.ps1` (эталон в references) выполняет:

1. `go version`;
2. `go vet ./...` и `go test -race -count=1 ./...` с `CGO_ENABLED=1` и проверкой наличия `gcc`
   (при отсутствии — понятная ошибка с предложением MinGW или `-SkipTests`);
3. установку `go-winres@v0.3.3`, если нет в PATH; `go-winres make` при наличии `winres.json`;
4. разрешение версии (параметр → `git describe --tags` → `v1.0.0-dev`) и repo (параметр →
   `git remote` → `owner/repo`);
5. две сборки с `-trimpath -ldflags "-s -w ..."` и `CGO_ENABLED=0 GOOS=windows GOARCH=amd64`;
6. `checksums.txt` через `Get-FileHash` в формате `<lower-hash>  <name>` без BOM;
7. открытие `dist/` в Explorer (если не передан `-NoOpen`).

### 3.2 `RELEASE.bat` и `release.ps1`

`RELEASE.bat` интерактивно спрашивает версию (пустой ввод = авто patch) и вызывает
`scripts/release.ps1 -Version "%VER%"`. `release.ps1`:

1. проверяет git-репозиторий и чистоту `git status --porcelain` (грязное дерево — ошибка, кроме
   `-AllowDirty`);
2. разрешает версию: параметр → `Read-Host` с предложенным patch-инкрементом → автоинкремент от
   максимального тега `vX.Y.Z` (при отсутствии тегов — `v1.0.0`);
3. валидирует SemVer и отсутствие существующего тега;
4. вызывает `scripts/build.ps1 -Version <ver>` (тесты обязательны);
5. генерирует русский `dist/RELEASE_NOTES.md` с `git log <prev>..HEAD` и checksums;
6. создаёт аннотированный тег, `git push origin <ver>` (пуш тега доставляет и связанный коммит);
7. `gh release create <ver> <assets...> --title ... --notes-file ... [--prerelease]`;
   `-NoPush` оставляет только локальные артефакты (репетиция).

Перед релизом убедись, что `gh auth status` активен (на этой машине — аккаунт `thodstein`), а
`git remote origin` указывает на целевой GitHub-репозиторий (сейчас remote ещё не задан — создание
репо отдельная задача Фазы 0; до этого `DefaultRepo` остаётся `owner/repo`).

## 4. Self-Updater (`internal/updater`)

### 4.1 Контракт

- Пакет объявляет `var DefaultRepo = "owner/repo"` (переопределяется через `-ldflags -X`).
- Проверка: `GET https://api.github.com/repos/{owner}/{repo}/releases/latest` (для pre-release
  канала — список `/releases?per_page=...` и фильтр по `prerelease`).
- Периодичность автопроверки — раз в 24 ч + ручная кнопка «Проверить обновления»; результат
  публикуется через `events.Hub` (`TypeUpdate`) и тост.
- Сравнение версий — SemVer (с учётом `v` и пре-релизов); не предлагать даунгрейд.

### 4.2 Приватный репозиторий

- PAT хранится в настройке `github_token_enc` (`SettingGithubToken`) в зашифрованном виде
  (`crypto.Cipher`), в API/логи отдаётся только маска.
- Для API-запросов: `Authorization: Bearer <PAT>`, `Accept: application/vnd.github+json`,
  заголовок `X-GitHub-Api-Version` (рекомендуется).
- Скачивание ассета приватного релиза: НЕ использовать прямую `browser_download_url` (она не принимает
  Bearer для приватных репо). Использовать API-эндпоинт
  `GET /repos/{owner}/{repo}/releases/assets/{asset_id}` с заголовком
  `Accept: application/octet-stream` — GitHub вернёт 302 на временный URL; HTTP-клиент с
  `CheckRedirect` по умолчанию последует за ним (для того хоста Authorization не пересылается
  автоматически на другой хост — это нормально и безопасно).

### 4.3 Выбор ассета и проверка SHA256

- Имя GUI-ассета строго `ocpool-windows-amd64.exe`; console-вариант
  `ocpool-windows-amd64-console.exe` обновлять не требуется (отладочный).
- `checksums.txt` скачивается из того же релиза; строка для нужного файла ищется по точному имени.
- Хеш скачанного во временный файл exe считается потоково (`sha256.New` + `io.TeeReader`).
- При несовпадении хеша обновление **отменяется**: временный файл удаляется, ошибка и событие
  показываются в UI/логе, работающий exe не трогается.
- Дополнительно можно сверять `assets[].digest` (`sha256:...`) из API.

Минимальный каркас:

```go
package updater

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "fmt"
    "io"
    "net/http"
    "strings"
    "time"
)

var DefaultRepo = "owner/repo" // переопределяется через -ldflags -X

type Release struct {
    TagName    string  `json:"tag_name"`
    Name       string  `json:"name"`
    Prerelease bool    `json:"prerelease"`
    Body       string  `json:"body"`
    Assets     []Asset `json:"assets"`
}

type Asset struct {
    ID   int64  `json:"id"`
    Name string `json:"name"`
    URL  string `json:"url"` // API URL ассета
    Digest string `json:"digest"`
}

type Client struct {
    Repo  string
    Token string // PAT для приватного репо; пусто для публичного
    HTTP  *http.Client
}

func New(repo, token string) *Client {
    if repo == "" {
        repo = DefaultRepo
    }
    return &Client{Repo: repo, Token: token, HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (c *Client) Latest(ctx context.Context) (*Release, error) {
    u := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", c.Repo)
    req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
    if err != nil {
        return nil, err
    }
    req.Header.Set("Accept", "application/vnd.github+json")
    if c.Token != "" {
        req.Header.Set("Authorization", "Bearer "+c.Token)
    }
    resp, err := c.HTTP.Do(req)
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
        return nil, fmt.Errorf("github releases: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
    }
    var rel Release
    if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
        return nil, err
    }
    return &rel, nil
}

// DownloadAsset скачивает ассет через API (octet-stream) и потоково считает SHA256.
// Возвращает путь к временному файлу и hex-хеш.
func (c *Client) DownloadAsset(ctx context.Context, a Asset, dst io.Writer) (string, error) {
    req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
    if err != nil {
        return "", err
    }
    req.Header.Set("Accept", "application/octet-stream")
    if c.Token != "" {
        req.Header.Set("Authorization", "Bearer "+c.Token)
    }
    resp, err := c.HTTP.Do(req)
    if err != nil {
        return "", err
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        return "", fmt.Errorf("asset download: HTTP %d", resp.StatusCode)
    }
    h := sha256.New()
    if _, err := io.Copy(io.MultiWriter(dst, h), resp.Body); err != nil {
        return "", err
    }
    return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyChecksum ищет строку "<hash>  <name>" в содержимом checksums.txt.
func VerifyChecksum(checksums []byte, name, actualHex string) error {
    for _, line := range strings.Split(string(checksums), "\n") {
        f := strings.Fields(line)
        if len(f) >= 2 && f[len(f)-1] == name {
            if !strings.EqualFold(f[0], actualHex) {
                return fmt.Errorf("sha256 mismatch for %s: want %s, got %s", name, f[0], actualHex)
            }
            return nil
        }
    }
    return fmt.Errorf("checksum for %s not found in checksums.txt", name)
}
```

После успешной проверки — последовательность замены из навыка `windows-zero-touch` (раздел «Атомарное
самообновление»): drain HTTP → остановка Job Object/sing-box → `wal_checkpoint(TRUNCATE)` и Close БД →
rename exe в `.old` → установка нового → запуск `--cleanup-old`.

## 5. Правила репозитория и гигиена

- `dist/` **никогда не коммитится** (уже в `.gitignore`: `/dist/`, `*.exe`, `*.old`, `*.syso`,
  `checksums.txt` внутри dist). Артефакты живут в GitHub Releases и артефактах workflow.
- Не коммитить `data/`, `*.db*`, `*.key`, `*.dpapi`, `.env`, `*.log` — это уже отражено в `.gitignore`.
- `scripts/build.ps1` и `scripts/release.ps1` коммитятся (это исходники автоматизации), а вот
  временные `D:\tmp`-артефакты проверок — вне репозитория.
- Перед созданием тега локально: `go build ./...`, `go vet ./...`, `go test -race ./...`,
  полный `scripts/build.ps1`, ручной запуск console-бинарника и проход по UI.
- Changelog — на русском языке (по ТЗ), с фактическими изменениями; не публиковать пустые
  «release» без ассетов.
- Не делать `git commit`/`push` от имени агента без явной просьбы пользователя; навык описывает
  процесс, который запускает пользователь через RELEASE.bat или явную команду.

## 6. Чек-лист релиза

- [ ] Версия SemVer с `v`, тег аннотированный; рабочее дерево чистое.
- [ ] Локально зелёные `vet` и `test -race` (CGO=1 + gcc), обе сборки и checksums.
- [ ] Workflow триггерится тегом и dispatch; `permissions: contents: write`; версии Go/go-winres зафиксированы.
- [ ] Имена ассетов точные: `ocpool-windows-amd64.exe`, `ocpool-windows-amd64-console.exe`, `checksums.txt`.
- [ ] checksums в формате `<hash>  <filename>`; release notes на русском.
- [ ] `DefaultRepo` вшит в CI через `${{ github.repository }}`; локально — из remote.
- [ ] Self-Updater: приватный PAT, `Accept: application/octet-stream` для `/releases/assets/{id}`,
      SHA256-сверка, отмена при несовпадении; атомарная замена с checkpoint и `--cleanup-old`.
- [ ] `dist/` и бинарники не попали в git.

## 7. Команды проверки

Все локальные команды PowerShell начинаются с подключения dev-окружения (кэши Go/TEMP на D:).

Базовые проверки до релиза:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...; go vet ./...
```

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./...
```

Синтаксическая проверка reference-скриптов из этого навыка (без запуска сборки; cmd/ocpool может ещё не быть):

```powershell
. D:\ocpool-dev.ps1; $dir="D:\OpenCode Free Pool\ocpool\.opencode\skills\github-release-devops\references"; Get-ChildItem $dir -Filter *.ps1 | ForEach-Object { $e=$null; [System.Management.Automation.Language.Parser]::ParseFile($_.FullName,[ref]$null,[ref]$e) | Out-Null; if ($e.Count) { "FAIL $($_.Name)"; $e | ForEach-Object { $_.Message } } else { "OK $($_.Name)" } }
```

Проверка YAML workflow на базовый синтаксис (если доступен `actionlint`):

```powershell
. D:\ocpool-dev.ps1; $yml="D:\OpenCode Free Pool\ocpool\.opencode\skills\github-release-devops\references\release.yml"; if (Get-Command actionlint -ErrorAction SilentlyContinue) { actionlint $yml } else { Write-Host "actionlint не установлен; выполни визуальную проверку отступов и копируй файл как .github/workflows/release.yml" }
```

Локальный прогон сборки (после появления `cmd/ocpool` и копирования скриптов в `scripts/`):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

Проверка формата checksums после сборки:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Get-Content .\dist\checksums.txt; $h=(Get-FileHash .\dist\ocpool-windows-amd64.exe -Algorithm SHA256).Hash.ToLower(); Select-String -Path .\dist\checksums.txt -Pattern $h
```

Проверка, что dist и артефакты игнорируются git:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; git check-ignore dist/ocpool-windows-amd64.exe; git status --short
```

Релиз вручную (когда репозиторий создан и есть remote; только по явной команде пользователя):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; .\RELEASE.bat
```

Проверка последнего релиза через API (публичный или с GH_TOKEN для приватного):

```powershell
. D:\ocpool-dev.ps1; gh release view v1.0.0 --repo <OWNER>/<REPO> --json tagName,assets --jq '.tagName, (.assets[].name)'
```
