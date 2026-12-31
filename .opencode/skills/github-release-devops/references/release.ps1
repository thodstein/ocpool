<#
.SYNOPSIS
  Локальный релиз OCPool: версия (запрос/auto patch), сборка с тестами,
  аннотированный тег, push тега и публикация GitHub Release с русским changelog.

.DESCRIPTION
  Канонический release-скрипт; в Фазе 6 копируется в scripts/release.ps1.
  Вызывается из RELEASE.bat. Требует: git, gh (авторизован), gcc для -race.

.PARAMETER Version
  Версия SemVer (v1.0.0). Если пусто — интерактивный запрос; если и там пусто —
  автоматический patch-инкремент от последнего тега.

.PARAMETER Prerelease
  Пометить релиз как pre-release. Автоматически включается для версий с суффиксом (-rc.1 и т.п.).

.PARAMETER AllowDirty
  Разрешить нечистый рабочий каталог (по умолчанию релиз из dirty-дерева запрещён).

.PARAMETER NoPush
  Не пушить тег и не создавать GitHub Release (локальная репетиция).

.PARAMETER SkipTests
  Пробросить -SkipTests в build.ps1 (для аварийных случаев; релиз без тестов запрещён).
#>
[CmdletBinding()]
param(
    [string]$Version = "",
    [switch]$Prerelease,
    [switch]$AllowDirty,
    [switch]$NoPush,
    [switch]$SkipTests
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version 2.0

$ScriptDir = $PSScriptRoot
$Root = (Resolve-Path (Join-Path $ScriptDir "..")).Path
Set-Location $Root
$DistDir = Join-Path $Root "dist"

function Write-Step([string]$Message) {
    Write-Host ""
    Write-Host "==> $Message" -ForegroundColor Cyan
}

function Get-LatestVersionTag {
    $tags = git tag --list "v*" 2>$null
    if ($LASTEXITCODE -ne 0 -or -not $tags) { return $null }
    $best = $null
    $bestParts = $null
    foreach ($t in $tags) {
        $name = $t.Trim()
        if ($name -notmatch '^v(\d+)\.(\d+)\.(\d+)$') { continue }
        $parts = @([int]$Matches[1], [int]$Matches[2], [int]$Matches[3])
        if ($null -eq $bestParts) {
            $best = $name; $bestParts = $parts; continue
        }
        $isGreater = $false
        for ($i = 0; $i -lt 3; $i++) {
            if ($parts[$i] -gt $bestParts[$i]) { $isGreater = $true; break }
            if ($parts[$i] -lt $bestParts[$i]) { break }
        }
        if ($isGreater) { $best = $name; $bestParts = $parts }
    }
    return $best
}

function Get-NextPatchVersion([string]$Latest) {
    if (-not $Latest) { return "v1.0.0" }
    if ($Latest -match '^v(\d+)\.(\d+)\.(\d+)$') {
        return "v$($Matches[1]).$($Matches[2]).$([int]$Matches[3] + 1)"
    }
    return "v1.0.0"
}

# 1. Репозиторий и чистота дерева ----------------------------------------------
Write-Step "Проверка git-репозитория"
git rev-parse --is-inside-work-tree *> $null
if ($LASTEXITCODE -ne 0) { throw "Каталог не является git-репозиторием: $Root" }

if (-not $AllowDirty) {
    $status = (git status --porcelain 2>$null | Out-String).Trim()
    if ($status) {
        Write-Host $status
        throw "Рабочий каталог не чист. Сделайте commit или используйте -AllowDirty (не рекомендуется для релиза)."
    }
}

# 2. Версия: параметр -> запрос -> auto patch -----------------------------------
if (-not $Version) {
    $latest = Get-LatestVersionTag
    $suggested = Get-NextPatchVersion $latest
    Write-Host "Последний релизный тег: $(if ($latest) { $latest } else { 'отсутствует' })"
    $entered = Read-Host "Введите версию (Enter — авто patch: $suggested)"
    if ($entered -and $entered.Trim()) { $Version = $entered.Trim() }
    else { $Version = $suggested }
}
if (-not $Version.StartsWith("v")) { $Version = "v" + $Version }
if ($Version -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$') {
    throw "Некорректная SemVer-версия: $Version (ожидается v1.2.3 или v1.2.3-rc.1)"
}

$existing = git rev-parse --verify --quiet "refs/tags/$Version" 2>$null
if ($LASTEXITCODE -eq 0 -and $existing) {
    throw "Тег $Version уже существует. Выберите новую версию."
}

$isPre = $Prerelease.IsPresent -or ($Version -match '-')
Write-Host "Версия релиза: $Version (prerelease=$isPre)" -ForegroundColor Green

# 3. Сборка через единый build.ps1 ----------------------------------------------
Write-Step "Сборка и проверки (scripts/build.ps1)"
$buildScript = Join-Path $ScriptDir "build.ps1"
if (-not (Test-Path $buildScript)) { throw "Не найден $buildScript" }
$buildArgs = @("-Version", $Version)
if ($SkipTests) { $buildArgs += "-SkipTests" }
& $buildScript @buildArgs
if ($LASTEXITCODE -ne 0) { throw "build.ps1 завершился с кодом $LASTEXITCODE" }

$exe = Join-Path $DistDir "ocpool-windows-amd64.exe"
$console = Join-Path $DistDir "ocpool-windows-amd64-console.exe"
$checksums = Join-Path $DistDir "checksums.txt"
foreach ($f in @($exe, $console, $checksums)) {
    if (-not (Test-Path $f)) { throw "Отсутствует ожидаемый артефакт: $f" }
}

# 4. Русский changelog ----------------------------------------------------------
Write-Step "Формирование RELEASE_NOTES.md"
$prevTag = Get-LatestVersionTag
if ($prevTag) {
    $commits = git log --pretty=format:"- %s" "$prevTag..HEAD" 2>$null
} else {
    $commits = git log --pretty=format:"- %s" -n 30 2>$null
}
if (-not $commits) { $commits = @("- Технический релиз.") }
$commitText = ($commits | Out-String).TrimEnd()
$checksumText = (Get-Content $checksums -Raw).TrimEnd()

$notes = @"
## OCPool $Version

Автономный локальный ротатор аккаунтов и прокси для OpenCode. Сборка Windows amd64 (pure Go, CGO_ENABLED=0).

### Что нового

$commitText

### Установка

1. Скачайте ``ocpool-windows-amd64.exe`` (GUI, без консоли) или ``ocpool-windows-amd64-console.exe`` (отладочный).
2. При необходимости проверьте SHA256 по ``checksums.txt``.
3. Запустите exe; данные по умолчанию создаются в ``%LOCALAPPDATA%\OCPool`` (или в ``data\`` рядом с exe при ``portable.flag``).

### Проверка целостности (PowerShell)

``````powershell
Get-FileHash .\ocpool-windows-amd64.exe -Algorithm SHA256
``````

Контрольные суммы:

``````
$checksumText
``````
"@
$NotesPath = Join-Path $DistDir "RELEASE_NOTES.md"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($NotesPath, $notes, $utf8NoBom)

# 5. Тег и push -----------------------------------------------------------------
if ($NoPush) {
    Write-Host "NoPush: тег и релиз не создаются. Артефакты готовы в $DistDir" -ForegroundColor Yellow
    exit 0
}

Write-Step "Создание аннотированного тега $Version"
git tag -a $Version -m "OCPool $Version"
if ($LASTEXITCODE -ne 0) { throw "Не удалось создать тег $Version" }

Write-Step "Push тега $Version"
git push origin $Version
if ($LASTEXITCODE -ne 0) { throw "Не удалось запушить тег $Version (проверьте remote и права)" }

# 6. GitHub Release -------------------------------------------------------------
Write-Step "Создание GitHub Release"
$gh = Get-Command gh -ErrorAction SilentlyContinue
if (-not $gh) { throw "gh CLI не найден. Установите GitHub CLI и выполните 'gh auth login'." }

$ghArgs = @(
    "release", "create", $Version,
    $exe, $console, $checksums,
    "--title", "OCPool $Version",
    "--notes-file", $NotesPath
)
if ($isPre) { $ghArgs += "--prerelease" }

& gh @ghArgs
if ($LASTEXITCODE -ne 0) { throw "gh release create завершился с кодом $LASTEXITCODE" }

Write-Step "Релиз опубликован"
& gh release view $Version --json url --jq .url
Write-Host "Готово: OCPool $Version" -ForegroundColor Green
