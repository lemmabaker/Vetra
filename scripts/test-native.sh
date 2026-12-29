#!/bin/sh
# Unit tests with fake BPF descriptors and synthetic data. No admin access.
set -eu
cd "$(dirname "$0")/.."
[ "$(uname -s)" = Darwin ] || { echo "Run on macOS" >&2; exit 64; }
work=$(mktemp -d "${TMPDIR:-/tmp}/vetra-native.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
/usr/bin/xcrun clang -std=gnu99 -g -O1 -fno-omit-frame-pointer \
    -fno-strict-aliasing -fsanitize=address,undefined -fno-sanitize-recover=all \
    -Ithird_party/zapret2/nfq2 -include packaging/port/src/macos_compat.h \
    packaging/port/tests/macsend_test.c packaging/port/src/mac_media.c third_party/zapret2/nfq2/checksum.c \
    -o "$work/check"
"$work/check"
/usr/bin/xcrun clang -std=gnu99 -g -O1 -fno-omit-frame-pointer \
    -fno-strict-aliasing -fsanitize=address,undefined -fno-sanitize-recover=all \
    -Ithird_party/zapret2/nfq2 -include packaging/port/src/macos_compat.h \
    packaging/port/tests/media_test.c third_party/zapret2/nfq2/checksum.c \
    -o "$work/media"
"$work/media"
