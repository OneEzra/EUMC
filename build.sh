#!/bin/sh
# Builds the Windows app (one .exe, nothing to install) into dist/.
# Usage: ./build.sh
set -e
cd "$(dirname "$0")"
VERSION=$(sed -n 's/^const version = "\(.*\)"/\1/p' main.go)
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "dist/VideoSecurityLookup.exe" .
echo "Built dist/VideoSecurityLookup.exe (version $VERSION)"
