#!/usr/bin/env python3
"""Opt-in local macOS experiment. No changes to the service or updater."""
import importlib.util
import os
from pathlib import Path
import platform
import shlex
import shutil
import subprocess as sp

ROOT = Path(__file__).resolve().parents[1]
TARGETS = {"arm64":"aarch64-apple-darwin","amd64":"x86_64-apple-darwin"}
MIN_MACOS = "14.0"


def build_env(work: Path):
    env = os.environ.copy()
    for key in ("CARGO_ENCODED_RUSTFLAGS","RUSTFLAGS","RUSTC_WRAPPER","RUSTC_WORKSPACE_WRAPPER"):
        env.pop(key,None)
    home = Path.home()
    cargo = Path(env.get("CARGO_HOME", home / ".cargo")).resolve()
    # Rust evaluates matching remaps in reverse order. Include custom caches
    # outside the user's home, including paths in build-time diagnostics.
    mappings = [(home,"/local"),(cargo,"/registry"),(ROOT,"/source"),(work,"/build")]
    flags = []
    native = []
    for value,short in mappings:
        if any(c in str(value) for c in ("\n", "\r", "\x1f", "=")):
            raise ValueError("Invalid native build path")
        flags.append("--remap-path-prefix="+str(value)+"="+short)
        native.append("-ffile-prefix-map="+str(value)+"="+short)
    # C dependencies use __FILE__ independently of Rust's path remapping.
    # Prefix-map both C and C++ source paths, including external Cargo caches.
    native_flags = shlex.join(native)
    env.update(CARGO_TARGET_DIR=str(work / "kick-target"), CARGO_INCREMENTAL="0",
               CARGO_ENCODED_RUSTFLAGS="\x1f".join(flags), CARGO_BUILD_JOBS="2",
               CC_SHELL_ESCAPED_FLAGS="1", CFLAGS=native_flags, CXXFLAGS=native_flags,
               MACOSX_DEPLOYMENT_TARGET=MIN_MACOS)
    return env


def compile_library(work: Path):
    if platform.system()!="Darwin":
        raise RuntimeError("The Kick experiment requires a Mac")
    if os.getuid()==0 or not shutil.which("cargo") or not shutil.which("rustc"):
        raise RuntimeError("Build as a standard user with Rust and Cargo installed")
    path = ROOT / "tools/kick/prepare.py"
    spec = importlib.util.spec_from_file_location("kick_prepare",path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    src = work / "kick"
    module.prepare(src)
    target_dir = work / "kick-target"
    env = build_env(work)
    result={}
    for arch,target in TARGETS.items():
        sp.run(["cargo","fetch","--locked","--target",target],env=env,cwd=src,check=True)
        if platform.machine()==("x86_64" if arch=="amd64" else "arm64"):
            sp.run(["cargo","test","--frozen","--target",target,"--release","--lib"],
                   env=env,cwd=src,check=True)
        sp.run(["cargo","build","--frozen","--target",target,"--release","--lib"],
               env=env,cwd=src,check=True)
        directory=target_dir/target/"release"
        binary=directory/"libvetra_kick.a"
        if not binary.is_file() or binary.is_symlink():
            raise RuntimeError("Missing or invalid Kick library")
        result[arch]=directory
    return result


def go_env(arch,library):
    if arch not in TARGETS or any(c in str(library) for c in ('\n','\r','"','\\')):
        raise ValueError("Invalid native build path")
    target="x86_64" if arch=="amd64" else "arm64"
    return dict(CGO_ENABLED="1", CC="/usr/bin/clang", MACOSX_DEPLOYMENT_TARGET=MIN_MACOS,
                CGO_CFLAGS="-O2 -g0 -arch "+target,
                CGO_LDFLAGS='-arch '+target+' "-L'+str(library)+'" -Wl,-dead_strip')
