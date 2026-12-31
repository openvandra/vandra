"""Exercise a packaged desktop upgrade with a disposable local Node."""

import argparse
import hashlib
import json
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
    with socket.socket() as listener, socket.socket() as other:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
        other.bind(("127.0.0.1", 0))
        configured = f"127.0.0.1:{other.getsockname()[1]}"
    env = dict(HOME=str(home), TMPDIR=str(home), PATH="/usr/bin:/bin", SHELL="/bin/sh",
               VANDRA_LISTEN=configured, VANDRA_AGENTS="fake", VANDRA_SCRATCH=str(home / "scratch"))

    def ready():
        return subprocess.run([helper, "app-key", "--dir", state], env=env, timeout=5,
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0

    def wait_connected(desktop, since):
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            assert desktop.poll() is None, "Desktop exited before authentication"
            try:
                with socket.socket(socket.AF_UNIX) as control:
                    control.settimeout(2)
                    control.connect(str(state / "control.sock"))
                    control.sendall(b"devices\n")
                    with control.makefile("rb") as stream:
                        devices = json.loads(stream.readline(65536))
                if any(d.get("app") and d.get("last_seen_ms", 0) >= since for d in devices):
                    return
            except (FileNotFoundError, ConnectionError, TimeoutError):
                pass
            time.sleep(0.2)
        raise RuntimeError("Node did not authenticate the desktop app device")

    def launch(expected, stop_external=False):
        since = time.time_ns() // 1_000_000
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
            wait_connected(desktop, since)
            if stop_external:
                since = time.time_ns() // 1_000_000
                server.communicate(b"stop\n", timeout=15)
                deadline = time.monotonic() + 25
                while not ready():
                    if desktop.poll() is not None or time.monotonic() > deadline:
                        raise RuntimeError("Desktop did not recover after the external Node exited")
                    time.sleep(0.2)
                wait_connected(desktop, since)
                with socket.create_connection(("127.0.0.1", int(address.split(":")[1])), timeout=2):
                    pass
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
        root = Path(directory)
        exercise(root, app, args.previous_helper or app / "Contents/Helpers/vandra")
        for name in ("Vandra.app", "next.app"):
            subprocess.run(["ditto", app, root / name], check=True)
        source = Path(__file__).parent / "ext/vandra-keychain/src/upgrade.rs"
        probe = root / "upgrade-test"
        subprocess.run(["rustc", "--edition=2024", "--test", source, "-o", probe], check=True)
        subprocess.run([probe, "--ignored", "--exact", "replacement_is_checked_again_after_exit"],
                       env={"VANDRA_UPGRADE_FIXTURE": directory, "PATH": "/usr/bin:/bin"},
                       check=True, timeout=40)
