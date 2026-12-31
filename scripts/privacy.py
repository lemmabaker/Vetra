#!/usr/bin/env python3
"""Offline checks for accidental credentials and local identifiers.

The optional private denylist stays outside the checkout. Reports identify
only the matched category, never its value or a private path. This is a
supplement to reviewing changes and the exact release inventory.
"""
import argparse
from pathlib import Path, PurePosixPath
import re
import stat
import subprocess as sp
import zipfile

from release_files import ROOT, file_mode, inventory

MAX_FILE=96*1024*1024
MAX_TOTAL=192*1024*1024
RULES={
    "private key":rb"-----BEGIN (?:[A-Z0-9 ]{0,32})?PRIVATE KEY-----",
    "access token":rb"(?:gh[pousr]_[A-Za-z0-9_]{34,}|github_pat_[A-Za-z0-9_]{60,}|xox[baprs]-[A-Za-z0-9-]{15,}|AKIA[A-Z0-9]{16}|sk-(?:proj-)?[a-zA-Z0-9_-]{35,})",
    "authorization":rb"(?i)(?:authorization|proxy-authorization)[ \t]*:[ \t]*(?:bearer|basic)[ \t]+[a-z0-9./_+=-]{16,}",
    "URL credentials":rb"(?i)(?:https?|socks5|ssh)://[^ /@\t\r\n]{1,80}:[^ /@\t\r\n]{1,120}@",
    "Telegram proxy link":rb"(?i)(?:tg://|https?://(?:t\.me|telegram\.me)/)(?:proxy|socks)\?[^\s<>\\\x22]{0,512}\b(?:secret|pass)=[a-z0-9%_./+=-]{16,}",
    "local proxy credential":rb"""(?i)["'](?:localSecret|secret)["']\s{0,4}:\s{0,4}["'][a-z0-9_-]{26,128}["']""",
    "private connection":rb"(?i)(?:vless|vmess|trojan|ssconf|wireguard)://\S{10,}",
    "private home":rb"(?i)(?<![a-z0-9_.-])(?:/(?:Users|home)/[a-z0-9_.-]{1,64}/|[c-z]:\\Users\\[a-z0-9_.-]{1,64}\\)",
    "private working directory":rb"(?i)/root/(?:projects|output|artifacts|backups|\.ssh|documents|\.codex)/",
    "assigned credential":rb"""(?i)(?:password|api_key|access_token|client_secret|private_key|auth_token)[ \t"']{0,3}[:=][ \t]{0,3}["'][A-Za-z0-9/+_.=-]{15,}["']""",
}
PATTERNS={name:re.compile(rule) for name,rule in RULES.items()}
EMAIL=re.compile(rb"(?i)[a-z0-9_.+-]{1,64}@(?![123]x\.(?:png|svg)\b)[a-z0-9.-]{1,100}\.[a-z]{2,18}\b")

def private_values(path):
    if path is None:return []
    path=path.resolve()
    if ROOT==path or ROOT in path.parents:raise ValueError("Keep private search values outside the repository")
    if path.stat().st_size>65536:raise ValueError("Denylist too large")
    lines=[x.strip() for x in path.read_text().splitlines() if x.strip()]
    return list({v.encode(fmt).lower() for s in lines for v in (s,s.lower(),s.upper())
                 for fmt in ("utf-8","utf-16le","utf-16be")})

def categories(data,personal=(),check_email=False):
    if len(data)>MAX_FILE:raise ValueError("Oversized file")
    found={k for k,p in PATTERNS.items() if p.search(data)}
    if check_email and EMAIL.search(data):found.add("contact address")
    if personal:
        small=data.lower()
        if any(value in small for value in personal):found.add("private identifier")
    return found

def review(name,body,personal=()):
    rel=name.removeprefix("Vetra/")
    first_party=(not rel.startswith(("vendor/","third_party/","licenses/","Vetra.app/"))
                 and PurePosixPath(rel).suffix in {".md",".go",".rs",".toml",".lock",".swift",".py",".js",".html",".sh",".yaml",".yml",".css"})
    found=categories(name.encode(),personal) | categories(body,personal,first_party)
    if found:
        raise ValueError("Blocked release entry (%s). No matching values logged." % ", ".join(sorted(found)))

def archive_entries(file,max_entries=5000,max_total=MAX_TOTAL):
    with zipfile.ZipFile(file) as z:
        info=z.infolist()
        if (not info or len(info)>max_entries or sum(i.file_size for i in info)>max_total or
                len({i.filename.casefold() for i in info})!=len(info)):
            raise ValueError("Ambiguous or oversized archive")
        if z.comment or min(i.header_offset for i in info)!=0:
            raise ValueError("Unexpected archive metadata")
        for item in info:
            name=item.filename
            p=PurePosixPath(name)
            if (p.is_absolute() or ".." in p.parts or "\\" in name or p.as_posix()!=name or
                    item.orig_filename!=name or item.comment or item.extra or not name.isascii() or
                    not stat.S_ISREG(item.external_attr>>16) or item.flag_bits&1 or item.file_size>MAX_FILE):
                raise ValueError("Unexpected archive member")
        for item in info:
            # ZipFile.read also verifies the local file name and CRC.
            yield item.filename,z.read(item)

def check_index(root=ROOT):
    """Check staged content too. A clean working file can hide an older staged secret."""
    def git(*args,data=None):
        return sp.check_output(["git","-C",root,*args],input=data,stderr=sp.DEVNULL)
    try:
        if Path(git("rev-parse","--show-toplevel").decode().strip()).resolve()!=root:
            raise ValueError("Check from the repository root")
        files=inventory(root)
        rows=git("ls-files","--stage","-z").split(b"\0")[:-1]
        objects=git("hash-object","--no-filters","--stdin-paths",
                    data="".join(name+"\n" for name in files).encode()).splitlines()
    except (OSError,sp.CalledProcessError,UnicodeError):
        raise ValueError("Could not read the Git index") from None
    if len(files)!=len(rows) or len(objects)!=len(rows):
        raise ValueError("Index and public inventory have different file counts")
    actual=set(rows)
    for name,oid in zip(files,objects):
        expected=("%o "%(stat.S_IFREG | file_mode(name))).encode()+oid+b" 0\t"+name.encode()
        if expected not in actual:
            raise ValueError("Index contains a different file, mode or conflict. Review staged changes privately.")
    print("OK Git index matches the public inventory,",len(files),"files")

def scan(path,personal):
    count=0
    if path.suffix==".zip":
        for name,data in archive_entries(path):
            review(name,data,personal)
            count+=1
    elif path==ROOT:
        for name,source in inventory().items():
            review(name,source.read_bytes(),personal)
            count+=1
    elif path.is_file() and not path.is_symlink() and path.stat().st_size<=MAX_FILE:
        review(path.name,path.read_bytes(),personal)
        count=1
    else:raise ValueError("Review a release file or run in the source tree")
    print("OK offline privacy scan,",count,"entries")

if __name__=="__main__":
    parser=argparse.ArgumentParser()
    parser.add_argument("--deny-file",type=Path)
    parser.add_argument("--git-index",action="store_true",help="also compare staged bytes and permissions")
    parser.add_argument("files",type=Path,nargs="*")
    args=parser.parse_args()
    values=private_values(args.deny_file)
    if args.git_index:check_index()
    for path in args.files or [ROOT]:scan(path,values)
