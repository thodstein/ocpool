<#
.SYNOPSIS
  Локальная сборка OCPool: проверки, PE-ресурсы, GUI и console exe, checksums.txt.

.DESCRIPTION
  Канонический скрипт сборки OCPool для Windows. В Фазе 6 копируется в
  scripts/build.ps1 репозитория и вызывается из BUILD.bat:
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1

  Скрипт намеренно НЕ содержит машин-специфичного префикса D:\ocpool-dev.ps1:
  это переносимый скрипт проекта. На машине разработчика с переполненным C:
  сначала точечно подключают ocpool-dev.ps1 в текущей сессии, затем вызывают скрипт.

.PARAMETER Version
  Версия SemVer (v1.0.0). Если не задана — берётся последний git-тег или v1.0.0-dev.

.PARAMETER Repo
  owner/repo для -X ocpool/internal/updater.DefaultRepo. По умолчанию — из git remote.

.PARAMETER SkipTests
  Пропустить go vet и go test -race (только для аварийной пересборки; релиз без тестов запрещён).

.PARAMETER NoOpen
  Не открывать каталог dist после сборки.
#>
[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$Repo = "",
    [switch]$SkipTests,
    [switch]$NoOpen
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version 2.0

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
# Скрипт лежит в scripts/, корень репозитория — на уровень выше.
$Root = (Resolve-Path (Join-Path $ScriptDir "..")).Path
Set-Location $Root

$DistDir = Join-Path $Root "dist"
$WinresVersion = "v0.3.3"

function Write-Step([string]$Message) {
    Write-Host ""
    Write-Host "==> $Message" -ForegroundColor Cyan
}

function Invoke-Native {
    param([Parameter(Mandatory = $true)][scriptblock]$Block, [string]$Name = "command")
    & $Block
    $code = $LASTEXITCODE
    if ($code -ne 0) {
        throw "$Name завершился с кодом $code"
    }
}

function Normalize-Version([string]$Raw) {
    $v = $Raw.Trim()
    if (-not $v.StartsWith("v")) { $v = "v" + $v }
    if ($v -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$') {
        throw "Некорректная версия SemVer: '$Raw' (ожидается v1.2.3)"
    }
    return $v
}

function Resolve-BuildVersion([string]$Requested) {
    if ($Requested) { return Normalize-Version $Requested }
    $tag = $null
    try { $tag = (git describe --tags --abbrev=0 2>$null | Out-String).Trim() } catch { $tag = $null }
    if ($LASTEXITCODE -eq 0 -and $tag) { return Normalize-Version $tag }
    return "v1.0.0-dev"
}

function Resolve-Repo([string]$Requested) {
    if ($Requested) { return $Requested.Trim() }
    $url = $null
    try { $url = (git config --get remote.origin.url 2>$null | Out-String).Trim() } catch { $url = $null }
    if ($url -and $url -match 'github\.com[:/](?<owner>[^/]+)/(?<name>[^/.]+?)(?:\.git)?$') {
        return "$($Matches.owner)/$($Matches.name)"
    }
    return "owner/repo"
}

Write-Host "OCPool build" -ForegroundColor Green
Write-Host "Root: $Root"

# 1. Инструменты ----------------------------------------------------------------
Write-Step "Проверка Go"
$goVersion = (go version) 2>$null
if ($LASTEXITCODE -ne 0) { throw "Go не найден в PATH. Установите Go 1.23+." }
Write-Host $goVersion

# 2. Проверки -------------------------------------------------------------------
if (-not $SkipTests) {
    Write-Step "go vet ./..."
    $env:CGO_ENABLED = "1" # race-детектор использует cgo
    Invoke-Native { go vet ./... } "go vet"

    $gcc = Get-Command gcc -ErrorAction SilentlyContinue
    if (-not $gcc) {
        throw "gcc не найден, а 'go test -race' требует cgo. Установите MinGW-w64 (или добавьте gcc в PATH), либо пересоберите с -SkipTests."
    }
    Write-Step "go test -race -count=1 ./..."
    Invoke-Native { go test -race -count=1 ./... } "go test -race"
} else {
    Write-Host "WARNING: тесты пропущены (-SkipTests). Для релиза это запрещено." -ForegroundColor Yellow
}

# 3. go-winres ------------------------------------------------------------------
Write-Step "Проверка go-winres"
$winres = Get-Command go-winres -ErrorAction SilentlyContinue
if (-not $winres) {
    Write-Host "go-winres не найден — устанавливаю $WinresVersion ..."
    $env:CGO_ENABLED = "0"
    Invoke-Native { go install "github.com/tc-hib/go-winres@$WinresVersion" } "go install go-winres"
    $gopathBin = Join-Path (go env GOPATH) "bin"
    if ($env:Path -notlike "*$gopathBin*") { $env:Path = "$gopathBin;$env:Path" }
}

$WinresJson = Join-Path $Root "cmd\ocpool\winres\winres.json"
if (Test-Path $WinresJson) {
    Write-Step "Генерация PE-ресурсов (go-winres make)"
    Push-Location (Join-Path $Root "cmd\ocpool")
    try {
        Invoke-Native { go-winres make } "go-winres make"
    } finally {
        Pop-Location
    }
} else {
    Write-Host "WARNING: $WinresJson отсутствует — сборка без иконки/Version Info." -ForegroundColor Yellow
}

# 4. Метаданные сборки ----------------------------------------------------------
$Version = Resolve-BuildVersion $Version
$Repo = Resolve-Repo $Repo
$Commit = "none"
try { $Commit = (git rev-parse HEAD 2>$null | Out-String).Trim() } catch { }
if (-not $Commit) { $Commit = "none" }
$BuildDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")

Write-Host "Version : $Version"
Write-Host "Commit  : $Commit"
Write-Host "Build   : $BuildDate"
Write-Host "Repo    : $Repo"

# 5. Сборка двух бинарников -----------------------------------------------------
Write-Step "Сборка Windows amd64 (CGO_ENABLED=0, -trimpath)"
New-Item -ItemType Directory -Force -Path $DistDir | Out-Null

$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"

# Версионные переменные существуют всегда (internal/version).
$LdCommon = "-X ocpool/internal/version.Version=$Version -X ocpool/internal/version.Commit=$Commit -X ocpool/internal/version.BuildDate=$BuildDate"
# internal/updater появляется в Фазе 6; флаг -X для отсутствующего пакета не нужен.
if (Test-Path (Join-Path $Root "internal\updater")) {
    $LdCommon += " -X ocpool/internal/updater.DefaultRepo=$Repo"
}

$GuiLd = "-s -w -H=windowsgui $LdCommon"
$ConsoleLd = "-s -w $LdCommon"

Invoke-Native {
    go build -trimpath -ldflags $GuiLd -o (Join-Path $DistDir "ocpool-windows-amd64.exe") ./cmd/ocpool
} "build gui"

Invoke-Native {
    go build -trimpath -ldflags $ConsoleLd -o (Join-Path $DistDir "ocpool-windows-amd64-console.exe") ./cmd/ocpool
} "build console"

# 6. checksums.txt --------------------------------------------------------------
Write-Step "Генерация checksums.txt"
$AssetNames = @("ocpool-windows-amd64.exe", "ocpool-windows-amd64-console.exe")
$ChecksumLines = foreach ($name in $AssetNames) {
    $assetPath = Join-Path $DistDir $name
    if (-not (Test-Path $assetPath)) { throw "Артефакт не найден после сборки: $assetPath" }
    $hash = (Get-FileHash -Path $assetPath -Algorithm SHA256).Hash.ToLowerInvariant()
    # Формат sha256sum: "<hash>  <filename>" (два пробела).
    "$hash  $name"
}
$ChecksumPath = Join-Path $DistDir "checksums.txt"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllLines($ChecksumPath, [string[]]$ChecksumLines, $utf8NoBom)
$ChecksumLines | ForEach-Object { Write-Host $_ }

# 7. Итог -----------------------------------------------------------------------
Write-Step "Готово"
Get-ChildItem $DistDir | Select-Object Name, Length | Format-Table -AutoSize

if (-not $NoOpen) {
    Start-Process explorer.exe -ArgumentList $DistDir
}
Write-Host "Сборка успешна: $DistDir" -ForegroundColor Green
