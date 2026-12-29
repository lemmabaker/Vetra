#!/usr/bin/env python3
"""Build a self-contained macOS port from source on a 64-bit Linux host.
No external SDK image, privileged compiler, or system prefix is required.
Uses Zig's open Darwin headers and nine pinned public XNU headers.
"""
import argparse
import os
from pathlib import Path
import platform
import shutil
import subprocess as sp
import tempfile
import urllib.request

from build import ROOT, OUT, digest, fat

XNU = "f6217f891ac0bb64f3d375211650a4c1ff8ca1ea"
ZAPRET = "7ed891086e276c9b749825d4d4b4d4e23180a593"
LUAJIT = "b82d612fe6d4d9901e63cb9fb9d7ddd201b03180"
CROSS = ROOT / "packaging/cross"
PORT = ROOT / "packaging/port"

def run(*cmd,cwd=None,**kw):
    sp.run([str(x) for x in cmd],cwd=cwd,check=True,**kw)

def output(*cmd):
    return sp.check_output([str(x) for x in cmd],text=True).strip()

def checked(path,sha):
    if (output("git","-C",path,"rev-parse","HEAD")!=sha or
            output("git","-C",path,"status","--porcelain")):
        raise SystemExit("use a clean pinned checkout: "+str(path))

def headers(folder):
    for line in (CROSS/"xnu.sha256").read_text().splitlines():
        expected,name = line.split()
        path=folder/name
        if not path.is_file():
            path.parent.mkdir(parents=True,exist_ok=True)
            url="https://raw.githubusercontent.com/apple-oss-distributions/xnu/"+XNU+"/bsd/"+name
            with urllib.request.urlopen(url,timeout=35) as response:
                path.write_bytes(response.read(1024*1024))
        if digest(path)!=expected:
            raise SystemExit("unexpected XNU header "+name)

def compile_engine(work,z2,lj,include,zig,ld):
    source = work / "nfq2"
    shutil.copytree(z2/"nfq2",source)
    with (PORT/"zapret2-macos.patch").open("rb") as patch:
        run("patch","-p1","-f",stdin=patch,cwd=work)
    for path in (PORT/"src").iterdir():
        if path.suffix in (".inc",".c",".h"):shutil.copyfile(path,source/path.name)
    files = sorted(source.glob("*.c")) + sorted(source.glob("crypto/*.c"))
    if len(files)!=len(set(f.stem for f in files)):
        raise SystemExit("duplicate object filename")
    parts=[]
    lib=Path(zig).resolve().parent/"lib"
    if not (lib/"libc/darwin/libSystem.tbd").is_file():
        lib=Path(os.environ["ZIG_LIB_DIR"])
    env=dict(os.environ,SOURCE_DATE_EPOCH="1797168838",MACOSX_DEPLOYMENT_TARGET="14.0",LC_ALL="C")
    for arch,cpu in (("x86_64","x86_64"),("aarch64","arm64")):
        target=arch+"-macos.14.0"
        print("Building LuaJIT and nfqws2 for",cpu,flush=True)
        lua=work/("lj-"+arch)
        shutil.copytree(lj,lua)
        build=lua/"src"
        run("make","-C",build,"-j2","BUILDMODE=static","HOST_CC="+os.environ.get("CC","cc"),
            "TARGET_SYS=Darwin","CC="+zig+" cc -target "+target+" -Wno-unused-command-line-argument",
            "TARGET_AR="+zig+" ar rcus","libluajit.a",env=env)
        obj=work/("obj-"+arch)
        obj.mkdir()
        run(zig,"cc","-target",target,"-std=gnu99","-Os","-ffunction-sections","-fdata-sections",
            "-Wno-address-of-packed-member","-Wno-unused-command-line-argument",
            "-include",source/"macos_compat.h","-DLUAJIT","-DZ2_HAS_NO_SANDBOX","-I"+str(build),
            "-idirafter",include,"-Wno-date-time","-fstack-protector-strong","-fno-strict-aliasing",
            "-ffile-prefix-map="+str(source)+"=nfq2","-c",*files,env=env,cwd=obj)
        exe=work/("nfqws2-"+arch)
        run(ld,"-arch",cpu,"-platform_version","macos","14.0","14.0","-dead_strip","-x","-S",
            "-no_adhoc_codesign","-o",exe,*sorted(obj.glob("*.o")),build/"libluajit.a",
            "-L"+str(CROSS),"-L"+str(lib/"libc/darwin"),"-lz","-lSystem",env=env)
        if str(work).encode() in exe.read_bytes():
            raise SystemExit("local build path found in output")
        parts.append(exe)
    dest=OUT/"engine/nfqws2"
    dest.parent.mkdir(exist_ok=True)
    fat(parts,dest)
    print("Source-built universal nfqws2 SHA256",digest(dest))

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--zapret",type=Path,default=ROOT/"third_party/zapret2")
    parser.add_argument("--luajit",type=Path,default=ROOT/"third_party/luajit")
    parser.add_argument("--headers",type=Path,default=ROOT/"deps/xnu-headers")
    a=parser.parse_args()
    if platform.system()!="Linux":raise SystemExit("On a Mac use scripts/sources.sh")
    zig=shutil.which("zig")
    ld=shutil.which("ld64.lld-18") or shutil.which("ld64.lld")
    if not zig or output(zig,"version")!="0.15.2" or not ld:
        raise SystemExit("Zig 0.15.2 and LLVM ld64.lld 18 are required")
    if a.zapret != ROOT/"third_party/zapret2":
        checked(a.zapret,ZAPRET)
    if a.luajit != ROOT/"third_party/luajit":
        checked(a.luajit,LUAJIT)
    headers(a.headers)
    OUT.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="cross-",dir=OUT) as work:
        compile_engine(Path(work),a.zapret.resolve(),a.luajit.resolve(),a.headers.resolve(),zig,ld)

if __name__=="__main__":
    main()
