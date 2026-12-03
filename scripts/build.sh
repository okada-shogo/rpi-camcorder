#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o camcorder ./app
echo "built ./camcorder"
