@echo off
REM Build all Go binaries as Windows .exe files.
REM Usage:
REM   build.bat           Build all three
REM   build.bat main      Build only qqsg-jt-check.exe
REM   build.bat server    Build only qqsg-server.exe
REM   build.bat cli       Build only qqsg-cli.exe

setlocal enabledelayedexpansion
cd /d "%~dp0"

set "TARGET=%~1"
if "%TARGET%"=="" set "TARGET=all"

if /I "%TARGET%"=="main"   goto :main
if /I "%TARGET%"=="server" goto :server
if /I "%TARGET%"=="cli"    goto :cli
if /I "%TARGET%"=="all"    goto :all

echo Unknown target: %TARGET%
echo Usage: build.bat [all^|main^|server^|cli]
exit /b 2

:main
echo ==^> Building qqsg-jt-check.exe (main desktop app with OCR/UI)...
go build -trimpath -ldflags "-s -w" -o qqsg-jt-check.exe .
if errorlevel 1 exit /b 1
goto :done

:server
echo ==^> Building qqsg-server.exe (remote data receiver)...
go build -trimpath -ldflags "-s -w" -o qqsg-server.exe ./cmd/server
if errorlevel 1 exit /b 1
goto :done

:cli
echo ==^> Building qqsg-cli.exe (CLI client)...
go build -trimpath -ldflags "-s -w" -o qqsg-cli.exe ./cmd/cli
if errorlevel 1 exit /b 1
goto :done

:all
echo ==^> Building qqsg-jt-check.exe (main desktop app with OCR/UI)...
go build -trimpath -ldflags "-s -w" -o qqsg-jt-check.exe .
if errorlevel 1 exit /b 1
echo ==^> Building qqsg-server.exe (remote data receiver)...
go build -trimpath -ldflags "-s -w" -o qqsg-server.exe ./cmd/server
if errorlevel 1 exit /b 1
echo ==^> Building qqsg-cli.exe (CLI client)...
go build -trimpath -ldflags "-s -w" -o qqsg-cli.exe ./cmd/cli
if errorlevel 1 exit /b 1

:done
echo ==^> Done.
dir qqsg-*.exe 2>nul
endlocal
