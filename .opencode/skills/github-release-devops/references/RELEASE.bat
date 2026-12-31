@echo off
chcp 65001 >nul
REM ============================================================================
REM OCPool - релиз в один клик.
REM Запрашивает версию (пусто = patch-инкремент), затем scripts\release.ps1:
REM сборка с тестами, русский changelog, аннотированный тег v*, push тега,
REM gh release create с ocpool-windows-amd64*.exe и checksums.txt.
REM Скопируй этот файл в корень репозитория в Фазе 6.
REM ============================================================================
setlocal enabledelayedexpansion
cd /d "%~dp0"

set "VER="
set /p "VER=Введите версию (например v1.0.0) или оставьте пустым для patch-инкремента: "

where powershell >nul 2>&1
if errorlevel 1 (
    echo [OCPool] PowerShell не найден.
    pause
    exit /b 1
)

REM Пустая VER передаётся как ""; release.ps1 сам предложит авто-инкремент.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\release.ps1" -Version "%VER%"
set "RC=%ERRORLEVEL%"

if not "%RC%"=="0" (
    echo.
    echo [OCPool] РЕЛИЗ НЕ СОЗДАН, код %RC%.
    pause
    exit /b %RC%
)

echo.
echo [OCPool] Релиз опубликован.
pause
endlocal
