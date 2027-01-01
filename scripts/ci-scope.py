"""Select documentation, native, terminal and macOS shell checks from verified changes."""

import os
import subprocess


def git(*args):
    return subprocess.check_output(["git", *args])


def terminal_path(path):
    directory, _, name = path.rpartition(b"/")
    return (
        (directory == b"internal/app" and b"terminal" in name and name.endswith(b".go"))
        or path.startswith(b"internal/app/internal/agentprocess/")
        or path in {
            b"internal/app/app.go",
            b"internal/app/manage.go",
            b"go.mod",
            b"go.sum",
            b".github/workflows/terminal.yml",
        }
    )


def macos_shell_path(path):
    # The Swift package builds from its own directory alone.
    return path.startswith(b"apps/macos/") or path in {
        b"scripts/ci-scope.py",
        b".github/workflows/ci.yml",
        b".github/workflows/platforms.yml",
    }


def documentation(path):
    # Manuals are build inputs, and some fixtures are Markdown.
    return (b"/" not in path and path.endswith(b".md")) or path in {
        b".github/pull_request_template.md",
        b"apps/relay-worker/README.md",
        b"deploy/exit/README.md",
        b"examples/agent-plugin/README.md",
        b"internal/admission/README.md",
        b"internal/app/browser/CLIPBOARD.md",
        b"internal/app/internal/uri/LINKS.md",
        b"internal/router/README.md",
        b"scripts/secret-scan.md",
    }


def native_input(path):
    # The Node and browser have their own jobs. The native consumer owns
    # its manifest, commit lock and platform extensions under apps/nsh.
    if path.endswith((b".go", b"/go.mod", b"/go.sum")):
        return False
    return path.startswith((b"apps/nsh/", b"packages/app/")) or path in {
        b".github/workflows/ci.yml",
        b"scripts/ci-scope.py",
        b"scripts/ci-nsh-gtk.sh",
        b"scripts/ci-nsh-install.sh",
        b"scripts/ci-nsh-lock.py",
    }


def select_jobs():
    event = os.environ["GITHUB_EVENT_NAME"]
    base, tip = os.environ["BASE"], os.environ["TIP"]
    if event == "pull_request":
        if git("show", "-s", "--format=%P", "HEAD").decode().split() != [base, tip]:
            return "full", True, True, "run"
        ancestors = git("merge-base", "--all", base, tip).split()
        if len(ancestors) != 1:
            return "full", True, True, "run"
        # Cover both the submitted changes and the actual merge tree.
        comparisons = [(ancestors[0].decode(), tip), (base, "HEAD")]
    elif event == "push" and base.strip("0") and git("rev-parse", "HEAD").decode().strip() == tip:
        comparisons = [(base, tip)]
    else:
        return "full", True, True, "run"

    docs = event == "pull_request"
    conpty = shell = native = False
    for revisions in comparisons:
        # Keep both sides of renames and handle paths containing newlines.
        raw = git("diff", "--raw", "-z", "--no-renames", "--ignore-submodules=none",
                  *revisions, "--")
        if not raw:
            docs = False
            native = True
            continue
        fields = raw.split(b"\0")
        if fields.pop() or len(fields) % 2:
            return "full", True, True, "run"
        for metadata, path in zip(fields[::2], fields[1::2]):
            old, new, _, _, status = metadata.removeprefix(b":").split()
            # A later path may still require ConPTY after docs is ruled out.
            if (native_input(path) or not path or {old, new} - {b"000000", b"100644", b"100755"}
                    or status not in (b"A", b"M", b"D")):
                native = True
            if terminal_path(path):
                conpty = True
            if macos_shell_path(path):
                shell = True
            if ({old, new} - {b"000000", b"100644"} or status not in (b"A", b"M", b"D")
                    or not documentation(path)):
                docs = False
    return ("docs" if docs else "full"), conpty, shell, ("run" if native else "skip")


def classify():
    try:
        return select_jobs()
    except (KeyError, ValueError, OSError, subprocess.CalledProcessError):
        return "full", True, True, "run"


if __name__ == "__main__":
    scope, conpty, shell, native = classify()
    print("scope=" + scope)
    print("conpty=" + ("true" if conpty else "false"))
    print("macos_shell=" + ("true" if shell else "false"))
    print("nsh=" + native)
