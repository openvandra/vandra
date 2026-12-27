#!/usr/bin/env python3
"""Make the patched nsh crates the client is built with: see patches/VANDRA.md.

Every script here that builds runs this first. Before a plain `nsh test`,
`nsh check` or `nsh package`, run it once, and again when the patch changes.

`--built APP`, after packaging: stops if what nsh built in APP has the
published crates all the same.
"""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

VERSION = "0.8.1"
# Each patched crate, and the sha256 of it as published.
CRATES = {
    "nsh-base": "c1b3a7027e64e2c3eb90011eac9ba2a5153612fc94ce708a82b3dbcd4d341e92",
    "nsh-core": "ad4d1b16bf80a42175276b5e918fe38babab810f735cad7b72a7253d9d7515b3",
    "nsh-platform-macos": "221e379a14774a9729ae5fb7488e91888d985d7a5eda9fa7441d904544df4284",
}
root = Path(__file__).resolve().parent
# Cargo names this path when it is not there, which then says what to do.
place = root / ".nsh/run-prepare-nsh-base.py-first"


def stop(reason):
    raise SystemExit(f"prepare-nsh-base.py: {reason}")


def published(name):
    """The crate as published: from cargo's cache, which is only read."""
    home = Path(os.environ.get("CARGO_HOME") or Path.home() / ".cargo")
    wrong = []
    for file in sorted(home.glob(f"registry/cache/*/{name}-{VERSION}.crate")):
        if hashlib.sha256(file.read_bytes()).hexdigest() == CRATES[name]:
            return file, wrong
        wrong.append(file)
    return None, wrong


def download(name):
    """Have cargo fetch it, from whichever registry the machine is set to."""
    with tempfile.TemporaryDirectory() as directory:
        project = Path(directory)
        (project / "src").mkdir()
        (project / "src/lib.rs").touch()
        (project / "Cargo.toml").write_text(
            '[package]\nname = "fetch"\nversion = "0.0.0"\nedition = "2024"\n'
            f'[dependencies]\n{name} = "={VERSION}"\n'
        )
        if subprocess.call(["cargo", "fetch"], cwd=project):
            stop(f"cargo could not download {name} {VERSION}")


def make(name, patch, crate, into):
    with tarfile.open(crate) as tar:
        if hasattr(tarfile, "data_filter"):
            tar.extraction_filter = tarfile.data_filter
        members = tar.getmembers()
        for member in members:
            # Published files are dated 2006, which cargo takes for unchanged.
            member.mtime = time.time()
        tar.extractall(into, members)
    source = into / f"{name}-{VERSION}"
    # Not this checkout's git, which would pass over files it ignores and
    # call that a success.
    environment = {name: value for name, value in os.environ.items() if not name.startswith("GIT_")}
    environment["GIT_CEILING_DIRECTORIES"] = str(into)
    changed = [source / line[6:] for line in patch.read_text().splitlines() if line.startswith("+++ b/")]
    before = {file: file.read_bytes() if file.exists() else None for file in changed}
    if subprocess.call(["git", "apply", str(patch)], cwd=source, env=environment):
        stop(f"{patch.name} does not apply to {name} {VERSION}")
    if not changed or any(file.read_bytes() == old for file, old in before.items()):
        stop(f"{patch.name} changed nothing")
    return source


def built(app):
    """Stops unless what nsh last built in `app` has the patched crates: cargo
    writes a `source` for a published one, and none for one at a path."""
    lock = app / ".nsh/rust/Cargo.lock"
    packages = lock.read_text().split("[[package]]") if lock.exists() else []
    for name in CRATES:
        found = [package.splitlines() for package in packages if f'\nname = "{name}"\n' in package]
        if not found and name == "nsh-platform-macos" and packages and "nsh-macos-app" not in lock.read_text():
            continue  # A phone's package has no Mac in it.
        if not found:
            stop(f"{lock} names no {name}: which one was built is not known")
        if any(line.startswith("source = ") for package in found for line in package):
            stop(f"the package was built with the published {name}, not the patched one ({lock}): do not use it")


def prepare(name):
    patch = root / f"patches/{name}-{VERSION}.patch"
    made = place / name
    key = f"{CRATES[name]} {hashlib.sha256(patch.read_bytes()).hexdigest()}\n"
    marker = made / ".made-from"
    if marker.exists() and marker.read_text() == key:
        return
    crate, wrong = published(name)
    if crate is None:
        download(name)
        crate, wrong = published(name)
    if crate is None:
        stop(f"no {name} {VERSION} with sha256 {CRATES[name]}; not it: {', '.join(map(str, wrong)) or 'none found'}")
    with tempfile.TemporaryDirectory(prefix="making-", dir=place) as directory:
        source = make(name, patch, crate, Path(directory))
        (source / ".made-from").write_text(key)
        if made.exists() or made.is_symlink():
            made.rename(Path(directory) / "old")
        source.rename(made)
    print(f"{name} {VERSION} with {patch.name}: {made}")


def main():
    asked = json.loads((root / "nsh.json").read_text())["nsh"]
    if asked != f"={VERSION}":
        stop(f"nsh.json asks for nsh {asked}, and the patches are for {VERSION}: see patches/VANDRA.md")
    place.mkdir(parents=True, exist_ok=True)
    with (place / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        # What a run that was stopped left.
        for left in place.glob("making-*"):
            shutil.rmtree(left)
        for name in CRATES:
            prepare(name)


if sys.argv[1:2] == ["--built"] and len(sys.argv) == 3:
    built(Path(sys.argv[2]))
elif len(sys.argv) == 1:
    main()
else:
    stop("usage: prepare-nsh-base.py [--built APP]")
