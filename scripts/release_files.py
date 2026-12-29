"""Fail-closed file inventory shared by builders and source-release checks."""
import hashlib
from pathlib import Path, PurePosixPath
import re
import stat

ROOT=Path(__file__).resolve().parents[1]
PINS="packaging/components.sha256"
PUBLIC="packaging/public-files.txt"
EXCLUDED_DIRS={".git","build","dist","deps","upstream",".playwright-cli"}
# Do not auto-discover the release list. Only third-party file digests have
# an explicit refresh command. The first-party list is reviewed by hand.
TREES=("third_party/","vendor/","licenses/","internal/packet/data/")
FIXED={"go.mod","go.sum","internal/core/profiles.json","packaging/web/sites.js",
       "packaging/web/Onest-Variable.ttf"}
FORBIDDEN={".pem",".key",".pfx",".p12",".crt",".mobileprovision",".env",
           ".log",".zip",".tar",".gz",".exe",".dll",".o",".a",".pyc",".db",
           ".sqlite",".sqlite3",".pcap",".pcapng",".har",".dmg",".dylib",
           ".p8",".jks",".keystore",".ovpn",".ips",".crash",".heapsnapshot"}
RESERVED={".env","id_rsa","id_ed25519","settings.json","interface.json","credentials",
          "credentials.json","secrets.json","config.local","known_hosts","authorized_keys",
          ".ssh","id_dsa","id_ecdsa","id_ed25519_sk","id_ecdsa_sk","id_rsa.pub"}

def path_ok(name):
    parts=PurePosixPath(name).parts
    return (re.fullmatch(r"[a-zA-Z0-9._+@/-]+",name) is not None
            and not name.startswith("/") and bool(parts) and ".." not in parts
            and PurePosixPath(name).as_posix()==name
            and PurePosixPath(name).suffix.lower() not in FORBIDDEN
            and all(part.lower() not in RESERVED and part.lower()!=".git" and
                    not part.lower().startswith(".env.") and not part.endswith(".")
                    for part in parts))

def component(name):
    return name in FIXED or (name.startswith(TREES)
           and name!="internal/packet/data/lua/vetra-direct.lua")

def check_entry(root,name):
    if not path_ok(name):
        raise ValueError("Invalid source path")
    path=root
    for part in PurePosixPath(name).parts:
        path=path/part
        if path.is_symlink():raise ValueError("Symlink in release tree")
    if not path.is_file() or path.stat().st_nlink!=1:
        raise ValueError("Missing or linked source file: "+name)
    return path

def file_mode(name):
    if (name.startswith("scripts/") and name.endswith((".sh",".cjs",".py"))
            and name!="scripts/release_files.py"):
        return 0o755
    return 0o644

def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()

def walk(root=ROOT):
    def descend(base):
        for path in base.iterdir():
            if base==root and path.name in EXCLUDED_DIRS:continue
            if path.is_symlink():raise ValueError("Symlink in source tree")
            if path.is_dir():
                if path.name!="__pycache__":yield from descend(path)
                continue
            if path.name==".DS_Store" or base==root and path.name=="SOURCE-SHA256.txt":continue
            if not stat.S_ISREG(path.lstat().st_mode):raise ValueError("Special file in source tree")
            yield path.relative_to(root).as_posix()
    return sorted(descend(root))

def read_pins(root=ROOT):
    table={}
    for line in check_entry(root,PINS).read_text().splitlines():
        expected,name=line.split("  ",1)
        if not re.fullmatch("[0-9a-f]{64}",expected) or not path_ok(name) or name in table or not component(name):
            raise ValueError("Invalid dependency manifest")
        table[name]=expected
    if not FIXED.issubset(table) or any(not any(n.startswith(s) for n in table) for s in TREES):
        raise ValueError("Incomplete dependency manifest")
    return table

def verify_components(root=ROOT):
    pinned=read_pins(root)
    actual={x for x in walk(root) if component(x)}
    if actual!=set(pinned):raise ValueError("Unexpected or missing dependency files")
    for name,want in pinned.items():
        if digest(check_entry(root,name))!=want:
            raise ValueError("Dependency integrity check failed for "+name)
    return pinned

def inventory(root=ROOT):
    files=check_entry(root,PUBLIC).read_text().splitlines()
    if files!=sorted(set(files)) or PUBLIC not in files or PINS not in files or any(component(n) or not path_ok(n) for n in files):
        raise ValueError("Invalid public file list")
    names=sorted(files+list(verify_components(root)))
    if len(set(n.casefold() for n in names))!=len(names):
        raise ValueError("Ambiguous path on a case-insensitive volume")
    actual=set(walk(root))
    if actual!=set(names):
        raise ValueError("Source inventory differs from the reviewed list. Missing %d, unreviewed %d" %
                         (len(set(names)-actual),len(actual-set(names))))
    return {name:check_entry(root,name) for name in names}

def refresh():
    # A maintainer action, never called during a release.
    paths=[k for k in walk() if component(k)]
    data="".join(digest(check_entry(ROOT,k))+"  "+k+"\n" for k in paths)
    target=ROOT/PINS
    if target.is_symlink() or target.exists() and target.stat().st_nlink!=1:
        raise ValueError("Unexpected lock file")
    target.write_text(data)
    print("Review the updated manifest for",len(paths),"dependency files")

if __name__=="__main__":
    import argparse
    parser=argparse.ArgumentParser()
    parser.add_argument("--refresh-components",action="store_true")
    args=parser.parse_args()
    if args.refresh_components:refresh()
    else:print("OK",len(inventory()),"public source files")
