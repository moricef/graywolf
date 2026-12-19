#!/bin/sh
# Builds, on Linux, a ready-to-run Windows folder with the 406 MHz decoder:
#   packaging/windows-406-zip.sh DEC406_ZIP GRAYWOLF_MODEM_EXE [OUTPUT_DIR]
# DEC406_ZIP: dec406's packaging/windows/build.sh archive. Needs go, npm, zip.
# No installer: an unsigned NSIS one was blocked by Microsoft Defender
# (Bearfoos.A!ml) although it finds nothing in any of the files.
set -eu
zip=$(realpath "$1"); modem=$(realpath "$2"); out=$(realpath "${3:-.}")
cd "$(dirname "$0")/.."
version=$(cat VERSION)-dec406
name=graywolf-406_${version}_windows_x86_64
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
d=$tmp/graywolf-406; mkdir "$d"
(cd web && npm run build >/dev/null 2>&1)
GOOS=windows GOARCH=amd64 go build \
    -ldflags="-X main.Version=$version -X main.GitCommit=$(git rev-parse HEAD)" \
    -o "$d/graywolf.exe" ./cmd/graywolf
cp "$modem" "$d/graywolf-modem.exe"
unzip -qj "$zip" '*/dec406_scan.exe' '*.dll' '*/LICENSE-libusb.txt' -d "$d"
unzip -qp "$zip" '*/LICENSE' > "$d/LICENSE-dec406.txt"
cp LICENSE "$d/LICENSE-graywolf.txt"
sed 's/$/\r/' packaging/windows-406/Graywolf-406.bat > "$d/Graywolf-406.bat"
sed 's/$/\r/' packaging/windows-406/LISEZMOI.txt > "$d/LISEZMOI.txt"
(cd "$tmp" && rm -f "$out/$name.zip" && zip -qr "$out/$name.zip" graywolf-406)
ls -l "$out/$name.zip"
