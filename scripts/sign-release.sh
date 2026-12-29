#!/bin/sh
# Sign the completed universal ZIP in the logged-in macOS GUI session.
# No private material, access token or publisher password goes through this script.
set -eu
[ "$(uname -s)" = Darwin ] && [ "$(id -u)" -ne 0 ] || exit 64
[ "$(stat -f %u /dev/console)" = "$(id -u)" ] || {
    echo 'Sign as the logged-in desktop user.' >&2
    exit 1
}
cd "$(dirname "$0")/.."
root=$(pwd -P)
[ ! -L build ] && [ -d build ] || exit 1
version=$(/usr/bin/plutil -extract CFBundleShortVersionString raw -o - packaging/Info.plist)
case "$version" in ''|*[!0-9.]*) exit 1 ;; esac
archive="build/Vetra-$version-macOS-universal.zip"
target="build/Vetra-$version-update.json"
[ -f "$archive" ] && [ ! -L "$archive" ] && [ ! -e "$target" ] && [ ! -L "$target" ] || {
    echo 'Expected a regular release ZIP and no pre-existing manifest.' >&2
    exit 1
}
python3 -B scripts/verify-bundle.py "$archive"
umask 077
work=$(mktemp -d "$root/build/release-sign.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
app="$work/ReleaseSigner.app"
info="$app/Contents/Info.plist"
mkdir -p "$app/Contents/MacOS"
/usr/bin/xcrun swiftc -swift-version 6 -module-cache-path "$work/modules" -O scripts/sign-update.swift -o "$app/Contents/MacOS/SignVetra"
/usr/bin/plutil -create xml1 "$info"
/usr/bin/plutil -insert CFBundleName -string 'Vetra Release Signer' "$info"
/usr/bin/plutil -insert CFBundleIdentifier -string org.vetra.community.release-signer "$info"
/usr/bin/plutil -insert CFBundleExecutable -string SignVetra "$info"
/usr/bin/plutil -insert CFBundlePackageType -string APPL "$info"
/usr/bin/plutil -insert LSUIElement -bool YES "$info"
/usr/bin/codesign --force -s - --timestamp=none "$app"
/usr/bin/codesign --verify --strict "$app"
: > "$work/manifest"
: > "$work/error"
/usr/bin/open -n -W -g -j --stdout "$work/manifest" --stderr "$work/error" "$app" --args sign "$root"
if [ ! -s "$work/manifest" ]; then
    cat "$work/error" >&2
    exit 1
fi
# Do not follow a symlink or replace a manifest created by a concurrent signer.
ln "$work/manifest" "$target"
rm "$work/manifest"
if ! go run -mod=vendor ./tools/verify-update; then
    rm -f "$target"
    exit 1
fi
echo "Verified $target"
