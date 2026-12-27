import os, pathlib, subprocess, tempfile, time
root=pathlib.Path(__file__).resolve().parents[1]
out=root/'.nsh/parity'
with tempfile.TemporaryDirectory(prefix='vandra-parity-') as tmp:
 p=pathlib.Path(tmp); (p/'home').mkdir(); (p/'bin').mkdir()
 (p/'bin/scutil').write_text("#!/bin/sh\nprintf '%s\\n' 'Synthetic Node'\n"); (p/'bin/scutil').chmod(0o755)
 subprocess.run(['go','build','-o',str(p/'node'),'../../test/nsh'],cwd=root,check=True)
 with (out/'node.log').open('w') as log:
  proc=subprocess.Popen([str(p/'node'),'-dir',str(p/'state'),'-output',str(root/'.nsh/node.json'),'-web',str(root.parents[1]/'internal/webui/dist'),'-browser-fixture','-provider-fixture'],env={'HOME':str(p/'home'),'PATH':f'{p}/bin:/usr/bin:/bin','VANDRA_NSH_FIXTURE_DELAY':'20ms'},stdout=log,stderr=log)
  try:
   for i in range(3600):
    if (out/'stop').exists() or proc.poll() is not None: break
    time.sleep(1)
  finally:
   proc.send_signal(2); proc.wait(timeout=20)
