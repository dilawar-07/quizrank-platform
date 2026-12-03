@echo off
setlocal
cd /d "%~dp0"
where py.exe >nul 2>nul
if not errorlevel 1 (
  py -3 launcher.py
  goto done
)
where python.exe >nul 2>nul
if not errorlevel 1 (
  python launcher.py
  goto done
)
echo Python 3.10 or later was not found. Install Python from python.org and reopen this launcher.
:done
pause
