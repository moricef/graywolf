#!/bin/sh
# Downloads the 406 MHz decoder shipped with every package and arranges it
# for GoReleaser under dec406-bin/<os>_<arch>/ (same names as rust-bin/).
# The version and checksums are pinned: update them together.
set -eu
version=v10.5
base=https://github.com/moricef/dec406/releases/download/$version
cd "$(dirname "$0")/.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
rm -rf dec406-bin

get() { # archive sha256
    curl -fsSL --retry 5 -o "$tmp/$1" "$base/$1"
    echo "$2  $tmp/$1" | sha256sum -c --quiet -
}
linux() { # archive-arch sha256 target
    name=dec406-$version-linux-$1
    get "$name.tar.gz" "$2"
    tar xzf "$tmp/$name.tar.gz" -C "$tmp"
    mkdir -p "dec406-bin/$3"
    install -m755 "$tmp/$name/dec406_scan" "dec406-bin/$3/dec406_scan"
    install -m644 "$tmp/$name/LICENSE" "dec406-bin/$3/LICENSE-dec406.txt"
}
linux x86_64 eee558271523dec94ad30e1829320c59d49a184f8b770966d9a67721c3e789c4 linux_amd64
linux arm64 398e663fdf72a7c592705b4e7b0dd2f3a205f800fbfcc8e2c8b390715d7b2e13 linux_arm64
linux armv7 82b801578dabb198cc04a55670876ee71f5c497a33f94f1a3f099568a2a77b00 linux_armv7

name=dec406-$version-windows-x86_64
get "$name.zip" 322d2dc9f8ce56c7f2eeb35b550121d276756c223c95167f5a760d430475ae66
mkdir -p dec406-bin/windows_amd64
unzip -qj "$tmp/$name.zip" '*/dec406_scan.exe' '*.dll' '*/LICENSE-libusb.txt' -d dec406-bin/windows_amd64
unzip -qp "$tmp/$name.zip" '*/LICENSE' > dec406-bin/windows_amd64/LICENSE-dec406.txt

# dec406 has no build for these: say so instead of shipping nothing.
for target in linux_arm windows_386 darwin_amd64 darwin_arm64; do
    mkdir -p "dec406-bin/$target"
    echo "The 406 MHz decoder (dec406_scan) does not exist for this architecture." > "dec406-bin/$target/README-dec406.txt"
done
