"""Skip builds only for ordinary documentation files on a verified PR merge."""

import os
import subprocess


def git(*args):
    return subprocess.check_output(["git", *args])


def docs_only():
    base, tip = os.environ["BASE"], os.environ["TIP"]
    if git("show", "-s", "--format=%P", "HEAD").decode().split() != [base, tip]:
        return False
    # Inspect both the submitted changes and the actual merge tree. Do not
    # hide a deletion behind rename detection or split paths on newlines.
    ancestors = git("merge-base", "--all", base, tip).split()
    if len(ancestors) != 1:
        return False
    for revisions in [(ancestors[0].decode(), tip), (base, "HEAD")]:
        raw = git("diff", "--raw", "-z", "--no-renames", "--ignore-submodules=none",
                  *revisions, "--")
        if not raw:
            return False
        fields = raw.split(b"\0")
        if fields.pop() or len(fields) % 2:
            return False
        for metadata, path in zip(fields[::2], fields[1::2]):
            old, new, _, _, status = metadata.removeprefix(b":").split()
            if {old, new} - {b"000000", b"100644"} or status not in (b"A", b"M", b"D"):
                return False
            # Manuals are build inputs, and some fixtures are Markdown.
            if b"/" not in path and path.endswith(b".md"):
                continue
            if path not in {
                b".github/pull_request_template.md",
                b"apps/relay-worker/README.md",
                b"deploy/exit/README.md",
                b"examples/agent-plugin/README.md",
                b"internal/admission/README.md",
                b"internal/app/browser/CLIPBOARD.md",
                b"internal/app/internal/uri/LINKS.md",
                b"internal/router/README.md",
                b"scripts/secret-scan.md",
            }:
                return False
    return True


if __name__ == "__main__":
    try:
        skip = os.environ["GITHUB_EVENT_NAME"] == "pull_request" and docs_only()
    except (KeyError, ValueError, OSError, subprocess.CalledProcessError):
        skip = False
    print("scope=" + ("docs" if skip else "full"))
