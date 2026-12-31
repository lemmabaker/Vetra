#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
get_pinned_source() {
    if [ ! -d "$1/.git" ]; then
        mkdir -p "$1"
        git -C "$1" init -q
        git -C "$1" fetch -q --depth=1 "https://github.com/$2.git" "$3"
        git -C "$1" checkout -q --detach FETCH_HEAD
    fi
    [ "$(git -C "$1" rev-parse HEAD)" = "$3" ] && [ -z "$(git -C "$1" status --porcelain)" ] || exit 1
}
get_pinned_source upstream/zapret2 bol-van/zapret2 7ed891086e276c9b749825d4d4b4d4e23180a593
get_pinned_source upstream/flowseal Flowseal/zapret-discord-youtube 7c8937de28e0cf6534e565f2ee3820450018e7f0
get_pinned_source upstream/luajit LuaJIT/LuaJIT b82d612fe6d4d9901e63cb9fb9d7ddd201b03180
get_pinned_source upstream/tg-ws-proxy Flowseal/tg-ws-proxy 22e3bb111c68856f873bd1514be59afadc07e605
exec python3 -B scripts/compare-sources.py upstream
