#!/usr/bin/env python3
"""Build the same client with an Android-only capability manifest."""
import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

arguments = sys.argv[1:]
if not arguments or arguments[0] not in {"test", "run", "package", "check"}:
    raise SystemExit("Usage: python3 android.py test|run|package|check [arguments]")
if any(arg.startswith("--target") for arg in arguments):
    raise SystemExit("This launcher always targets Android")
environment = dict(os.environ)
# These act on a device; another person's may be attached too, so nsh never picks.
if arguments[0] in {"test", "run"} or (arguments[0] == "package" and "--run" in arguments):
    if any(arg.split("=")[0] == "--attach" for arg in arguments):
        raise SystemExit("--attach does not name a device; use --device")
    named = {environment["ANDROID_SERIAL"]} if environment.get("ANDROID_SERIAL") else set()
    kept = []
    rest = iter(arguments)
    for arg in rest:
        if arg.split("=")[0] == "--device":
            named.add(arg.partition("=")[2] if "=" in arg else next(rest, ""))
        else:
            kept.append(arg)
    if len(named) != 1 or not all(named) or next(iter(named)).startswith("-"):
        raise SystemExit("Name exactly one device, in ANDROID_SERIAL or --device")
    serial = named.pop()
    environment["ANDROID_SERIAL"] = serial
    arguments = [*kept, "--device", serial]

root = Path(__file__).resolve().parent
if subprocess.call([sys.executable, str(root / "prepare-nsh-base.py")]):
    raise SystemExit(1)
stage = root / ".nsh/android/apps/nsh"
stage.mkdir(parents=True, exist_ok=True)
lock = (root / ".nsh/android-stage.lock").open("w")
try:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
except BlockingIOError:
    raise SystemExit("Another Android staging command is running")
# nsh has one capability manifest per project, with no platform override.
# Stage sources so the phone's access to user-chosen hosts never changes the
# desktop manifest.
for directory, folders, files in os.walk(root):
    folders[:] = [name for name in folders if name not in {".nsh", "target", "node_modules", "ext"}]
    for name in files:
        source = Path(directory) / name
        if source.suffix not in {".ts", ".tsx", ".json", ".svg", ".png", ".lock"}:
            continue
        destination = stage / source.relative_to(root)
        destination.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(source, destination)
modules = stage / "node_modules"
if not modules.exists():
    modules.symlink_to(root / "node_modules", target_is_directory=True)
vectors = Path("testdata/vectors/messages/envelopes.json")
(stage.parents[1] / vectors).parent.mkdir(parents=True, exist_ok=True)
shutil.copy2(root.parents[1] / vectors, stage.parents[1] / vectors)
manifest = json.loads((root / "nsh.json").read_text())
# The desktop bundle transition must not create a new mobile sandbox.
manifest.pop("dataDir", None)
manifest["id"] = "org.openvandra.preview"
manifest["name"] = "Vandra NSH"
manifest["version"] = "0.0.0"
manifest["build"] = 1
manifest["dependencies"]["vandra-keychain"]["path"] = str(root / "ext/vandra-keychain")
manifest["dependencies"]["vandra-mobile"]["path"] = str(root / "ext/vandra-mobile")
manifest["capabilities"]["network"]["hosts"] = ["*"]
manifest["capabilities"]["clipboard"] = True
# Only a Mac notifies: a phone is not to ask for what it does not use.
manifest["capabilities"].pop("notifications")
manifest["schemes"] = ["vandra"]
# A restored identity would be a second device with the same key. Nodes on
# this network are found and reached over http; the client keeps it to this
# device and local IP addresses (plain-http.ts).
manifest["android"] = {"allowBackup": False, "usesCleartextTraffic": True}
manifest.pop("macos", None)
manifest.pop("ios", None)
(stage / "nsh.json").write_text(json.dumps(manifest, indent=2) + "\n")
(stage / ".nsh").mkdir(exist_ok=True)
fixtures = ["node.json", "relay.json", "phone.test.ts"]
for name in fixtures:
    source = root / ".nsh" / name
    if source.exists():
        shutil.copy2(source, stage / ".nsh" / name)
environment["CARGO_TARGET_DIR"] = str(root / "target")
if arguments[0] != "check":
    arguments += ["--target", "android"]
try:
    code = subprocess.call(["nsh", *arguments], cwd=stage, env=environment)
    if code == 0 and arguments[0] == "package":
        code = subprocess.call([sys.executable, str(root / "prepare-nsh-base.py"), "--built", str(stage)])
    raise SystemExit(code)
finally:
    for name in fixtures:
        (stage / ".nsh" / name).unlink(missing_ok=True)
