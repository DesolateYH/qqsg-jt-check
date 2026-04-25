#!/usr/bin/env bash
# Build all Go binaries as Windows .exe files.
#
# Works in Git Bash / WSL-with-windows-go / MSYS2. On native Windows use
# build.bat instead (same output).
#
# Usage:
#   ./build.sh            # build all three
#   ./build.sh main       # build only the main desktop app
#   ./build.sh server     # build only qqsg-server.exe
#   ./build.sh cli        # build only qqsg-cli.exe

set -euo pipefail

cd "$(dirname "$0")"

build_main() {
    echo "==> Building qqsg-jt-check.exe (main desktop app with OCR/UI)..."
    go build -trimpath -ldflags "-s -w" -o qqsg-jt-check.exe .
}

build_server() {
    echo "==> Building qqsg-server.exe (remote data receiver)..."
    go build -trimpath -ldflags "-s -w" -o qqsg-server.exe ./cmd/server
}

build_cli() {
    echo "==> Building qqsg-cli.exe (CLI client)..."
    go build -trimpath -ldflags "-s -w" -o qqsg-cli.exe ./cmd/cli
}

target="${1:-all}"
case "$target" in
    main)   build_main ;;
    server) build_server ;;
    cli)    build_cli ;;
    all)
        build_main
        build_server
        build_cli
        ;;
    *)
        echo "Unknown target: $target" >&2
        echo "Usage: $0 [all|main|server|cli]" >&2
        exit 2
        ;;
esac

echo "==> Done."
ls -lh qqsg-*.exe 2>/dev/null || true
