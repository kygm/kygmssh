#!/usr/bin/env bash
# Checks, tests and builds kygmssh for 64-bit Linux (Intel/AMD and ARM) into the dist folder.
# Works on Linux, macOS, WSL or Git Bash on Windows.
# Usage:  ./build-linux.sh

set -euo pipefail
cd "$(dirname "$0")"

step() {
    echo "==> $1"
}

if ! command -v go >/dev/null 2>&1; then
    if [ -x "/c/Program Files/Go/bin/go.exe" ]; then
        export PATH="$PATH:/c/Program Files/Go/bin"
    else
        echo "Go is not installed. Get it from https://go.dev/dl/ or your package manager." >&2
        exit 1
    fi
fi

step "Checking formatting"
unformatted_files="$(gofmt -l .)"
if [ -n "$unformatted_files" ]; then
    echo "Run 'gofmt -w .' to format: $unformatted_files" >&2
    exit 1
fi

step "Checking code"
GOOS=linux go vet ./...
go vet ./...

step "Running tests"
go test -count=1 ./...

mkdir -p dist
export CGO_ENABLED=0

step "Building dist/kygmssh (Intel/AMD)"
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/kygmssh .

step "Building dist/kygmssh-linux-arm64 (ARM)"
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/kygmssh-linux-arm64 .

chmod +x dist/kygmssh dist/kygmssh-linux-arm64

echo
echo "Built dist/kygmssh and dist/kygmssh-linux-arm64"
echo "SHA-256:"
if command -v sha256sum >/dev/null 2>&1; then
    sha256sum dist/kygmssh dist/kygmssh-linux-arm64
else
    shasum -a 256 dist/kygmssh dist/kygmssh-linux-arm64
fi
