@echo off
setlocal

echo [INFO] Starting OCR Server...
echo [INFO] Python Path: C:\Users\DesolateYH\Miniconda3\envs\paddle_env\python.exe
echo [INFO] Script Path: %~dp0python_service\ocr_server.py

cd /d "%~dp0python_service"

"C:\Users\DesolateYH\Miniconda3\envs\paddle_env\python.exe" ocr_server.py

if %ERRORLEVEL% NEQ 0 (
    echo [ERROR] OCR Server crashed or failed to start.
    timeout /t 3
)
