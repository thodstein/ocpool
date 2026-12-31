@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"
echo [OCPool] Публикация релиза: версия - сборка - тег - push - GitHub Release...
powershell -NoProfile -ExecutionPolicy Bypass -File "scripts\release.ps1" %*
set EXITCODE=%ERRORLEVEL%
echo.
if "%EXITCODE%"=="0" (
  echo [OCPool] Релиз опубликован.
) else (
  echo [OCPool] Публикация релиза не удалась (код %EXITCODE%).
)
pause
exit /b %EXITCODE%
