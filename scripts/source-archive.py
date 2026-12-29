#!/usr/bin/env python3
"""Build a deterministic source archive solely from the reviewed inventory."""
import hashlib
from pathlib import Path
import plistlib
import stat
import tempfile
import zipfile

from privacy import archive_entries,review
from release_files import ROOT,file_mode,inventory

OUT=ROOT/"build"
DATE=(2026,12,1,0,0,0)

def add(archive,name,data,mode):
    item=zipfile.ZipInfo("Vetra/"+name,DATE)
    item.create_system=3
    item.external_attr=(stat.S_IFREG | mode)<<16
    item.compress_type=zipfile.ZIP_DEFLATED
    archive.writestr(item,data,compresslevel=9)

def main():
    files=inventory()
    version=plistlib.loads(files["packaging/Info.plist"].read_bytes())["CFBundleShortVersionString"]
    if not all(v.isdigit() for v in version.split(".")):raise ValueError("Bad version")
    if OUT.is_symlink():raise ValueError("Unexpected build link")
    OUT.mkdir(exist_ok=True)
    target=OUT/("Vetra-"+version+"-source.zip")
    with tempfile.TemporaryDirectory(dir=OUT) as work:
        candidate=Path(work)/target.name
        sums=[]
        with zipfile.ZipFile(candidate,"w") as archive:
            for name,src in files.items():
                data=src.read_bytes()
                review(name,data)
                sums.append(hashlib.sha256(data).hexdigest()+"  "+name+"\n")
                add(archive,name,data,file_mode(name))
            manifest="".join(sums).encode()
            add(archive,"SOURCE-SHA256.txt",manifest,0o644)
        count=0
        for path,body in archive_entries(candidate):
            name=path.removeprefix("Vetra/")
            original=manifest if name=="SOURCE-SHA256.txt" else files[name].read_bytes()
            if path!="Vetra/"+name or body!=original:raise ValueError("Archive content changed")
            count+=1
        if count!=len(files)+1:raise ValueError("Incomplete source archive")
        candidate.replace(target)
    print(target.name,len(files),"files plus SHA-256 manifest",hashlib.sha256(target.read_bytes()).hexdigest())

if __name__=="__main__":
    main()
