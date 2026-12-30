"""Exercise a packaged desktop upgrade with a disposable local Node."""

import argparse
import hashlib
from pathlib import Path
import plistlib
import socket
import subprocess
import tempfile
import time


def fingerprint(state):
    return [hashlib.sha256((state / name).read_bytes()).digest()
            for name in ("identity.json", "app-device.json")]


def exercise(home, app, helper):
    support = home / "Library/Application Support"
    state = support / "vandra"
    storage = support / "org.openvandra.vandra/storage.json"
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
    env = dict(HOME=str(home), TMPDIR=str(home), PATH="/usr/bin:/bin", SHELL="/bin/sh",
               VANDRA_LISTEN=address, VANDRA_AGENTS="fake", VANDRA_SCRATCH=str(home / "scratch"))

    def ready():
        return subprocess.run([helper, "app-key", "--dir", state], env=env, timeout=5,
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0

    def launch(expected, stop_external=False):
        desktop = subprocess.Popen([app / "Contents/MacOS/Vandra"], env=env,
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                assert desktop.poll() is None, "Desktop exited during startup"
                if storage.exists() and "Synthetic Desktop" in storage.read_text():
                    break
                time.sleep(0.2)
            else:
                raise RuntimeError("Desktop did not restore the local Network")
            if stop_external:
                server.communicate(b"stop\n", timeout=15)
                deadline = time.monotonic() + 25
                while not ready():
                    if desktop.poll() is not None or time.monotonic() > deadline:
                        raise RuntimeError("Desktop did not recover after the external Node exited")
                    time.sleep(0.2)
            assert fingerprint(state) == expected, "Node or app device changed"
            assert not (storage.parent / "identity/primary.json").exists()
            assert not (storage.parent / "node").exists()
        finally:
            desktop.terminate()
            desktop.wait(timeout=15)

    server = subprocess.Popen(
        [helper, "node", "--dir", state, "--agents", "fake", "--listen", address,
         "--network-name", "Synthetic Desktop", "--stdin-tether", "--invite=false",
         "--lan=false", "--exit=false", "--log", home / "old.log"],
        env=env, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.monotonic() + 20
        while not ready():
            if server.poll() is not None or time.monotonic() > deadline:
                raise RuntimeError("Test Node failed to start")
            time.sleep(0.2)
        expected = fingerprint(state)
        launch(expected)
        assert server.poll() is None and ready(), "Desktop stopped the external Node"
        storage.unlink()
        launch(expected, stop_external=True)
    finally:
        if server.poll() is None:
            server.communicate(b"stop\n", timeout=15)
    deadline = time.monotonic() + 15
    while ready():
        if time.monotonic() > deadline:
            raise RuntimeError("Desktop left its tethered Node running")
        time.sleep(0.2)
    storage.unlink()
    launch(expected)
    print("Desktop reused the app device with both a running and a stopped Node")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("app", type=Path)
    parser.add_argument("--previous-helper", type=Path)
    args = parser.parse_args()
    app = args.app.resolve()
    info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
    assert info["CFBundleIdentifier"] == "org.openvandra.vandra"
    assert info["CFBundleExecutable"] == "Vandra"
    # Keep the Unix socket address below the platform limit.
    with tempfile.TemporaryDirectory(dir="/tmp") as directory:
        exercise(Path(directory), app, args.previous_helper or app / "Contents/Helpers/vandra")
