"""Require an immutable public library resolution before starting native CI."""

import json
from pathlib import Path
import re

app = Path("apps/nsh")
spec = json.loads((app / "nsh.json").read_text())["dependencies"]["agentui-nsh"]
packages = json.loads((app / "nsh.lock").read_text())["packages"]
library = [p for p in packages if p["name"] == "agentui-nsh"]
repo = "openvandra/agentui-nsh"
if len(library) != 1 or spec.get("github") != repo or "path" in spec:
    raise SystemExit("Resolve the public agentui-nsh release and commit the resulting nsh.lock.")
entry = library[0]
commit = entry.get("commit", "")
if not re.fullmatch("[0-9a-f]{40}", commit) or commit == "0" * 40:
    raise SystemExit("Expected a full agentui-nsh commit in nsh.lock.")
if "rev" in spec:
    if spec["rev"] != commit or "tag" in spec:
        raise SystemExit("The manifest must select the locked commit.")
    ref = "rev=" + commit
else:
    tag = spec.get("tag")
    if not tag or tag != entry.get("version") or spec.get("version") != "=" + tag:
        raise SystemExit("Resolve the exact release version before changing the commit pin.")
    ref = "tag=" + tag
if entry.get("source") != f"git+https://github.com/{repo}?{ref}" or "path" in entry:
    raise SystemExit("The agentui-nsh source does not match the manifest.")
print("Using agentui-nsh at", commit)
