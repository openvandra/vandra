import json
import os
import pathlib
import signal
import shutil
import subprocess
import sys
import time

source = pathlib.Path(__file__).resolve().parent
root = source.parent
out = root / '.nsh/parity'
out.mkdir(parents=True, exist_ok=True)
capture = (source / 'core.check.ts').read_text()
capture = capture.replace('../ParityProbe.tsx', '../../ParityProbe.tsx')
capture = capture.replace('../.nsh/node.json', '../node.json')
(out / 'core.test.ts').write_text(capture)
(out / 'stop').unlink(missing_ok=True)
(root / '.nsh/node.json').unlink(missing_ok=True)
previous = out / 'result.json'
if previous.exists() and any(out.glob('native-*.png')):
    archive = out / 'runs' / str(time.time_ns())
    archive.mkdir(parents=True)
    for pattern in ('native-*.png', 'web-*.png', 'web-*.json', '*-run.log', 'result.json'):
        for path in out.glob(pattern):
            path.rename(archive / path.name)
    for old in sorted(archive.parent.iterdir())[:-3]:
        shutil.rmtree(old)
for pattern in ('native-*.png', 'web-*.png', 'web-*.json', '*-run.log'):
    for path in out.glob(pattern):
        path.unlink()
(out / 'result.json').write_text('{}')


def run(command, name, timeout):
    with (out / f'{name}-run.log').open('w') as log:
        process = subprocess.Popen(command, cwd=root, stdout=log,
                                   stderr=subprocess.STDOUT, start_new_session=True)
        try:
            return process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            os.killpg(process.pid, signal.SIGTERM)
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait()
            return 124


results = {}
server = subprocess.Popen(['python3', str(source / 'serve.py')], cwd=root)
try:
    for _ in range(300):
        if (root / '.nsh/node.json').exists():
            break
        if server.poll() is not None:
            raise RuntimeError('Synthetic fixture exited before becoming ready')
        time.sleep(.1)
    else:
        raise RuntimeError('Synthetic fixture did not become ready in 30 seconds')
    commands = [
        ([str(root.parents[2] / 'agentui-nsh/scripts/native.sh'), 'nsh', 'test',
          '.nsh/parity/core.test.ts', '--target', 'macos'], 'native', 180),
        (['node', str(source / 'web.mjs')], 'web', 180),
    ]
    for command, name, timeout in commands:
        results[name] = run(command, name, timeout)
        print(name, results[name], flush=True)
finally:
    (out / 'stop').touch()
    server.wait(timeout=30)
    (out / 'result.json').write_text(json.dumps(results, indent=2))

sys.exit(1 if any(results.values()) else 0)
