#!/usr/bin/env python3
"""Build the same client with an iOS-only capability manifest."""
import fcntl
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import sys

arguments = sys.argv[1:]
headless = "--headless" in arguments
if headless:
    arguments.remove("--headless")
    if not arguments or arguments[0] != "test":
        raise SystemExit("--headless is only for tests")
if not arguments or arguments[0] not in {"test", "run", "package", "check"}:
    raise SystemExit("Usage: python3 ios.py test|run|package|check [arguments]")
if any(arg.startswith("--target=") for arg in arguments):
    raise SystemExit("Pass the iOS target as --target ios or --target ios-simulator")
if headless and "--target" in arguments:
    raise SystemExit("--headless cannot select a native target")
if "--target" in arguments:
    index = arguments.index("--target")
    if index + 1 == len(arguments) or arguments[index + 1] not in {"ios", "ios-simulator"}:
        raise SystemExit("This launcher only supports iOS targets")

root = Path(__file__).resolve().parent
if subprocess.call([sys.executable, str(root / "prepare-nsh-base.py")]):
    raise SystemExit(1)
stage = root / ".nsh/ios/apps/nsh"
stage.mkdir(parents=True, exist_ok=True)
lock = (root / ".nsh/ios-stage.lock").open("w")
try:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
except BlockingIOError:
    raise SystemExit("Another iOS staging command is running")
# nsh has one capability manifest per project, with no platform override.
# Stage sources so broader iOS access never changes the desktop manifest.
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
if manifest["id"] == "org.openvandra.vandra":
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
link_hosts = os.environ.get("VANDRA_NATIVE_LINK_HOSTS", "").split(",")
link_hosts = [host.strip() for host in link_hosts if host.strip()]
if len(link_hosts) > 8 or any(len(host) > 253 or not re.fullmatch(r"[a-z0-9]+(?:[.-][a-z0-9]+)*\.[a-z]{2,}", host) for host in link_hosts):
    raise SystemExit("VANDRA_NATIVE_LINK_HOSTS must list at most eight lower-case domain names")
if link_hosts:
    manifest["links"] = [{"host": host, "paths": ["/"]} for host in link_hosts]
manifest["ios"] = {"infoPlist": {
    "NSBonjourServices": ["_vandra._tcp"],
    "NSCameraUsageDescription": "Scan the pairing QR code of the Vandra Node you choose.",
    # Dictation asks for the microphone; without its own purpose iOS shows nsh's.
    "NSMicrophoneUsageDescription": manifest["ios"]["infoPlist"]["NSMicrophoneUsageDescription"],
    "NSLocalNetworkUsageDescription": "Connect to the Vandra Node you choose on your local network.",
    "NSAppTransportSecurity": {"NSAllowsLocalNetworking": True},
}}
if os.environ.get("VANDRA_NSH_SIMULATOR_PROBE") == "1":
    manifest["id"] = "org.openvandra.preview.simulator-test"
    manifest["name"] = "Vandra Simulator Test"
if os.environ.get("VANDRA_NSH_IDENTITY_PROBE") == "1":
    manifest["id"] = "org.openvandra.preview.identity-test"
    manifest["name"] = "Vandra Identity Test"
# Device profiles supply the app's team-prefixed default Keychain group.
# Simulator packages have no profile, so give each bundle its own group.
device_package = arguments[0] == "package" and "--target" in arguments and arguments[arguments.index("--target") + 1] == "ios"
if not device_package and os.environ.get("VANDRA_NSH_IDENTITY_PROBE") == "1":
    manifest["ios"]["entitlements"] = {"keychain-access-groups": [manifest["id"]]}
(stage / "nsh.json").write_text(json.dumps(manifest, indent=2) + "\n")
(stage / ".nsh").mkdir(exist_ok=True)
fixtures = ["simulator.json", "node2.json", "node.json", "relay.json", "node.test.ts", "node-reopen.test.ts", "relay.test.ts", "phone.test.ts", "links.test.ts"]
for name in fixtures:
    source = root / ".nsh" / name
    if source.exists():
        shutil.copy2(source, stage / ".nsh" / name)
environment = dict(os.environ, DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer", CARGO_TARGET_DIR=str(root / "target"))
if not headless and "--target" not in arguments and arguments[0] != "check":
    arguments += ["--target", "ios-simulator" if arguments[0] == "package" else "ios"]
try:
    code = subprocess.call(["nsh", *arguments], cwd=stage, env=environment)
    if code == 0 and arguments[0] == "package":
        code = subprocess.call([sys.executable, str(root / "prepare-nsh-base.py"), "--built", str(stage)])
    raise SystemExit(code)
finally:
    for name in fixtures:
        (stage / ".nsh" / name).unlink(missing_ok=True)
