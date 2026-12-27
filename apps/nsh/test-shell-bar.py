#!/usr/bin/env python3
"""The iPhone Duo's bar on a booted Duo simulator, under a full-screen page."""
import argparse
import os
from pathlib import Path
import plistlib
import subprocess
import tempfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("device", help="The UDID of a booted iPhone Duo simulator, iOS 27.1 or later")
device = parser.parse_args().device

ROOT = Path(__file__).resolve().parent
BUNDLE = "org.openvandra.preview.shell-bar-test"
ENV = dict(os.environ, DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer")


def run(*command, check=True, **options):
    return subprocess.run(["xcrun", *map(str, command)], env=ENV, check=check, timeout=300, **options)


with tempfile.TemporaryDirectory(prefix="vandra-shell-bar-") as directory:
    app = Path(directory) / "ShellBar.app"
    app.mkdir()
    sources = [ROOT / "ext/vandra-mobile/src" / name for name in ("ShellBar.swift", "BarShows.swift", "BarIcons.swift")]
    run("--sdk", "iphonesimulator", "swiftc", "-swift-version", "5", "-parse-as-library",
        "-target", "arm64-apple-ios27.1-simulator", *sources, ROOT / "test/shell-bar.swift", "-o", app / "ShellBar")
    (app / "Info.plist").write_bytes(plistlib.dumps({
        "CFBundleIdentifier": BUNDLE,
        "CFBundleExecutable": "ShellBar",
        "CFBundlePackageType": "APPL",
        "CFBundleVersion": "1",
        "CFBundleShortVersionString": "1",
        "MinimumOSVersion": "27.1",
        "UIDeviceFamily": [1],
        # The whole screen, and a scene of its own.
        "UILaunchScreen": {},
        "UIApplicationSceneManifest": {"UIApplicationSupportsMultipleScenes": False},
        "UISupportedInterfaceOrientations": ["UIInterfaceOrientationPortrait", "UIInterfaceOrientationLandscapeLeft"],
    }))
    run("codesign", "--force", "--sign", "-", app)
    run("simctl", "install", device, app)
    try:
        told = run("simctl", "launch", "--console", device, BUNDLE, ROOT / "test/bar-shows.json",
                   check=False, stdout=subprocess.PIPE, text=True).stdout
    finally:
        run("simctl", "uninstall", device, BUNDLE)
print(told, end="")
raise SystemExit(0 if "The bar's place passed" in told else 1)
