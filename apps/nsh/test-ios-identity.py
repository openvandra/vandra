#!/usr/bin/env python3
"""Check a packaged simulator app's dedicated, disposable Keychain items."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time

parser = argparse.ArgumentParser()
parser.add_argument("--built", action="store_true", help="use the already built identity probe")
arguments = parser.parse_args()
root = Path(__file__).resolve().parent
environment = dict(os.environ, DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer", VANDRA_NSH_IDENTITY_PROBE="1", SIMCTL_CHILD_VANDRA_NATIVE_IDENTITY_STORE="keychain")
if not arguments.built:
    subprocess.run(["python3", "ios.py", "package", "IdentityProbe.tsx"], cwd=root, env=environment, check=True)
package = root / ".nsh/ios/apps/nsh/.nsh/out/Vandra Identity Test.app"
bundle = "org.openvandra.preview.identity-test"

def simctl(*arguments):
    return subprocess.check_output(["xcrun", "simctl", *arguments], env=environment, text=True).strip()

simctl("install", "booted", str(package))
container = Path(simctl("get_app_container", "booted", bundle, "data"))
for old in container.rglob("storage.json"):
    old.unlink()
simctl("launch", "booted", bundle)
try:
    result = {}
    for _ in range(150):
        files = list(container.rglob("storage.json"))
        if files:
            result = json.loads(files[0].read_text())
            if "identity-cleaned" in result:
                break
        time.sleep(0.1)
    if result != {"identity-result": "pass", "identity-cleaned": "true"}:
        raise SystemExit(f"Simulator Keychain check failed: {result}")
    print("Simulator Keychain: round trip, corruption/size rejection and deletion passed")
finally:
    simctl("terminate", "booted", bundle)
# Leave a failed probe installed for diagnosing a cleanup failure.
simctl("uninstall", "booted", bundle)
