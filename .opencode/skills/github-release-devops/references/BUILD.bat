@echo off
chcp 65001 >nul
REM ============================================================================
REM OCPool - локальная сборка в один клик.
REM Вызывает scripts\build.ps1 (go vet, go test -race, go-winres, оба exe,
REM checksums.txt, открытие каталога dist).
REM Скопируй этот файл в корень репозитория в Фазе 6.
REM ============================================================================
setlocal
cd /d "%~dp0"

where powershell >nul 2>&1
if errorlevel 1 (
    echo [OCPool] PowerShell не найден. Установите PowerShell 5.1+ или PowerShell 7.
    pause
    exit /b 1
)

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\build.ps1" %*
set "RC=%ERRORLEVEL%"

if not "%RC%"=="0" (
    echo.
    echo [OCPool] СБОРКА НЕ УДАЛАСЬ, код %RC%.
    pause
    exit /b %RC%
)

echo.
echo [OCPool] Сборка успешна. Артефакты в %~dp0dist
pause
endlocal
