#!/usr/bin/env python3
"""Compare imported data and native source files with clean pinned checkouts."""
import argparse
from pathlib import Path
import subprocess as sp
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
PINS = {
    "zapret2": "7ed891086e276c9b749825d4d4b4d4e23180a593",
    "luajit": "b82d612fe6d4d9901e63cb9fb9d7ddd201b03180",
    "tg-ws-proxy": "22e3bb111c68856f873bd1514be59afadc07e605",
    "flowseal": "7c8937de28e0cf6534e565f2ee3820450018e7f0",
}

def compare(path, other):
    if (path.is_symlink() or other.is_symlink() or not other.is_file() or
            not path.is_file() or path.read_bytes() != other.read_bytes()):
        raise SystemExit("Source mismatch for "+str(path.relative_to(ROOT)))

def verify(directory):
    for name,pin in PINS.items():
        repo=directory/name
        def git(*args):
            return sp.check_output(["git","-C",repo,*args],text=True).strip()
        if git("rev-parse","HEAD")!=pin or git("status","--porcelain"):
            raise SystemExit("Need a clean pinned checkout of "+name)
        print(name,pin)
        if name in {"flowseal","tg-ws-proxy"}:
            continue
        tree=ROOT/"third_party"/name
        for path in tree.rglob("*"):
            if path.is_file() or path.is_symlink():
                rel=path.relative_to(tree)
                if name=="zapret2" and rel==Path("LICENSE"):
                    rel=Path("docs/LICENSE.txt")
                compare(path,repo/rel)
    for notice,original in [("zapret2","zapret2/docs/LICENSE.txt"),
                            ("Flowseal-Windows","flowseal/LICENSE.txt"),
                            ("Flowseal-TG-WS-Proxy","tg-ws-proxy/LICENSE"),
                            ("LuaJIT","luajit/COPYRIGHT")]:
        compare(ROOT/"licenses"/(notice+".txt"),directory/original)
    with tempfile.TemporaryDirectory() as work:
        work=Path(work)
        sp.run([sys.executable,ROOT/"scripts/prepare.py",directory/"flowseal",
                directory/"zapret2",work],check=True)
        generated={p.relative_to(work) for p in work.rglob("*") if p.is_file()}
        for name in generated:
            compare(ROOT/name,work/name)
        actual={p.relative_to(ROOT) for p in (ROOT/"internal/packet/data").rglob("*")
                if p.is_file() and p.name!="vetra-direct.lua"}
        if actual-generated:
            raise SystemExit("Unreviewed packet asset")
        print("OK pinned sources and",len(generated),"generated files")

if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("directory",type=Path,nargs="?",default=ROOT/"upstream")
    verify(parser.parse_args().directory.resolve())
