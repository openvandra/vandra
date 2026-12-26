#!/usr/bin/env python3
"""Run frame-bound handshake tests and require all three cases to pass."""

import json
import subprocess
import sys

REQUIRED = {
    "TestFrameBoundDefaultClient",
    "TestFrameBoundRemote/member",
    "TestFrameBoundRemote/guest",
}


def main() -> int:
    proc = subprocess.Popen(
        [
            "go",
            "test",
            "-race",
            "-count=1",
            "-json",
            "-run",
            "^TestFrameBound",
            "./internal/app",
        ],
        stdout=subprocess.PIPE,
        text=True,
    )
    assert proc.stdout is not None
    passed: set[str] = set()
    failed: set[str] = set()
    skipped: set[str] = set()
    for line in proc.stdout:
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            sys.stdout.write(line)
            continue
        out = ev.get("Output")
        if out:
            sys.stdout.write(out)
        test = ev.get("Test")
        action = ev.get("Action")
        if test in REQUIRED:
            if action == "pass":
                passed.add(test)
            elif action == "fail":
                failed.add(test)
            elif action == "skip":
                skipped.add(test)
    rc = proc.wait()

    errors = []
    if failed:
        errors.append("failed: " + ", ".join(sorted(failed)))
    if skipped:
        errors.append("skipped: " + ", ".join(sorted(skipped)))
    missing = sorted(REQUIRED - passed - failed - skipped)
    if missing:
        errors.append("missing PASS: " + ", ".join(missing))
    if errors:
        print("test-handshake: " + "; ".join(errors), file=sys.stderr)
        return rc or 1
    return rc


if __name__ == "__main__":
    sys.exit(main())
