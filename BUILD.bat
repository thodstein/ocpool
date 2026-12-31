@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"
echo [OCPool] Локальная сборка: тесты, go-winres, exe, checksums...
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\build.ps1" %*
set EXITCODE=%ERRORLEVEL%
echo.
if "%EXITCODE%"=="0" (
  echo [OCPool] Сборка завершена успешно. Артефакты: dist\
) else (
  echo [OCPool] Сборка завершилась с ошибкой (код %EXITCODE%).
)
pause
exit /b %EXITCODE%
