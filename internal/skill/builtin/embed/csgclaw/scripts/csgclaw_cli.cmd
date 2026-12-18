@echo off
setlocal
set "SCRIPT=%~dp0csgclaw_cli.py"

where py >nul 2>nul
if not errorlevel 1 goto use_py
where python >nul 2>nul
if not errorlevel 1 goto use_python
where python3 >nul 2>nul
if not errorlevel 1 goto use_python3

echo Python 3 not found. Install Python 3, or call csgclaw-cli directly. 1>&2
exit /b 9009

:use_py
py -3 "%SCRIPT%" %*
exit /b %errorlevel%

:use_python
python "%SCRIPT%" %*
exit /b %errorlevel%

:use_python3
python3 "%SCRIPT%" %*
exit /b %errorlevel%
