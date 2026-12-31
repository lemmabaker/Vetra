#!/usr/bin/env python3
"""Negative and positive checks for publication boundaries. No network."""
import hashlib
import importlib.util
import io
import os
from pathlib import Path
import shlex
import tarfile
import tempfile
import stat
import subprocess as sp
import unittest
from unittest import mock
import zipfile

import dmg
import kick_lab
import privacy
import release_files as release

class PublicationTests(unittest.TestCase):
    def setUp(self):
        temp=tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        # On macOS TMPDIR often goes through /var -> /private/var.
        # Use the same canonical root as the actual publication checker.
        self.root=Path(temp.name).resolve()/"project"
        self.root.mkdir()
        entries=sorted(release.FIXED|{p+"fixture.txt" for p in release.TREES})
        for name in entries:self.put(name,"component")
        self.put(release.PINS,"".join(hashlib.sha256(b"component").hexdigest()+"  "+v+"\n" for v in entries))
        self.put("README.md","public")
        public=sorted(["README.md",release.PUBLIC,release.PINS])
        self.put(release.PUBLIC,"\n".join(public)+"\n")

    def put(self,name,value):
        path=self.root/name
        path.parent.mkdir(parents=True,exist_ok=True)
        path.write_text(value)
        return path

    @mock.patch.dict(os.environ,{},clear=False)
    def test_private_staged_content(self):
        for name in list(os.environ):
            if name.startswith("GIT_"):
                del os.environ[name]
        os.environ.update(GIT_CONFIG_NOSYSTEM="1",GIT_CONFIG_GLOBAL=os.devnull)
        def git(*args):
            sp.run(["git","-C",self.root,*args],check=True)
        git("init","-q")
        git("add","--all")
        privacy.check_index(self.root)
        self.put("README.md","private staged fixture")
        git("add","README.md")
        self.put("README.md","public")
        with self.assertRaises(ValueError):privacy.check_index(self.root)

    def test_inventory(self):
        self.put("build/unrelated.log","not published")
        self.put(".git/config","not published")
        files=release.inventory(self.root)
        self.assertIn("README.md",files)
        self.assertFalse(any(name.startswith((".git/","build/")) for name in files))
        self.put("docs/meeting.md","not approved")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_new_credentials_ignored_by_git_block_export(self):
        self.put("settings.json","fixture")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_dependency_changes(self):
        self.put("vendor/fixture.txt","unexpected")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_unexpected_dependency(self):
        self.put("vendor/unknown.go","package fixture")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_symlink(self):
        name=self.root/"README.md"
        name.unlink()
        name.symlink_to(self.root/"go.mod")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_hardlink(self):
        os.link(self.root/"README.md",self.root.parent/"other")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_archive_comment(self):
        file=self.root.parent/"note.zip"
        with zipfile.ZipFile(file,"w") as archive:
            info=zipfile.ZipInfo("README.md")
            info.external_attr=(stat.S_IFREG|0o644)<<16
            archive.writestr(info,"fixture")
            archive.comment=b"unreviewed comment"
        with self.assertRaises(ValueError):list(privacy.archive_entries(file))

    def test_manifest_incomplete(self):
        self.put(release.PUBLIC,release.PINS+"\n")
        with self.assertRaises(ValueError):release.inventory(self.root)

    def test_links_traversal_and_credentials(self):
        for name in ("../outside", "a//b", "/tmp/file", "a/../b", "id_ed25519",
                     "cache/.env.local", "dir/.git/config", "private.p12","a\\b","data.har"):
            self.assertFalse(release.path_ok(name))

    def test_redaction(self):
        token=b"ghp_"+b"z"*36
        markers=[token,b"-----BEGIN "+"PRIVATE KEY-----".encode(),b"/Users/"+b"fixture/Downloads",
                 b"Authorization: "+b"Bearer "+b"z"*35,b"https:"+b"//"+b"user:pass"+b"@example.org",
                 b"sk-"+b"z"*50,b"api_key = "+b'"'+b"z"*18+b'"']
        markers.extend([b"tg://proxy?port=1443&secret=dd"+b"a"*32,
                        b"https://t.me/socks?user=local&pass="+b"X"*26,
                        b'{"localSecret":"'+b"B"*26+b'"}',b'{"secret":"'+b"a"*32+b'"}'])
        for marker in markers:
            with self.assertRaises(ValueError) as caught:privacy.review("README.md",marker)
            self.assertNotIn(marker.decode(),str(caught.exception))
        privacy.review("cmd/vetra/main.go",b"//go:embed MenuLogo@2x.png")
        privacy.review("licenses/notice.txt",b"upstream"+b"@example.org")

    def test_private_contact_in_native_source(self):
        contact=b"developer"+b"@"+b"example.invalid"
        for name in ("src/lib.rs", "Cargo.toml", "Cargo.lock"):
            with self.subTest(name=name), self.assertRaisesRegex(ValueError, "contact address"):
                privacy.review("tools/kick/"+name,contact)

    def requester_builder(self):
        spec = importlib.util.spec_from_file_location(
            "test_kick_prepare", kick_lab.ROOT / "tools/kick/prepare.py")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module

    def test_kick_stream_budget(self):
        # A browser can open the site and API together. At each handoff the
        # next layer must accept an entire burst without dropping streams.
        for file, declaration in (
            ("internal/kick/route.go", "const maxStreams = 24"),
            ("tools/kick/src/lib.rs", "const MAX_STREAMS: usize = 24;"),
            ("tools/kick/prepare.py", "mpsc::channel::<UnixStream>(24)"),
        ):
            with self.subTest(file=file):
                self.assertIn(declaration, (kick_lab.ROOT / file).read_text())

    def test_requester_source_integrity(self):
        module = self.requester_builder()
        expected = {"nym-sdk", "nym-socks5-client-core", "nym-socks5-requests",
                    "nym-ordered-buffer", "nym-service-providers-common",
                    "nym-socks5-proxy-helpers"}
        self.assertEqual(set(module.SOURCES), expected)
        for name, (directory, checksum) in module.SOURCES.items():
            self.assertRegex(checksum, "^[0-9a-f]{64}$")
            with self.assertRaisesRegex(ValueError, "checksum"):
                module.unpack(name, b"tampered", self.root)
            self.assertFalse((self.root / directory).exists())
        with self.assertRaisesRegex(ValueError, "unapproved"):
            module.download("unreviewed")

    def test_requester_archive_boundaries(self):
        module = self.requester_builder()
        for idx, (name, kind) in enumerate((
                ("../other", tarfile.REGTYPE), ("src/../../escape", tarfile.REGTYPE),
                ("link", tarfile.SYMTYPE), ("hard", tarfile.LNKTYPE),
                ("pipe", tarfile.FIFOTYPE), ("src/lib.rs", tarfile.REGTYPE))):
            dest = self.root / str(idx)
            dest.mkdir()
            buf = io.BytesIO()
            with tarfile.open(fileobj=buf, mode="w:gz") as tgz:
                member = tarfile.TarInfo("test-"+module.VERSION+"/"+name)
                member.type = kind
                if kind in (tarfile.SYMTYPE, tarfile.LNKTYPE):
                    member.linkname = "../escape"
                tgz.addfile(member)
            body = buf.getvalue()
            pins = {"test": ("test", hashlib.sha256(body).hexdigest())}
            with mock.patch.object(module, "SOURCES", pins):
                if idx == 5:
                    module.unpack("test", body, dest)
                    self.assertTrue((dest/"test/src/lib.rs").is_file())
                else:
                    with self.assertRaises(ValueError):
                        module.unpack("test", body, dest)
                self.assertFalse((dest / "escape").exists())
                self.assertFalse((dest / "other").exists())

    def test_requester_patch_fails_on_source_drift(self):
        module = self.requester_builder()
        for original in ("absent", "part part"):
            src = self.put("original.rs", original)
            with self.assertRaisesRegex(ValueError, "layout changed"):
                module.edit(src, "part", "replacement")
            self.assertEqual(src.read_text(), original)

    def test_native_build_isolates_caches(self):
        outside = self.root.parent / "custom rust cache"
        with mock.patch.dict(os.environ, {"CARGO_HOME":str(outside),"RUSTC_WRAPPER":"unused",
                                          "RUSTFLAGS":"unused","CARGO_ENCODED_RUSTFLAGS":"unused"}):
            settings = kick_lab.build_env(self.root)
        flags = settings["CARGO_ENCODED_RUSTFLAGS"].split("\x1f")
        self.assertIn("--remap-path-prefix="+str(outside.resolve())+"=/registry",flags)
        self.assertIn("--remap-path-prefix="+str(self.root)+"=/build",flags)
        for key in ("CFLAGS","CXXFLAGS"):
            self.assertIn("-ffile-prefix-map="+str(outside.resolve())+"=/registry",
                          shlex.split(settings[key]))
        self.assertNotIn("unused",flags)
        self.assertNotIn("RUSTFLAGS",settings)
        self.assertNotIn("RUSTC_WRAPPER",settings)
        self.assertEqual(settings["MACOSX_DEPLOYMENT_TARGET"],"14.0")
        for arch in ("arm64","amd64"):
            env = kick_lab.go_env(arch,outside)
            self.assertEqual(env["MACOSX_DEPLOYMENT_TARGET"],"14.0")
            self.assertIn('"-L'+str(outside)+'"',env["CGO_LDFLAGS"])
        for path in ('bad"dir','bad\rdir','bad\ndir','bad\\dir'):
            with self.assertRaises(ValueError):
                kick_lab.go_env("arm64",Path(path))
        with self.assertRaises(ValueError):
            kick_lab.go_env("unexpected",outside)
        with self.assertRaises(ValueError):
            kick_lab.build_env(self.root / "bad\x1fdir")

    def test_denylist(self):
        secret=self.root.parent/"private-list"
        secret.write_text("owner-only-identifier\n")
        deny=privacy.private_values(secret)
        for fmt in ("utf-8","utf-16le","utf-16be"):
            with self.assertRaises(ValueError):
                privacy.review("Vetra.app/Contents/MacOS/Vetra","Owner-Only-Identifier".encode(fmt),deny)

    def test_unsafe_zip(self):
        for names,kind in [(["../bad"],stat.S_IFREG),(["/tmp/bad"],stat.S_IFREG),
                           (["link"],stat.S_IFLNK),(["A","a"],stat.S_IFREG)]:
            file=self.root.parent/"bad.zip"
            with zipfile.ZipFile(file,"w") as archive:
                for name in names:
                    info=zipfile.ZipInfo(name)
                    info.external_attr=(kind|0o644)<<16
                    archive.writestr(info,"fixture")
            with self.assertRaises(ValueError):list(privacy.archive_entries(file))

class DiskImageTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name) / "Vetra"
        self.app = self.root / "Vetra.app"
        self.binary = self.app / "Contents/MacOS/Vetra"
        self.binary.parent.mkdir(parents=True)
        self.binary.write_bytes(b"fixture")
        self.binary.chmod(0o755)
        self.archive = self.root.parent / "app.zip"
        with zipfile.ZipFile(self.archive, "w") as archive:
            archive.write(self.binary, self.binary.relative_to(self.root))

    def test_detached_copy_requires_correct_data_and_mode(self):
        with mock.patch.object(dmg.sp, "run") as run:
            dmg.compare_app(self.root, self.archive)
            run.assert_called_once()
            self.assertIn("--all-architectures", run.call_args.args[0])
            self.binary.chmod(0o644)
            with self.assertRaisesRegex(ValueError, "permissions"):
                dmg.compare_app(self.root, self.archive)
            self.binary.chmod(0o755)
            self.binary.write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "differs"):
                dmg.compare_app(self.root, self.archive)
            self.binary.unlink()
            with self.assertRaisesRegex(ValueError, "missing"):
                dmg.compare_app(self.root, self.archive)
            run.assert_called_once()

    def test_disk_image_excludes_hidden_files_and_external_links(self):
        extra = self.app / ".DS_Store"
        extra.write_bytes(b"fixture")
        with self.assertRaisesRegex(ValueError, "Unexpected application"):
            dmg.compare_app(self.root, self.archive)
        extra.unlink()
        self.binary.rename(self.root.parent / "outside")
        self.binary.symlink_to(self.root.parent / "outside")
        with self.assertRaisesRegex(ValueError, "Unexpected application"):
            dmg.compare_app(self.root, self.archive)

    def test_finder_shortcut_must_target_applications(self):
        (self.root / ".DS_Store").touch()
        (self.root / dmg.ICON).touch()
        (self.root / ".background").mkdir()
        (self.root / "Applications").symlink_to(self.root.parent)
        with self.assertRaisesRegex(ValueError, "Applications link"):
            dmg.verify_layout(self.root, None, (None, None))
        (self.root / ".unexpected").touch()
        with self.assertRaisesRegex(ValueError, "disk image contents"):
            dmg.verify_layout(self.root, None, (None, None))


if __name__=="__main__":
    unittest.main()
