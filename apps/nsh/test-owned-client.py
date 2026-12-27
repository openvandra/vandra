#!/usr/bin/env python3
"""Run the native client against a real helper with only synthetic state/agents."""
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time

app = Path(__file__).resolve().parent
os.chdir(app)
if subprocess.call([sys.executable, "prepare-nsh-base.py"]):
    raise SystemExit(1)
helper = app / ".nsh/helper/vandra"
key_file = app / ".nsh/owned-key.json"
test_file = app / ".nsh/owned-node.test.ts"
args = sys.argv[1:]
fixed = "--fixed-port" in args
args = [arg for arg in args if arg != "--fixed-port"]
capture = "--capture" in args
args = [arg for arg in args if arg != "--capture"]
with tempfile.TemporaryDirectory(prefix="vn-", dir="/tmp") as home:
    with socket.socket() as reservation:
        reservation.bind(("127.0.0.1", 7979 if fixed else 0))
        port = reservation.getsockname()[1]
    if port == 7878:
        raise RuntimeError("Reserved test port")
    env = {"HOME": home, "PATH": "/usr/bin:/bin"}
    directory = str(Path(home) / "node")
    node = subprocess.Popen([
        str(helper), "node", "--dir", directory, "--listen", f"127.0.0.1:{port}",
        "--scratch", str(Path(home) / "projects"), "--agents", "fake", "--invite=false",
        "--stdin-tether", "--network-name", "Synthetic Network",
    ], env=env, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.monotonic() + 20
        while True:
            if node.poll() is not None:
                raise RuntimeError("Synthetic Node stopped during startup")
            answer = subprocess.run([str(helper), "app-key", "--dir", directory],
                                    env=env, capture_output=True, timeout=3)
            if answer.returncode == 0:
                key_file.write_text(json.dumps(json.loads(answer.stdout)))
                break
            if time.monotonic() >= deadline:
                raise RuntimeError("Synthetic Node did not become ready")
            time.sleep(0.1)
        text = (app / "owned-node.check.ts").read_text()
        if capture:
            text = text.replace("const capture = false", "const capture = true")
        test_file.write_text(text)
        subprocess.run(["nsh", "test", str(test_file), *args], check=True)
    finally:
        node.stdin.close()
        try:
            node.wait(timeout=10)
        except subprocess.TimeoutExpired:
            node.kill()
            node.wait()
        key_file.unlink(missing_ok=True)
        test_file.unlink(missing_ok=True)
