#!/bin/sh
# Builds the Windows app (one .exe, nothing to install) and the release zip into dist/.
# Usage: ./build.sh
#
# Releasing a new version:
#   1. Change `var version` in main.go (e.g. "0.3.0") and commit.
#   2. ./build.sh
#   3. On GitHub, create a release with the tag v<version> (e.g. v0.3.0) and attach
#      dist/VideoSecurityLookup-v<version>-windows.zip. The app's update check looks for
#      exactly that file name, and checks the zip against the SHA-256 GitHub shows for it.
set -e
cd "$(dirname "$0")"
VERSION=$(sed -n 's/^var version = "\(.*\)".*/\1/p' main.go)
[ -n "$VERSION" ] || { echo "Couldn't read the version from main.go"; exit 1; }
mkdir -p dist
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "dist/VideoSecurityLookup.exe" .
ZIP="dist/VideoSecurityLookup-v$VERSION-windows.zip"
rm -f "$ZIP"
(cd dist && zip -q -X "$(basename "$ZIP")" VideoSecurityLookup.exe)
echo "Built dist/VideoSecurityLookup.exe and $ZIP (version $VERSION)"
shasum -a 256 "$ZIP"
