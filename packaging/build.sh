#!/bin/sh
# Checks and builds Libre Mail Tray into dist/. Runs vet and the tests first.
set -eu
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=local
go vet ./...
go test ./...
mkdir -p dist
go build -trimpath -ldflags "-s -w" -o dist/libre-mail-tray .
echo "Built dist/libre-mail-tray ($(./dist/libre-mail-tray --version))"
