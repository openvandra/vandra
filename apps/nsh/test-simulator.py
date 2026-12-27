#!/usr/bin/env python3
"""Packaged iOS probe with two disposable Nodes; run under the native-test lock."""
import argparse
import base64
import http.server
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--seconds", type=int, default=120,
                    help="Probe lifetime after launch (1–300 seconds; default: 120)")
args = parser.parse_args()
if not 1 <= args.seconds <= 300:
    parser.error("--seconds must be between 1 and 300")

ROOT = Path(__file__).resolve().parent
OUT = ROOT / ".nsh/simulator-run"
BUNDLE = "org.openvandra.preview.simulator-test"
OUT.mkdir(parents=True, exist_ok=True)
for name in ("stop", "command.json", "state.json", "ready"):
    (OUT / name).unlink(missing_ok=True)
ENV = dict(os.environ, DEVELOPER_DIR="/Applications/Xcode.app/Contents/Developer",
           VANDRA_NSH_SIMULATOR_PROBE="1")


class Control(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def setup(self):
        super().setup()
        self.connection.settimeout(5)

    def do_POST(self):
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 262144:
                self.send_error(413)
                return
            state = json.loads(self.rfile.read(size))
        except (ValueError, json.JSONDecodeError):
            self.send_error(400)
            return
        pending = OUT / "state.tmp"
        pending.write_text(json.dumps(state))
        pending.replace(OUT / "state.json")
        command = OUT / "command.json"
        if command.exists() and command.stat().st_size > 65536:
            self.send_error(413)
            return
        data = command.read_bytes() if command.exists() else b"{}"
        command.unlink(missing_ok=True)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(data)


def simctl(*args):
    return subprocess.check_output(["xcrun", "simctl", *args], env=ENV, text=True, timeout=30).strip()


with tempfile.TemporaryDirectory(prefix="vandra-simulator-") as name:
    temp = Path(name)
    binary = temp / "node"
    processes = []
    installed = False
    booted = [device["udid"] for devices in json.loads(simctl("list", "devices", "booted", "-j"))["devices"].values() for device in devices if device["state"] == "Booted"]
    if len(booted) != 1:
        raise RuntimeError("Boot exactly one test simulator")
    device = booted[0]
    subprocess.run(["go", "build", "-o", str(binary), "../../test/nsh"], cwd=ROOT, check=True, timeout=120)
    home = temp / "home"
    home.mkdir()
    bins = temp / "bin"
    bins.mkdir()
    (bins / "scutil").write_text("#!/bin/sh\nprintf '%s\\n' 'Synthetic Node'\n")
    (bins / "scutil").chmod(0o755)
    server = http.server.HTTPServer(("127.0.0.1", 0), Control)
    server.timeout = 5
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        nodes = []
        for index in range(2):
            output = temp / f"node{index}.json"
            with (OUT / f"node{index}.log").open("w") as log:
                process = subprocess.Popen(
                    [str(binary), "-dir", str(temp / f"state{index}"),
                     "-output", str(output), "-relay=true",
                     "-web", str(ROOT.parent.parent / "internal/webui/dist")],
                    env={"HOME": str(home), "PATH": f"{bins}:/usr/bin:/bin",
                         "VANDRA_NSH_FIXTURE_DELAY": "200ms"},
                    stdout=subprocess.DEVNULL, stderr=log,
                )
            processes.append(process)
            for _ in range(200):
                if output.exists():
                    break
                if process.poll() is not None:
                    raise RuntimeError("Synthetic Node exited")
                time.sleep(0.1)
            data = json.loads(output.read_text())
            (Path(data["project"]) / "synthetic.png").write_bytes(base64.b64decode(
                "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a7V8AAAAASUVORK5CYII="
            ))
            nodes.append(data)
        fixture = ROOT / ".nsh/simulator.json"
        fixture.write_text(json.dumps({"nodes": nodes, "control": f"http://127.0.0.1:{server.server_port}/"}))
        fixture.chmod(0o600)
        subprocess.run(["python3", "ios.py", "package", "SimulatorProbe.tsx"],
                       cwd=ROOT, env=ENV, check=True, timeout=600)
        package = ROOT / ".nsh/ios/apps/nsh/.nsh/out/Vandra Simulator Test.app"
        simctl("install", device, str(package))
        installed = True
        (OUT / "container").write_text(simctl("get_app_container", device, BUNDLE, "data"))
        simctl("launch", device, BUNDLE)
        (OUT / "ready").write_text("ready")
        deadline = time.monotonic() + args.seconds
        print(f"Disposable simulator probe ready; exits in {args.seconds}s", flush=True)
        while not (OUT / "stop").exists() and time.monotonic() < deadline:
            time.sleep(min(0.5, max(0, deadline - time.monotonic())))
        print("Disposable simulator probe finished; cleaning up", flush=True)
    finally:
        if installed:
            for action in ("terminate", "uninstall"):
                try:
                    subprocess.run(["xcrun", "simctl", action, device, BUNDLE],
                                   env=ENV, stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, timeout=30)
                except subprocess.TimeoutExpired:
                    # Still clean the Nodes if the simulator stops responding.
                    print(f"Simulator {action} timed out", flush=True)
        server.shutdown()
        for process in processes:
            process.send_signal(2)
        for process in processes:
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
        (ROOT / ".nsh/simulator.json").unlink(missing_ok=True)
