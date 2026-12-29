#!/bin/sh
# Non-administrator smoke tests. Run in a logged-in GUI session.
set -eu
[ "$(uname -s)" = Darwin ] || { echo "Run on macOS" >&2; exit 64; }
[ "$(id -u)" -ne 0 ] || { echo "Run as your normal account" >&2; exit 64; }
app=$1
gui="$app/Contents/MacOS/Vetra"
helper="$app/Contents/Helpers/VetraService"
[ -x "$gui" ] && [ -x "$helper" ] || exit 66
/usr/bin/sw_vers -productVersion
/usr/bin/uname -m
/usr/bin/file "$gui" "$helper"
/usr/bin/codesign --verify --strict --deep --all-architectures --verbose=2 "$app"
/usr/bin/codesign --verify --strict --all-architectures --verbose=2 "$helper"
"$gui" --status
"$gui" --ui-check
"$gui" --doctor
