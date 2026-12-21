@echo off
rem One-click sync: build multi-arch image and push to Docker Hub.
rem Double-click to run; window stays open on finish.
chcp 65001 >nul
setlocal
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0sync-dockerhub.ps1" %*
set "RC=%ERRORLEVEL%"
echo.
if not "%RC%"=="0" (
  echo [FAILED] exit code %RC%
) else (
  echo [DONE]
)
echo.
pause
exit /b %RC%
