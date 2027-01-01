"""Check native job selection without creating any commits."""

from pathlib import Path
import os
import runpy
import subprocess
import unittest
from unittest.mock import patch

classify = runpy.run_path(str(Path(__file__).with_name("ci-scope.py")))["classify"]


def delta(path, status=b"M"):
    return b":100644 100644 a b " + status + b"\0" + path + b"\0"


class Scope(unittest.TestCase):
    def jobs(self, *responses, event="pull_request", base="base"):
        with patch.dict(os.environ, GITHUB_EVENT_NAME=event, BASE=base, TIP="tip"), \
                patch.object(subprocess, "check_output", side_effect=responses):
            return classify()

    def classify(self, *responses, **env):
        scope, _, _, native = self.jobs(*responses, **env)
        return scope, native

    def test_terminal_and_docs(self):
        terminal = delta(b"internal/app/terminal.go")
        native = delta(b"apps/nsh/App.tsx")
        docs = delta(b"README.md")
        self.assertEqual(self.jobs(b"tip", terminal, event="push"), ("full", True, False, "skip"))
        self.assertEqual(self.jobs(b"tip", native, event="push"), ("full", False, False, "run"))
        self.assertEqual(self.jobs(b"tip", native + terminal, event="push"), ("full", True, False, "run"))
        self.assertEqual(self.jobs(b"base tip", b"common", docs, docs), ("docs", False, False, "skip"))
        self.assertEqual(self.jobs(event="workflow_dispatch"), ("full", True, True, "run"))

    def test_macos_shell(self):
        for path in (b"apps/macos/Package.swift", b".github/workflows/platforms.yml"):
            with self.subTest(path=path):
                self.assertEqual(self.jobs(b"tip", delta(path), event="push"),
                                 ("full", False, True, "skip"))

    def test_pr(self):
        for path in (b"apps/nsh/App.tsx", b"packages/app/src/live.ts",
                     b"apps/nsh/nsh.json", b"apps/nsh/nsh.lock", b"apps/nsh/ext/a.rs",
                     b"packages/app/package.json"):
            with self.subTest(path=path):
                self.assertEqual(self.classify(b"base tip", b"common", delta(path),
                                               delta(b"README.md")), ("full", "run"))
        self.assertEqual(self.classify(b"base tip", b"common", delta(b"README.md"),
                                       delta(b"README.md")), ("docs", "skip"))
        self.assertEqual(self.classify(b"base tip", b"common", delta(b"README.md"),
                                       delta(b"apps/nsh/old\nname", b"D")), ("full", "run"))

    def test_native_ci_inputs(self):
        for path in (b".github/workflows/ci.yml", b"scripts/ci-scope.py",
                     b"scripts/ci-nsh-gtk.sh", b"scripts/ci-nsh-install.sh", b"scripts/ci-nsh-lock.py"):
            with self.subTest(path=path):
                self.assertEqual(self.classify(b"base tip", b"common", delta(path),
                                               delta(path)), ("full", "run"))

    def test_unrelated(self):
        for path in (b"apps/web/src/shared/messages.ts", b"apps/web/package.json",
                     b"cmd/vandra/main.go", b"apps/nsh/fixture/main.go", b"go.mod",
                     b"test/nsh/helper.go", b"packages/other/src/index.ts",
                     b"pnpm-lock.yaml", b"new/path"):
            with self.subTest(path=path):
                self.assertEqual(self.classify(b"base tip", b"common", delta(path),
                                               delta(path)), ("full", "skip"))
        mixed = delta(b"apps/web/page.ts") + delta(b"packages/app/src/index.ts")
        self.assertEqual(self.classify(b"tip", mixed, event="push"), ("full", "run"))
        self.assertEqual(self.classify(event="workflow_dispatch"), ("full", "run"))

    def test_push(self):
        self.assertEqual(self.classify(b"tip", delta(b"apps/windows/main.cs"), event="push"),
                         ("full", "skip"))
        self.assertEqual(self.classify(b"tip", delta(b"apps/nsh/nsh.lock"), event="push"),
                         ("full", "run"))
        self.assertEqual(self.classify(b"tip", event="push", base="0" * 40), ("full", "run"))

    def test_empty_side_still_checks_other_tree(self):
        terminal = delta(b"internal/app/terminal.go")
        for pair in [(b"", terminal), (terminal, b"")]:
            self.assertEqual(self.jobs(b"base tip", b"common", *pair), ("full", True, False, "run"))

    def test_uncertain(self):
        for values in [(b"wrong",), (b"base tip", b"a b"), (b"base tip", b"common", b"bad"),
                       (b"base tip", b"common", b"", delta(b"README.md")),
                       (subprocess.CalledProcessError(1, "git"),)]:
            self.assertEqual(self.classify(*values), ("full", "run"))


if __name__ == "__main__":
    unittest.main()
