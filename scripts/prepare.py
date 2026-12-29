#!/usr/bin/env python3
"""Build a closed, reviewable argument catalogue from the pinned 2.0.0 BAT files.
No cmd.exe, evaluation of shell syntax, or runtime downloads.
"""
import json
import re
import shlex
import sys
import subprocess
from pathlib import Path

ROOT = Path(sys.argv[3]).resolve() if len(sys.argv)>3 else Path(__file__).resolve().parents[1]
for target in ("internal/core","packaging/web"):
    (ROOT/target).mkdir(parents=True,exist_ok=True)
OUT = ROOT / "internal/packet/data"
WIN, ZAP = map(Path, sys.argv[1:3])
for repo, revision in [(WIN, "7c8937de28e0cf6534e565f2ee3820450018e7f0"),
                       (ZAP, "7ed891086e276c9b749825d4d4b4d4e23180a593")]:
    rev = subprocess.check_output(["git", "-C", repo, "rev-parse", "HEAD"], text=True).strip()
    if rev != revision or subprocess.check_output(["git","-C",repo,"status","--porcelain"]):
        raise SystemExit("unexpected or modified checkout: " + str(repo))
for directory in ("bin", "lua", "lists"):
    (OUT/directory).mkdir(parents=True, exist_ok=True)

def copy(path, target):
    data = path.read_bytes()
    if path.suffix != ".bin":
        data = data.replace(b"\r\n", b"\n")
    (OUT/target).write_bytes(data)

for path in WIN.glob("bin/*.bin"):
    copy(path, "bin/" + path.name)
for name in ("blobs.lua", "quic-upgrade.lua"):
    copy(WIN/"lua"/name, "lua/" + name)
for name in ("zapret-antidpi.lua", "zapret-lib.lua"):
    copy(ZAP/"lua"/name, "lua/" + name)
for name in ("list-general", "list-google", "list-exclude", "ipset-exclude"):
    copy(WIN/"lists"/(name+".txt"), "lists/"+name+".txt")
copy(WIN/"lists/ipset-all.txt.backup", "lists/ipset-all.txt")

def convert(path):
    body = path.read_text(encoding="utf-8-sig").split('winws2.exe"',1)[1]
    command = re.sub(r"\^\s*\n", " ", body).split("\n",1)[0]
    for key, value in {"GameFilterTCP":"12", "GameFilterUDP":"12", "GameFilter":"12",
                       "YoutubeWSOptions":"", "YoutubeWSProfile":"",
                       "LISTS":"{lists}/", "BIN":"{root}/bin/", "LUA":"{root}/lua/"}.items():
        command = command.replace("%" + key + "%", value)
    if "%" in command:
        raise ValueError("unresolved variable " + path.name)
    head, groups = [], []
    tcp, udp = "80,443,2053,2083,2087,2096,8443,12", "443,19294-19344,50000-50100,12"
    for token in shlex.split(command):
        if token in ["--wf-tcp-out="+tcp, "--wf-udp-out="+udp]:
            continue
        if not token.startswith("--") or token.startswith("--wf-"):
            raise ValueError(token)
        if token.startswith(("--name=", "--template=")):
            groups.append([])
        if token != "--new":
            (groups[-1] if groups else head).append(token)
    result = {"head": head, "groups": []}
    for group in groups:
        if group[0].startswith("--name=GameFilter") and (
                "--filter-tcp=12" in group or "--filter-udp=12" in group):
            continue
        if group[0] == "--name=Domain Quic" and "--hostlist={lists}/list-google.txt" not in group:
            group.insert(group.index("--hostlist={lists}/list-general.txt")+1,
                         "--hostlist={lists}/list-google.txt")
        if group[0] in ("--name=Youtube","--name=Googlevideo","--name=Discord Media"):
            group.insert(1, "--hostlist-exclude={lists}/list-exclude-user.txt")
        result["groups"].append(group)
    return result

profiles = {}
for path in sorted(WIN.glob("general*.bat")):
    ident = re.sub(r"[^a-z0-9]+", "-", path.stem.lower()).strip("-")
    if ident in profiles:
        raise ValueError("duplicate " + ident)
    profiles[ident] = convert(path)
if len(profiles) != 24:
    raise ValueError("expected 24 profiles")
(ROOT/"internal/core/profiles.json").write_text(json.dumps(profiles,indent=2,sort_keys=True)+"\n")
print("Prepared",len(profiles),"strategies from Flowseal 2.0.0")

# Preserve '^' for exact-only rules and strip comments in the display catalogue.
sites = set()
for filename in ("list-general.txt", "list-google.txt"):
    for row in (OUT/"lists"/filename).read_text().splitlines():
        hostname = row.split("#",1)[0].strip().lower()
        if hostname:
            sites.add(hostname)
display = sorted(sites, key=lambda x: x.lstrip("^"))
(ROOT/"packaging/web/sites.js").write_text(
    "'use strict';\nconst builtIn=" + json.dumps(display,indent=2) + ";\n")
print("Prepared",len(display),"built-in domains")
