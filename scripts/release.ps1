#Requires -Version 5.1
<#
.SYNOPSIS
  Интерактивная публикация релиза OCPool: версия -> сборка -> git tag -> push -> GitHub Release.
.DESCRIPTION
  Запускается через RELEASE.bat. Требует авторизованный gh CLI и настроенный git remote origin.
#>
[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$Repo = "",
    [switch]$SkipBuild,
    [switch]$NoPush
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
Set-Location $Root

function Fail([string]$Message) {
    Write-Host "ОШИБКА: $Message" -ForegroundColor Red
    exit 1
}

# --- Автоинкремент patch-версии ----------------------------------------------
$tags = @()
try { $tags = @(git tag --list "v*" --sort=-v:refname 2>$null) } catch { }
$latest = ""
if ($tags.Count -gt 0) { $latest = ($tags[0] | Out-String).Trim() }
$suggest = "v1.0.0"
if ($latest -match '^v(\d+)\.(\d+)\.(\d+)$') {
    $suggest = "v$($Matches[1]).$($Matches[2]).$([int]$Matches[3] + 1)"
}

if (-not $Version) {
    $latestText = if ($latest) { $latest } else { "нет" }
    $answer = Read-Host "Новая версия SemVer (последний тег: $latestText; Enter = $suggest)"
    if ([string]::IsNullOrWhiteSpace($answer)) { $Version = $suggest } else { $Version = $answer.Trim() }
}
if (-not $Version.StartsWith("v")) { $Version = "v" + $Version }
if ($Version -notmatch '^v\d+\.\d+\.\d+([-.+][0-9A-Za-z.-]+)?$') {
    Fail "Некорректная версия '$Version' (ожидается v1.2.3)"
}

# --- Проверка gh --------------------------------------------------------------
$null = gh auth status 2>&1
if ($LASTEXITCODE -ne 0) { Fail "gh не авторизован. Выполните: gh auth login" }

# --- Сборка -------------------------------------------------------------------
if (-not $SkipBuild) {
    Write-Host ""
    Write-Host "==> Сборка $Version" -ForegroundColor Cyan
    & (Join-Path $Root "scripts\build.ps1") -Version $Version -Repo $Repo -NoOpen
    if ($LASTEXITCODE -ne 0) { Fail "Сборка завершилась с ошибкой" }
}

$dist = Join-Path $Root "dist"
$files = @()
foreach ($name in @("ocpool-windows-amd64.exe", "ocpool-windows-amd64-console.exe", "checksums.txt")) {
    $p = Join-Path $dist $name
    if (-not (Test-Path $p)) { Fail "Не найден артефакт $p — сначала выполните сборку" }
    $files += $p
}

# --- Коммит изменений и тег ---------------------------------------------------
if (-not $NoPush) {
    git add -A
    $status = @(git status --porcelain)
    if ($status.Count -gt 0) {
        git commit -m "release: $Version" | Out-Null
        if ($LASTEXITCODE -ne 0) { Fail "git commit не выполнен" }
    }
    $tagExists = $false
    git rev-parse -q --verify "refs/tags/$Version" 2>$null | Out-Null
    if ($LASTEXITCODE -eq 0) { $tagExists = $true }
    if (-not $tagExists) {
        git tag -a $Version -m "OCPool $Version"
        if ($LASTEXITCODE -ne 0) { Fail "git tag не создан" }
    }
    Write-Host "==> git push origin HEAD и тег $Version" -ForegroundColor Cyan
    git push origin HEAD
    if ($LASTEXITCODE -ne 0) { Fail "git push HEAD не выполнен" }
    git push origin $Version
    if ($LASTEXITCODE -ne 0) { Fail "git push тега не выполнен" }
}

# --- Список изменений на русском ---------------------------------------------
$prev = ""
try {
    $p = (git describe --tags --abbrev=0 "$Version^" 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and $p) { $prev = $p }
} catch { }
$range = if ($prev) { "$prev..$Version" } else { $Version }
$logLines = @()
try {
    $logLines = @(git log --no-merges --pretty=format:"- %s" $range 2>$null)
} catch { }
if ($logLines.Count -eq 0) { $logLines = @("- Первый релиз OCPool") }

$notes = @()
$notes += "## OCPool $Version"
$notes += ""
$notes += "### Что изменилось"
$notes += ($logLines -join "`n")
$notes += ""
$notes += "### Артефакты"
$notes += "- ``ocpool-windows-amd64.exe`` — GUI-сборка (без консоли, CGO_ENABLED=0)"
$notes += "- ``ocpool-windows-amd64-console.exe`` — отладочная консольная сборка"
$notes += "- ``checksums.txt`` — SHA256 контрольные суммы"
$notesPath = Join-Path $dist "RELEASE_NOTES.md"
[System.IO.File]::WriteAllText($notesPath, ($notes -join "`n") + "`n", (New-Object System.Text.UTF8Encoding($false)))

# --- Публикация на вкладке Releases ------------------------------------------
Write-Host "==> Публикация GitHub Release $Version" -ForegroundColor Cyan
$relExists = $false
gh release view $Version 2>$null | Out-Null
if ($LASTEXITCODE -eq 0) { $relExists = $true }
if ($relExists) {
    gh release upload $Version @files --clobber
    if ($LASTEXITCODE -ne 0) { Fail "gh release upload не выполнен" }
    gh release edit $Version --title "OCPool $Version" --notes-file $notesPath
    if ($LASTEXITCODE -ne 0) { Fail "gh release edit не выполнен" }
} else {
    gh release create $Version @files --title "OCPool $Version" --notes-file $notesPath
    if ($LASTEXITCODE -ne 0) { Fail "gh release create не выполнен" }
}

Write-Host ""
Write-Host "Релиз $Version опубликован." -ForegroundColor Green
gh release view $Version --json url,assets --jq '.url, (.assets[] | .name + "  " + (.size|tostring) + " bytes")'
