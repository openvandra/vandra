import os
from pathlib import Path
import shutil
import subprocess
import tempfile

source = Path(__file__).resolve().parent
with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    env = dict(os.environ, GITHUB_REF_TYPE="branch", GITHUB_REF="refs/heads/fixture", DEFAULT_BRANCH="main", GIT_AUTHOR_NAME="Fixture", GIT_COMMITTER_NAME="Fixture",
               GIT_AUTHOR_EMAIL="fixture@example.invalid", GIT_COMMITTER_EMAIL="fixture@example.invalid")

    def git(*args):
        return subprocess.check_output(["git", *args], cwd=root, env=env, text=True).strip()

    git("init", "-q")
    (root / ".gitignore").write_text("/" + "do" + "cs\n")
    git("add", ".gitignore")
    git("commit", "-qm", "initial")
    base = git("rev-parse", "HEAD")
    git("commit", "--allow-empty", "-qm", "increment")
    tip = git("rev-parse", "HEAD")
    (root / "scripts").mkdir()
    for name in ("check-private.sh", "check-private-range.sh"):
        shutil.copy2(source / name, root / "scripts" / name)

    def check(label, before, after, success):
        result = subprocess.run(["bash", "scripts/check-private-range.sh"], cwd=root,
                                env=dict(env, BASE=before, TIP=after), text=True,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        print(label, result.returncode, result.stdout, flush=True)
        assert (result.returncode == 0) == success, label

    check("increment and PR", base, tip, True)
    check("first push", "0" * 40, tip, True)
    check("rewritten unavailable tip", "1" * 40, tip, True)
    git("update-ref", "refs/remotes/origin/main", base)
    check("trusted first push", "0" * 40, tip, True)
    check("trusted rewritten tip", "1" * 40, tip, True)
    check("invalid current tip", base, "2" * 40, False)
    (root / ".git" / "shallow").write_text(base + "\n")
    check("shallow history", base, tip, False)
    (root / ".git" / "shallow").unlink()
    git("commit", "--allow-empty", "-qm", "VANDRA-" + "PRIVATE")
    bad = git("rev-parse", "HEAD")
    check("increment rejection", tip, bad, False)
    check("fallback rejection", "1" * 40, bad, False)
    print("9 guard scenarios passed")
