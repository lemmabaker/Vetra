#!/bin/sh
# Builds the universal (arm64 + x86_64) macOS binary of zapret2 nfqws2.
# Usage: scripts/build-engine.sh [zapret2-source-dir] [luajit-source-dir]
# Output: build/engine/nfqws2
set -eu

ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
Z2=${1:-"$ROOT/third_party/zapret2"}
LJ=${2:-"$ROOT/third_party/luajit"}
OUT="$ROOT/build/engine"
WORK="$ROOT/build/work"
MINOS=14.0
export MACOSX_DEPLOYMENT_TARGET=$MINOS LC_ALL=C SOURCE_DATE_EPOCH=1797168838
[ ! -L "$ROOT/build" ] || { echo "Refusing a build symlink" >&2; exit 1; }
[ "$(id -u)" != 0 ] || { echo "Use a normal macOS user" >&2; exit 1; }
export SDKROOT="$(/usr/bin/xcrun --sdk macosx --show-sdk-path)"
SDK=$(/usr/bin/xcrun --sdk macosx --show-sdk-path)
CC=$(/usr/bin/xcrun -f clang)

rm -rf "$WORK" "$OUT"
mkdir -p "$WORK" "$OUT"

# 1. LuaJIT, static, one copy per CPU type
for ARCH in arm64 x86_64; do
    rm -rf "$WORK/luajit-$ARCH"
    cp -R "$LJ" "$WORK/luajit-$ARCH"
    make -C "$WORK/luajit-$ARCH/src" -j3 BUILDMODE=static libluajit.a \
        MACOSX_DEPLOYMENT_TARGET=$MINOS \
        HOST_CC="$CC" CC="$CC" TARGET_FLAGS="-arch $ARCH -isysroot $SDK" >"$WORK/luajit-$ARCH.log" 2>&1 \
        || { tail -20 "$WORK/luajit-$ARCH.log"; exit 1; }
done

# 2. zapret2 source + our macOS patch + macOS files
cp -R "$Z2/nfq2" "$WORK/nfq2"
(cd "$WORK" && patch -p1 -f < "$ROOT/packaging/port/zapret2-macos.patch")
cp "$ROOT"/packaging/port/src/* "$WORK/nfq2/"

# 3. compile nfqws2 for each CPU type, then glue into one universal file
FEATURES=
grep -q 'no_sandbox' "$WORK/nfq2/params.h" && FEATURES="$FEATURES -DZ2_HAS_NO_SANDBOX"
for ARCH in arm64 x86_64; do
    "$CC" -std=gnu99 -Os -fstack-protector-strong -fno-strict-aliasing "-ffile-prefix-map=$WORK=native" -ffunction-sections -fdata-sections \
        -Wno-address-of-packed-member -Wno-unused-command-line-argument \
        -include "$WORK/nfq2/macos_compat.h" -DLUAJIT $FEATURES -I"$WORK/luajit-$ARCH/src" \
        -arch $ARCH -isysroot "$SDK" -mmacosx-version-min=$MINOS \
        -o "$WORK/nfqws2-$ARCH" "$WORK"/nfq2/*.c "$WORK"/nfq2/crypto/*.c \
        "$WORK/luajit-$ARCH/src/libluajit.a" -lz -lm -Wl,-dead_strip,-no_adhoc_codesign \
        2>"$WORK/cc-$ARCH.log" || { grep -E "error" "$WORK/cc-$ARCH.log" | head -20; exit 1; }
    strip -S -x "$WORK/nfqws2-$ARCH"
done
lipo -create -output "$OUT/nfqws2" "$WORK/nfqws2-arm64" "$WORK/nfqws2-x86_64"

case "$(/usr/bin/lipo -archs "$OUT/nfqws2")" in
    "arm64 x86_64"|"x86_64 arm64") ;;
    *) echo "Engine lacks a required architecture" >&2; exit 1 ;;
esac
file "$OUT/nfqws2"
