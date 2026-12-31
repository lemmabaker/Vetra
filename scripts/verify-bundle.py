#!/usr/bin/env python3
"""Check file integrity of a Vetra build with the Python standard library.
This cannot replace verification by Apple codesign or Gatekeeper on a real Mac.
"""
import hashlib
from pathlib import Path
import plistlib
import struct
import sys
import zipfile

from privacy import archive_entries

def check(ok,why):
    if not ok: raise ValueError(why)
def sha(buf):
    return hashlib.sha256(buf).digest()
def be(data,offset):
    return struct.unpack_from(">I",data,offset)[0]
def le(data,offset):
    return struct.unpack_from("<I",data,offset)[0]
def slices(buf):
    check(be(buf,0)==0xcafebabe and be(buf,4)==2, "expected two universal slices")
    offsets = []
    for i in range(2):
        cpu,sub,offset,size,align = struct.unpack_from(">IIIII",buf,8+i*20)
        check(align<=24 and offset%2**align==0 and offset>=48 and offset+size<=len(buf),"malformed fat entry")
        check(not any(min(end,offset+size)>max(start,offset) for start,end in offsets),"overlapping slices")
        offsets.append((offset,offset+size))
        sl = buf[offset:offset+size]
        check(le(sl,0)==0xfeedfacf and le(sl,4)==cpu and le(sl,8)==sub and le(sl,12)==2,"invalid executable")
        yield {0x1000007:"x86_64",0x100000c:"arm64"}[cpu], sl

def verify_macho(label,data,identifier,extras=None,payload=None):
    cds = {}
    for arch,sl in slices(data):
        here = label + " " + arch
        if payload: check(payload in sl,here+" missing expected embedded content")
        n,commands = le(sl,16),le(sl,20)
        pos = 32
        sig = None
        for i in range(n):
            op,size = struct.unpack_from("<II",sl,pos)
            check(size>=8 and pos+size<=32+commands,here+" malformed load command")
            if op==0x1d:
                check(sig is None,here+" duplicate signature")
                start,end = struct.unpack_from("<II",sl,pos+8)
                check(start+end<=len(sl),here+" signature past end")
                sig=sl[start:start+end]
            if op in (0x0c,0x80000018,0x8000001f):
                name_pos=pos+le(sl,pos+8)
                lib=sl[name_pos:pos+size].split(b"\0",1)[0].decode()
                check(lib.startswith(("/usr/lib/","/System/Library/")),here+" unbundled library "+lib)
            pos+=size
        check(pos==32+commands and sig and be(sig,0)==0xfade0cc0,here+" missing signature")
        blobs = {}
        for j in range(be(sig,8)):
            slot,idx = struct.unpack_from(">II",sig,12+8*j)
            length = be(sig,idx+4)
            check(idx+length<=be(sig,4)<=len(sig),here+" invalid blob length")
            check(slot not in blobs,here+" duplicate signature slot")
            blobs[slot]=sig[idx:idx+length]
        # A local ad-hoc signature has no identity or CMS payload. The
        # universal signer may omit the slot or store an empty BlobWrapper.
        if 0x10000 in blobs:
            check(blobs[0x10000] == struct.pack(">II",0xfade0b01,8),here+" nonempty CMS")
        cd=blobs[0]
        check(be(cd,0)==0xfade0c02 and be(cd,12)&2,here+" expected ad hoc signature")
        hash_offset,ident,n_special,n_code,limit = struct.unpack_from(">IIIII",cd,16)
        digest_size,algorithm,_,exponent = struct.unpack_from("4B",cd,36)
        if limit==0 and be(cd,8)>=0x20300:
            limit=struct.unpack_from(">Q",cd,56)[0]
        check((digest_size,algorithm)==(32,2),here+" expected SHA-256")
        identity=cd[ident:].split(b"\0",1)[0].decode()
        check(identity==identifier,here+" unexpected identifier "+identity)
        page = 1 << exponent if exponent else limit
        check(limit==start and n_code==(limit+page-1)//page,here+" wrong signed length")
        check(hash_offset+n_code*32<=len(cd),here+" missing page digests")
        for page_id in range(n_code):
            expected=cd[hash_offset+page_id*32:hash_offset+page_id*32+32]
            check(sha(sl[page_id*page:min(limit,(page_id+1)*page)])==expected,here+" code digest mismatch "+str(page_id))
        expected=dict(extras or {})
        if 2 in blobs: expected[2]=blobs[2]
        for which,contents in expected.items():
            idx=hash_offset-which*32
            check(n_special>=which and sha(contents)==cd[idx:idx+32],here+" special slot mismatch "+str(which))
        cds[arch]=sha(cd)[:20]
        print("OK",here,identity,n_code,"signed pages")
    check(set(cds)=={"arm64","x86_64"},label+" missing CPU architecture")
    return cds

def embedded_engine(service):
    # The helper also contains a literal 8-byte magic in its startup
    # check. Include the first CPU type to locate the actual image.
    markers=[struct.pack(">III",0xcafebabe,2,cpu) for cpu in (0x1000007,0x100000c)]
    result=None
    for arch,part in slices(service):
        check(sum(part.count(m) for m in markers)==1,"missing or ambiguous engine in "+arch)
        data=part[next(part.index(m) for m in markers if m in part):]
        check(len(data)>=48,"truncated engine header")
        size=max(sum(struct.unpack_from(">II",data,16+i*20)) for i in range(2))
        check(48<size<=len(data),"truncated embedded engine")
        if result is None: result=data[:size]
        check(result==data[:size],"engine differs across architectures")
    check(result is not None,"missing embedded engine")
    return result

def verify(app,engine=None):
    if app.suffix==".zip":
        prefix="Vetra.app/Contents/"
        files={}
        for name,data in archive_entries(app,max_entries=128,max_total=160*1024*1024):
            check(name.startswith(prefix),"unexpected zip path")
            files[name[len(prefix):]]=data
        with zipfile.ZipFile(app) as archive:
            for item in archive.infolist():
                execute=item.filename[len(prefix):] in ("Helpers/VetraService","MacOS/Vetra")
                check((item.external_attr>>16)==(0o100755 if execute else 0o100644),"unexpected permissions")
    else:
        folder=app/"Contents"
        check(not app.is_symlink() and not folder.is_symlink() and all(not x.is_symlink() for x in folder.rglob("*")),"unexpected link")
        files={str(f.relative_to(folder)):f.read_bytes() for f in folder.rglob("*") if f.is_file()}
    licenses=("Flowseal-Mac","Flowseal-TG-WS-Proxy","Flowseal-Windows","Go","GorillaWebsocket","IETF-RFC6234",
              "LuaJIT","Lucide","Onest","Vetra","Zapret2Mac","kavl","purego","quic-go",
              "x-crypto","x-net","x-sys","zapret2")
    web=("Onest-Variable.ttf","icons.js","index.html","panel.js","ribbon.js","sites.js","telegram.js","ui.css")
    resources={"Info.plist":"packaging/Info.plist","Resources/Vetra.icns":"packaging/Vetra.icns"}
    resources.update({"Resources/web/"+key:"packaging/web/"+key for key in web})
    for key in licenses:
        name="Resources/Licenses/"+key+".txt"
        check(len(files.get(name,b""))>400,"missing license "+key)
        resources[name]="LICENSE" if key=="Vetra" else "licenses/"+key+".txt"
    expected=set(resources)|{"Helpers/VetraService","MacOS/Vetra","_CodeSignature/CodeResources"}
    check(set(files)==expected,"unexpected or missing application file")
    if engine is not None:
        root=Path(__file__).resolve().parents[1]
        for name,source in resources.items():
            check(files[name]==(root/source).read_bytes(),"resource differs from input "+source)
        trust=(root/"internal/update/trust.json").read_bytes()
        for arch,part in slices(files["MacOS/Vetra"]):
            check(trust in part,"missing pinned release channel in "+arch)
        check(trust not in files["Helpers/VetraService"],"update channel in privileged service")
    info,resources=files["Info.plist"],files["_CodeSignature/CodeResources"]
    bundle=plistlib.loads(info)
    check(bundle["LSUIElement"] and bundle["CFBundleExecutable"]=="Vetra","app metadata")
    manifest=plistlib.loads(resources)["files2"]
    helper=files["Helpers/VetraService"]
    gui=files["MacOS/Vetra"]
    base="org.vetra.community"
    check(bundle["CFBundleIdentifier"]==base,"unexpected bundle id")
    extracted=embedded_engine(helper)
    if engine is not None:
        check(engine==extracted,"helper does not contain the freshly built engine")
    engine=extracted
    verify_macho("nfqws2",engine,base+".nfqws2")
    signed=verify_macho("Service",helper,base+".service",payload=engine)
    verify_macho("Vetra",gui,base,extras={1:info,3:resources},payload=sha(helper).hex().encode())
    for name,data in files.items():
        if name in ("Info.plist","MacOS/Vetra","_CodeSignature/CodeResources"):continue
        row=manifest.get(name,{})
        if "cdhash" in row:
            check(name=="Helpers/VetraService" and row["cdhash"] in signed.values(),"wrong nested signature "+name)
        else:
            check(row.get("hash2")==sha(data),"missing or mismatched resource "+name)
    check(all(path in files for path in manifest),"missing file from signature manifest")
    print("OK",len(files),"bundle files, resources sealed, embedded service digest verified")

if __name__=="__main__":
    verify(Path(sys.argv[1]), Path(sys.argv[2]).read_bytes() if len(sys.argv)>2 else None)
