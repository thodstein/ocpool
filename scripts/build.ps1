#Requires -Version 5.1
<#
.SYNOPSIS
  Локальная сборка OCPool одним скриптом: тесты, go-winres, GUI/console exe, checksums.txt.
.DESCRIPTION
  Запускается через BUILD.bat или напрямую:
    powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1
  Требования: Go 1.23+, go-winres (устанавливается автоматически при наличии сети).
  Для go test -race нужен компилятор C (MinGW-w64 gcc в PATH); без него скрипт
  выполнит обычный go test и выведет предупреждение.
#>
[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$Repo = "",
    [switch]$SkipTests,
    [switch]$NoOpen
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
Set-Location $Root
$DistDir = Join-Path $Root "dist"

function Step([string]$Message) {
    Write-Host ""
    Write-Host "==> $Message" -ForegroundColor Cyan
}

function Invoke-Checked {
    param([Parameter(Mandatory = $true)][scriptblock]$Block, [string]$Name = "command")
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "$Name завершилась с ошибкой (код $LASTEXITCODE)" }
}

# --- Версия и репозиторий -----------------------------------------------------
if (-not $Version) {
    try {
        $t = (git describe --tags --abbrev=0 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -eq 0 -and $t) { $Version = $t }
    } catch { }
}
if (-not $Version) { $Version = "v1.0.0-dev" }
$Version = $Version.Trim()
if (-not $Version.StartsWith("v")) { $Version = "v" + $Version }
if ($Version -notmatch '^v\d+\.\d+\.\d+([-.+][0-9A-Za-z.-]+)?$') {
    throw "Некорректная версия '$Version' (ожидается SemVer, например v1.0.0)"
}
$verNum = "1.0.0.0"
if ($Version -match '^v(\d+)\.(\d+)\.(\d+)') {
    $verNum = "$($Matches[1]).$($Matches[2]).$($Matches[3]).0"
}

if (-not $Repo) {
    try {
        $url = (git config --get remote.origin.url 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -eq 0 -and $url -match 'github\.com[:/](?<owner>[^/]+)/(?<name>[^/.]+?)(?:\.git)?$') {
            $Repo = "$($Matches['owner'])/$($Matches['name'])"
        }
    } catch { }
}
if (-not $Repo) { $Repo = "thodstein/ocpool" }

$Commit = "none"
try { $c = (git rev-parse HEAD 2>$null | Out-String).Trim(); if ($LASTEXITCODE -eq 0 -and $c) { $Commit = $c } } catch { }
$BuildDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")

Write-Host "OCPool build" -ForegroundColor Green
Write-Host "Root: $Root"
Write-Host "Version: $Version | Commit: $Commit | Repo: $Repo"

# --- Go ----------------------------------------------------------------------
Step "Проверка Go"
$goVersion = $null
try { $goVersion = (& { go version } 2>$null | Out-String).Trim() } catch { }
if ($LASTEXITCODE -ne 0 -or -not $goVersion) { throw "Go не найден в PATH. Установите Go 1.23+." }
Write-Host $goVersion

# --- Тесты -------------------------------------------------------------------
if (-not $SkipTests) {
    Step "go vet ./..."
    $env:CGO_ENABLED = "0"
    Invoke-Checked { go vet ./... } "go vet"

    $gcc = Get-Command gcc -ErrorAction SilentlyContinue
    if ($gcc) {
        Step "go test -race -count=1 ./..."
        $env:CGO_ENABLED = "1"
        Invoke-Checked { go test -race -count=1 ./... } "go test -race"
    } else {
        Step "go test -count=1 ./... (gcc не найден — race-режим локально недоступен)"
        Write-Host "WARNING: установите MinGW-w64 gcc в PATH, чтобы выполнять go test -race локально." -ForegroundColor Yellow
        $env:CGO_ENABLED = "0"
        Invoke-Checked { go test -count=1 ./... } "go test"
    }
} else {
    Write-Host "WARNING: тесты пропущены (-SkipTests)." -ForegroundColor Yellow
}

# --- go-winres: иконка и Version Info ---------------------------------------
Step "go-winres: вшивание иконки и PE-метаданных"
$env:CGO_ENABLED = "0"
$winres = Get-Command go-winres -ErrorAction SilentlyContinue
if (-not $winres) {
    $gopathBin = Join-Path (go env GOPATH) "bin"
    if (Test-Path (Join-Path $gopathBin "go-winres.exe")) {
        $env:Path = "$gopathBin;$env:Path"
    } else {
        Write-Host "go-winres не найден — устанавливаю github.com/tc-hib/go-winres@latest ..."
        Invoke-Checked { go install github.com/tc-hib/go-winres@latest } "go install go-winres"
        $env:Path = "$gopathBin;$env:Path"
    }
}
if (-not (Test-Path (Join-Path $Root "cmd\ocpool\winres\icon.png"))) {
    Invoke-Checked { go run ./tools/genicon } "genicon"
}
Invoke-Checked { go-winres make --in cmd\ocpool\winres\winres.json --out cmd\ocpool\rsrc --arch amd64 --product-version $verNum --file-version $verNum } "go-winres"

# --- Сборка ------------------------------------------------------------------
Step "Сборка dist\ocpool.exe (GUI, CGO_ENABLED=0, -trimpath, windowsgui)"
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$ldBase = "-s -w -X ocpool/internal/version.Version=$Version -X ocpool/internal/version.Commit=$Commit -X ocpool/internal/version.BuildDate=$BuildDate -X ocpool/internal/updater.DefaultRepo=$Repo"
if (-not (Test-Path $DistDir)) { New-Item -ItemType Directory -Path $DistDir | Out-Null }
Get-ChildItem $DistDir -File -ErrorAction SilentlyContinue | Remove-Item -Force
Invoke-Checked { go build -trimpath -ldflags "$ldBase -H=windowsgui" -o (Join-Path $DistDir "ocpool.exe") ./cmd/ocpool } "go build GUI"

Step "Сборка dist\ocpool-console.exe (отладочный, с консолью)"
Invoke-Checked { go build -trimpath -ldflags "$ldBase" -o (Join-Path $DistDir "ocpool-console.exe") ./cmd/ocpool } "go build console"

# Имена ассетов для GitHub Releases.
Copy-Item (Join-Path $DistDir "ocpool.exe") (Join-Path $DistDir "ocpool-windows-amd64.exe") -Force
Copy-Item (Join-Path $DistDir "ocpool-console.exe") (Join-Path $DistDir "ocpool-windows-amd64-console.exe") -Force

Step "Генерация dist\checksums.txt (SHA256)"
$lines = @()
foreach ($name in @("ocpool.exe", "ocpool-console.exe", "ocpool-windows-amd64.exe", "ocpool-windows-amd64-console.exe")) {
    $p = Join-Path $DistDir $name
    $h = (Get-FileHash -Algorithm SHA256 -Path $p).Hash.ToLower()
    $lines += "$h  $name"
}
$checksumsPath = Join-Path $DistDir "checksums.txt"
[System.IO.File]::WriteAllLines($checksumsPath, $lines, (New-Object System.Text.UTF8Encoding($false)))

Write-Host ""
Write-Host "Сборка завершена: $Version ($Repo)" -ForegroundColor Green
Get-ChildItem $DistDir | Sort-Object Name | Format-Table Name, Length -AutoSize
Write-Host "checksums.txt:" -ForegroundColor Cyan
Get-Content $checksumsPath

if (-not $NoOpen) {
    try { Start-Process explorer.exe $DistDir } catch { }
}
