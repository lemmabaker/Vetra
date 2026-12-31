#!/bin/sh
# Unit tests with fake BPF descriptors and synthetic data. No admin access.
set -eu
cd "$(dirname "$0")/.."
[ "$(uname -s)" = Darwin ] || { echo "Run on macOS" >&2; exit 64; }
work=$(mktemp -d "${TMPDIR:-/tmp}/vetra-native.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
# Use the same patched source as build-engine.sh, leaving upstream intact.
cp -R third_party/zapret2/nfq2 "$work/nfq2"
(cd "$work" && patch -s -p1 -f) < packaging/port/zapret2-macos.patch
check_native() {
    name=$1
    shift
    /usr/bin/xcrun clang -std=gnu99 -g -O1 -fno-omit-frame-pointer \
        -fno-strict-aliasing -fsanitize=address,undefined -fno-sanitize-recover=all \
        -Werror=address-of-packed-member -I"$work/nfq2" -include packaging/port/src/macos_compat.h \
        "$@" "$work/nfq2/checksum.c" -o "$work/$name"
    "$work/$name"
}
check_native check packaging/port/tests/macsend_test.c packaging/port/src/mac_media.c
check_native media packaging/port/tests/media_test.c
