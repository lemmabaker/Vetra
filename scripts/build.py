#!/usr/bin/env python3
"""Universal 2 app builder. Use Python 3.9+ and Go 1.27.5 for releases.
On macOS this uses codesign and lipo. Elsewhere provide RCODESIGN.
Always compile the native engine from source before embedding it.
"""
import hashlib
import json
import os
from pathlib import Path
import platform
import plistlib
import re
import shutil
import stat
import struct
import sys
import subprocess as sp
import tempfile
import zipfile

from release_files import inventory

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "build"
APP = OUT / "Vetra.app"
CONTENTS = APP / "Contents"
SERVICE = CONTENTS / "Helpers/VetraService"
GUI = CONTENTS / "MacOS/Vetra"
MAC = platform.system() == "Darwin"
RC = os.environ.get("RCODESIGN") or shutil.which("rcodesign")
ID = "org.vetra.community"
ARCHES = ("amd64", "arm64")
STUB = ROOT / "internal/packet/engine.stub"
ENGINE = OUT / "engine/nfqws2"

def run(*argv, **kw):
    sp.run([str(x) for x in argv], cwd=ROOT, check=True, **kw)

def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()

def fat(parts, dest):
    if MAC:
        run("/usr/bin/lipo","-create",*parts,"-output",dest)
    else:
        # Universal headers use big endian. Darwin slices use little endian.
        buf = bytearray(struct.pack(">II",0xcafebabe,len(parts)) + bytes(20*len(parts)))
        for i, file in enumerate(parts):
            data = file.read_bytes()
            magic, cpu, subtype = struct.unpack_from("<III",data)
            assert magic == 0xfeedfacf and cpu == (0x1000007,0x100000c)[i]
            buf.extend(bytes(-len(buf) % 16384))
            struct.pack_into(">IIIII",buf,8+i*20,cpu,subtype,len(buf),len(data),14)
            buf.extend(data)
        dest.write_bytes(buf)
    dest.chmod(0o755)

def sign(path, identity):
    if MAC:
        run("/usr/bin/codesign","--force","--sign","-","--timestamp=none","--identifier",identity,path)
        run("/usr/bin/codesign","--verify","--strict","--all-architectures",path)
    elif path == APP:
        run(RC,"sign","--binary-identifier","Contents/Helpers/VetraService:"+ID+".service",path)
    else:
        run(RC,"sign","--binary-identifier",identity,path)

def compile_go(work, pkg, output, helper_hash="", engine=None, kick_lib=None, kick_service=False):
    ldflags = "-s -w -buildid="
    if kick_service:
        if pkg != "vetra-service" or not MAC:
            raise SystemExit("Kick listener requires the macOS session service")
        ldflags += " -X main.kickLab=1"
    if helper_hash:
        ldflags += " -X main.helperHash=" + helper_hash
    flags = ["-mod=vendor","-trimpath","-buildvcs=false","-ldflags",ldflags]
    if engine:
        overlay = work / "overlay.json"
        overlay.write_text(json.dumps({"Replace":{str(STUB):str(engine)}}))
        flags += ["-overlay",str(overlay)]
    parts = []
    for arch in ARCHES:
        path = work / (pkg+"-"+arch)
        print("Building",pkg,arch, flush=True)
        env=dict(os.environ,GOOS="darwin",GOARCH=arch,CGO_ENABLED="0")
        tags=[]
        if kick_lib is not None:
            if not MAC or pkg!="vetra":
                raise SystemExit("Kick can only be linked into the unprivileged GUI")
            from kick_lab import go_env
            env.update(go_env(arch,kick_lib[arch]))
            tags=["-tags","vetra_kick,netgo,osusergo"]
        run("go","build",*flags,*tags,"-o",path,"./cmd/"+pkg,env=env)
        if engine and engine.read_bytes() not in path.read_bytes():
            raise SystemExit("toolchain did not embed the signed engine")
        if helper_hash and helper_hash.encode() not in path.read_bytes():
            raise SystemExit("helper digest missing from "+arch)
        parts.append(path)
    fat(parts,output)

def bundle_files(files):
    if APP.exists():
        if APP.is_symlink() or not (APP/"Contents/Info.plist").is_file():
            raise SystemExit("unexpected build directory")
        shutil.rmtree(APP)
    for folder in (SERVICE.parent,GUI.parent,CONTENTS/"Resources"):
        folder.mkdir(parents=True,mode=0o755,exist_ok=True)
    for name in ("Info.plist","Vetra.icns"):
        target = (CONTENTS if name=="Info.plist" else CONTENTS/"Resources") / name
        shutil.copyfile(ROOT/"packaging"/name,target)
    for src, name in [(ROOT/"packaging/web","web"),(ROOT/"licenses","Licenses")]:
        folder = CONTENTS/"Resources"/name
        folder.mkdir()
        for file in sorted(src.iterdir()):
            if file.relative_to(ROOT).as_posix() in files and file.suffix in (".html",".css",".js",".ttf",".txt") and not file.is_symlink():
                shutil.copyfile(file,folder/file.name)
    shutil.copyfile(ROOT/"LICENSE",CONTENTS/"Resources/Licenses/Vetra.txt")
    for file in APP.rglob("*"):
        file.chmod(0o755 if file.is_dir() else 0o644)

def zip_application(archive):
    if archive.is_symlink() or archive.exists() and archive.stat().st_nlink!=1:
        raise SystemExit("Unsafe output archive")
    with zipfile.ZipFile(archive,"w",compression=zipfile.ZIP_DEFLATED,compresslevel=9) as z:
        for path in sorted(APP.rglob("*")):
            if path.is_file():
                if path.is_symlink():
                    raise SystemExit("unexpected symlink "+str(path))
                name = str(path.relative_to(OUT))
                item = zipfile.ZipInfo(name,(2026,12,1,0,0,0))
                item.create_system=3
                mode = 0o755 if path in (GUI,SERVICE) else 0o644
                item.external_attr = (stat.S_IFREG | mode)<<16
                item.compress_type = zipfile.ZIP_DEFLATED
                z.writestr(item,path.read_bytes(),compresslevel=9)
    with zipfile.ZipFile(archive) as z:
        assert z.testzip() is None
        for item in z.infolist():
            file = OUT / item.filename
            assert z.read(item)==file.read_bytes()
            assert bool((item.external_attr>>16)&0o111) == (file in (GUI,SERVICE))

def main():
    lab = sys.argv[1:]==["--kick-lab"]
    if sys.argv[1:] and not lab:
        raise SystemExit("Usage: scripts/build.py [--kick-lab]")
    if lab and not MAC:
        raise SystemExit("The local Kick experiment requires macOS")
    if os.sys.flags.optimize:
        raise SystemExit("Python optimization disables release assertions")
    if not MAC and not RC:
        raise SystemExit("Set RCODESIGN to a verified installation of apple-codesign")
    files=inventory()
    print("Verified",len(files),"public source files",flush=True)
    info = plistlib.loads((ROOT/"packaging/Info.plist").read_bytes())
    version = info["CFBundleShortVersionString"]
    if info["CFBundleIdentifier"]!=ID or not re.search(r'Version\s*=\s*"'+re.escape(version)+'"',(ROOT/"internal/core/model.go").read_text()):
        raise SystemExit("bundle version mismatch")
    OUT.mkdir(exist_ok=True)
    if OUT.is_symlink():
        raise SystemExit("build/ must be a regular directory")
    if MAC:
        run("/bin/sh","scripts/build-engine.sh")
    else:
        run(os.sys.executable,"scripts/cross-engine.py")
    if ENGINE.is_symlink() or not ENGINE.is_file():
        raise SystemExit("Native engine was not built")
    print("Source-built engine SHA256",digest(ENGINE),flush=True)
    bundle_files(files)
    archive = OUT / ("Vetra-"+version+"-macOS-universal.zip")
    with tempfile.TemporaryDirectory(dir=OUT,prefix="stage-") as tmp:
        work = Path(tmp)
        engine = work / "nfqws2"
        shutil.copyfile(ENGINE,engine)
        engine.chmod(0o755)
        sign(engine,ID+".nfqws2")
        print("Signed engine SHA256",digest(engine),flush=True)
        compile_go(work,"vetra-service",SERVICE,engine=engine,kick_service=lab)
        sign(SERVICE,ID+".service")
        libraries=None
        if lab:
            from kick_lab import compile_library
            libraries=compile_library(work)
        for attempt in range(3):
            service_hash = digest(SERVICE)
            compile_go(work,"vetra",GUI,helper_hash=service_hash,kick_lib=libraries)
            sign(APP,ID)
            if digest(SERVICE)==service_hash:
                break
        else:
            raise SystemExit("signer continuously changes the nested helper")
        if MAC:
            run("/usr/bin/codesign","--verify","--strict","--deep","--all-architectures",APP)
        print("Signed helper SHA256",service_hash,flush=True)
        run(os.sys.executable,"scripts/verify-bundle.py",APP,engine)
        if lab:
            print("Local experiment only. No update archive was produced.",flush=True)
            return
        staged = work / archive.name
        zip_application(staged)
        run(os.sys.executable,"scripts/verify-bundle.py",staged,engine)
        if archive.is_symlink() or archive.exists() and archive.stat().st_nlink!=1:
            raise SystemExit("Unsafe output archive")
        staged.replace(archive)
        print("Archive",archive.name,digest(archive),flush=True)

if __name__=="__main__":
    main()
