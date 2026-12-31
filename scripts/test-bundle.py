#!/usr/bin/env python3
"""Check that the offline archive verifier rejects accidental corruption."""
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import runpy
import sys
import tempfile
import zipfile

verify = runpy.run_path(str(Path(__file__).with_name("verify-bundle.py")))["verify"]
source = Path(sys.argv[1])
verify(source)

def check_change(name, change):
    with tempfile.TemporaryDirectory() as work:
        path = Path(work)/"damaged.zip"
        with zipfile.ZipFile(source) as good, zipfile.ZipFile(path, "w") as bad:
            for info in good.infolist():
                body = good.read(info)
                if info.filename == "Vetra.app/Contents/"+name:
                    if change == "missing":
                        continue
                    if change == "permission":
                        info.external_attr = 0o100644 << 16
                    elif change == "path":
                        info.filename = "Vetra.app/Contents/../outside"
                    elif change == "symlink":
                        info.external_attr = 0o120777 << 16
                    elif change == "metadata":
                        info.comment = b"private fixture"
                    elif change == "unreviewed":
                        extra = zipfile.ZipInfo("Vetra.app/Contents/Resources/settings.json")
                        extra.external_attr = 0o100644 << 16
                        bad.writestr(extra,"fixture")
                    elif change == "alias":
                        bad.writestr(info.filename.upper(),"fixture")
                    else:
                        index = 16384+4096 if change == "code" else len(body)//2
                        body = body[:index] + bytes([body[index]^1]) + body[index+1:]
                info.compress_type = zipfile.ZIP_STORED
                bad.writestr(info,body)
        try:
            with redirect_stdout(StringIO()):
                verify(path)
        except (ValueError, KeyError) as err:
            print("REJECTED",change,name,str(err))
            return
        raise RuntimeError("verifier accepted "+change+" "+name)

for name, change in (
    ("MacOS/Vetra","code"), ("Helpers/VetraService","code"),
    ("MacOS/Vetra","permission"), ("Resources/web/panel.js","resource"), ("Resources/web/telegram.js","resource"),
    ("Resources/web/Onest-Variable.ttf","missing"), ("Resources/Licenses/Go.txt","missing"),
    ("Resources/Licenses/Flowseal-TG-WS-Proxy.txt","missing"),
    ("Info.plist","path"), ("Info.plist","metadata"), ("Resources/web/panel.js","alias"),
    ("Info.plist","unreviewed"), ("MacOS/Vetra","symlink"),
):
    check_change(name, change)
