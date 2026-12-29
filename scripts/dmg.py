#!/usr/bin/env python3
"""Make a Finder drag-and-drop disk image from a checked Vetra ZIP. macOS only."""
import argparse
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import plistlib
import runpy
import shutil
import stat
import subprocess as sp
import sys
import tempfile
import zipfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
BUILD = ROOT / "build"
ASSETS = ROOT / "packaging"
HDI = "/usr/bin/hdiutil"
POSITIONS = {"Vetra.app": (164, 206), "Applications": (476, 206)}
WINDOW = "{{160, 140}, {640, 400}}"
BACKGROUND = ".background/install.tiff"
ICON = ".VolumeIcon.icns"
WHEELS = {
    "ds_store-1.3.4-py3-none-any.whl":
        "6d8ae662921846c96b03c244a92aab19a5b4fb3d9cada118fc83cace9250f049",
    "mac_alias-2.2.4-py3-none-any.whl":
        "c20f95f75d7f966dd8ea2f84c317d4ff4abee0db9cc8a13b454891c15aa04226",
}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def tools():
    # Offline, including on the release Mac. Import only the reviewed wheels.
    paths = []
    for name, expected in WHEELS.items():
        path = BUILD / "dmg-wheels" / name
        require(path.is_file() and not path.is_symlink() and digest(path) == expected,
                "Missing or unexpected packaging tool: " + name)
        paths.append(str(path))
    sys.path[:0] = [str(HERE), *paths]
    from ds_store import DSStore
    from mac_alias import Alias
    return DSStore, Alias


@contextmanager
def volume(image, *, readonly):
    # A private mount point outside the recursive cleanup of our build directory.
    # Only detach this mount, never a volume selected by a common display name.
    parent = Path(tempfile.mkdtemp(prefix="vetra-mount-")).resolve()
    mount = parent / "Vetra"
    mount.mkdir()
    try:
        mode = ["-readonly"] if readonly else []
        info = plistlib.loads(sp.check_output([
            HDI, "attach", "-plist", "-nobrowse", "-noautoopen", "-private",
            "-owners", "off", "-mountpoint", mount, *mode, image]))
        points = [Path(p["mount-point"]) for p in info["system-entities"] if p.get("mount-point")]
        require(points == [mount] and mount.is_mount(), "Unexpected disk image mount")
        require(bool(os.statvfs(mount).f_flag & os.ST_RDONLY) == readonly,
                "Incorrect disk image access mode")
        yield mount
    finally:
        if mount.is_mount():
            sp.run([HDI, "detach", mount], stdout=sp.DEVNULL, check=True)
        mount.rmdir()
        parent.rmdir()


def install_layout(root, background, layout):
    DSStore, Alias = layout
    (root / "Applications").symlink_to("/Applications")
    (root / BACKGROUND).parent.mkdir()
    shutil.copyfile(background, root / BACKGROUND)
    shutil.copyfile(ASSETS / "Vetra.icns", root / ICON)
    sp.run(["/usr/bin/SetFile", "-a", "C", root], check=True)

    alias = Alias.for_file(str(root / BACKGROUND))
    # Do not put an absolute or machine-specific build path in Finder metadata.
    alias.volume.posix_path = b"/Volumes/Vetra"
    with DSStore.open(str(root / ".DS_Store"), "w+") as store:
        store["."]["vSrn"] = ("long", 1)
        store["."]["icvl"] = ("type", "icnv")
        store["."]["bwsp"] = {
            "WindowBounds": WINDOW, "ShowToolbar": False, "ShowSidebar": False,
            "ContainerShowSidebar": False, "ShowStatusBar": False,
            "ShowPathbar": False, "ShowTabView": False, "PreviewPaneVisibility": False,
        }
        store["."]["icvp"] = {
            "viewOptionsVersion": 1, "arrangeBy": "none", "labelOnBottom": True,
            "iconSize": 112.0, "textSize": 13.0, "showItemInfo": False,
            "showIconPreview": True, "gridOffsetX": 0.0, "gridOffsetY": 0.0,
            "gridSpacing": 100.0, "scrollPositionX": 0.0, "scrollPositionY": 0.0,
            "backgroundType": 2, "backgroundImageAlias": alias.to_bytes(),
        }
        for item, position in POSITIONS.items():
            store[item]["Iloc"] = position


def compare_app(root, archive):
    app = root / "Vetra.app"
    require(app.is_dir() and not app.is_symlink(), "Expected an application directory")
    with zipfile.ZipFile(archive) as z:
        expected = set(z.namelist())
        folders = {str(parent) for name in expected for parent in Path(name).parents}
        for entry in app.rglob("*"):
            name = entry.relative_to(root).as_posix()
            mode = entry.lstat().st_mode
            if stat.S_ISDIR(mode):
                require(name in folders, "Unexpected application folder")
                continue
            require(name in expected and stat.S_ISREG(mode) and entry.stat().st_nlink == 1,
                    "Unexpected application entry")
            require(stat.S_IMODE(mode) == stat.S_IMODE(z.getinfo(name).external_attr >> 16),
                    "Application permissions differ from ZIP")
            require(entry.read_bytes() == z.read(name), "Application differs from ZIP")
            expected.remove(name)
        require(not expected, "Application files missing")
    sp.run(["/usr/bin/codesign", "--verify", "--deep", "--strict",
            "--all-architectures", app], check=True)


def verify_layout(root, background, layout):
    DSStore, Alias = layout
    require({p.name for p in root.iterdir()} ==
            {*POSITIONS, ".DS_Store", ".background", ICON}, "Unexpected disk image contents")
    link = root / "Applications"
    require(link.is_symlink() and os.readlink(link) == "/Applications",
            "Incorrect Applications link")
    folder = root / ".background"
    require(not folder.is_symlink() and list(folder.iterdir()) == [root / BACKGROUND],
            "Unexpected background directory")
    for path in (root / ".DS_Store", root / ICON, root / BACKGROUND):
        require(stat.S_ISREG(path.lstat().st_mode) and path.stat().st_nlink == 1,
                "Invalid disk image resource")
    require(digest(root / ICON) == digest(ASSETS / "Vetra.icns"), "Invalid volume icon")
    require(digest(root / BACKGROUND) == digest(background), "Invalid background")
    require(sp.check_output(["/usr/bin/GetFileInfo", "-aC", root]).strip() == b"1",
            "Custom icon flag missing")
    with DSStore.open(str(root / ".DS_Store"), "r") as store:
        options = store["."]["icvp"]
        require(store["."]["icvl"][1] == b"icnv" and
                store["."]["bwsp"]["WindowBounds"] == WINDOW and
                options["backgroundType"] == 2 and options["iconSize"] == 112.0,
                "Incorrect Finder layout")
        alias = Alias.from_bytes(options["backgroundImageAlias"])
        require(alias.volume.name == "Vetra" and alias.volume.posix_path == "/Volumes/Vetra"
                and alias.target.posix_path == "/" + BACKGROUND
                and alias.target.cnid == (root / BACKGROUND).stat().st_ino,
                "Background alias mismatch")
        for item, position in POSITIONS.items():
            require(store[item]["Iloc"] == position, "Incorrect icon position")


def package(archive, image, layout, check_only):
    with tempfile.TemporaryDirectory(prefix="image-", dir=BUILD) as folder:
        work = Path(folder)
        # Work only on our copy. The bundle verifier enforces the full path,
        # type, size and permission inventory before anything is unpacked.
        checked = work / "verified.zip"
        shutil.copyfile(archive, checked)
        runpy.run_path(str(HERE / "verify-bundle.py"))["verify"](checked)
        with zipfile.ZipFile(checked) as z:
            require(z.read("Vetra.app/Contents/Info.plist") == (ASSETS / "Info.plist").read_bytes(),
                    "App version or bundle metadata differs from this checkout")
        background = work / "install.tiff"
        sp.run(["/usr/bin/tiffutil", "-cathidpicheck", ASSETS / "dmg/install.png",
                ASSETS / "dmg/install@2x.png", "-out", background], check=True)

        candidate = image if check_only else work / "Vetra.dmg"
        if not check_only:
            writable = work / "volume.dmg"
            # Only the HFS+ volume. There is no boot partition or partition map.
            sp.run([HDI, "create", "-size", "96m", "-fs", "HFS+", "-volname", "Vetra",
                    "-layout", "NONE", writable], check=True, stdout=sp.DEVNULL)
            with volume(writable, readonly=False) as root:
                with zipfile.ZipFile(checked) as z:
                    for member in z.infolist():
                        path = root / member.filename
                        path.parent.mkdir(parents=True, exist_ok=True)
                        with path.open("xb") as target:
                            target.write(z.read(member))
                        path.chmod(stat.S_IMODE(member.external_attr >> 16))
                install_layout(root, background, layout)
            sp.run([HDI, "convert", writable, "-format", "UDZO", "-imagekey", "zlib-level=9",
                    "-o", candidate], check=True, stdout=sp.DEVNULL)

        sp.run([HDI, "verify", candidate], check=True, stdout=sp.DEVNULL)
        info = plistlib.loads(sp.check_output([HDI, "imageinfo", "-plist", candidate]))
        require(info["Format"] == "UDZO", "Expected a read-only compressed DMG")
        with volume(candidate, readonly=True) as root:
            verify_layout(root, background, layout)
            compare_app(root, checked)
            # Simulate dragging to another directory. Leave /Applications untouched.
            copied = work / "Applications"
            copied.mkdir()
            sp.run(["/usr/bin/ditto", root / "Vetra.app", copied / "Vetra.app"], check=True)
        compare_app(copied, checked)
        require(digest(archive) == digest(checked), "Source ZIP changed")
        if not check_only:
            os.link(candidate, image)  # Atomic, no replacement of previous images.
    print("OK read-only DMG, Finder layout, app and detached copy match the verified ZIP")
    print(digest(image), image.name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="recheck the existing DMG")
    args = parser.parse_args()
    require(sys.platform == "darwin" and sys.version_info >= (3, 11),
            "Use macOS and Python 3.11+ to package a DMG")
    require(os.geteuid() != 0, "Never build as root")
    require(sys.flags.isolated and sys.flags.no_site, "Use python3 -I -S -B")
    require(BUILD.is_dir() and not BUILD.is_symlink(), "Missing local build directory")
    os.umask(0o022)
    os.environ["TZ"] = "UTC"
    version = plistlib.loads((ASSETS / "Info.plist").read_bytes())["CFBundleShortVersionString"]
    require(all(x.isdecimal() for x in version.split(".")), "Invalid version")
    base = "Vetra-" + version + "-macOS-universal"
    archive = BUILD / (base + ".zip")
    image = BUILD / (base + ".dmg")
    require(archive.is_file() and not archive.is_symlink(), "Missing local universal ZIP")
    require(not image.is_symlink() and (image.is_file() if args.check else not image.exists()),
            "DMG missing or already exists. Use --check to verify an existing image.")
    package(archive, image, tools(), args.check)


if __name__ == "__main__":
    main()
