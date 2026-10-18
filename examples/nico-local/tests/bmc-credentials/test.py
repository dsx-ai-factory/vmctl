# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run the actual seeder with a fake Kubernetes transport, then execute its job."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile

root = Path(sys.argv[1])
with tempfile.TemporaryDirectory() as temp:
    work = Path(temp)
    kube = work / 'kubectl'
    kube.write_text('''#!/usr/bin/env python3
import os, sys
from pathlib import Path
a=sys.argv[1:]
if 'delete' in a or 'wait' in a: pass
elif 'vaultroottoken' in a: print('dGVzdA==')
elif 'exec' in a:
 sys.stdin.read(); print('{"data":{"certificate":"test","private_key":"test","issuing_ca":"test"}}')
elif 'create' in a: print('{}')
elif 'apply' in a:
 s=sys.stdin.read()
 if 'kind: Job' in s: Path(os.environ['JOB']).write_text(s)
elif 'service' in a: print('192.0.2.1')
else: raise SystemExit('unexpected kubectl call')
''')
    kube.chmod(0o755)
    cli = work / 'cli'
    cli.write_text('''#!/usr/bin/env python3
import json, os, sys
with open(os.environ['CALLS'], 'a') as f: f.write(json.dumps(sys.argv[1:])+'\\n')
''')
    cli.chmod(0o755)
    env = dict(os.environ, KUBECTL_BIN=str(kube), NICO_LOCAL_REGISTRY_ENDPOINT='test.invalid',
               JOB=str(work / 'job'), CALLS=str(work / 'calls'))
    import json
    for count in (0, 2, 8):
        env['NICO_LOCAL_MOCK_DPU_COUNT'] = str(count)
        subprocess.run(['bash', str(root / 'library/nico/lab/build/seed-credentials.sh')], env=env, check=True, stdout=subprocess.DEVNULL)
        job = (work / 'job').read_text()
        script = job.split('            - |\n', 1)[1].split('          env:', 1)[0]
        script = '\n'.join(line[14:] for line in script.splitlines())
        script = script.replace('/opt/carbide/nico-admin-cli', str(cli))
        (work / 'calls').write_text('')
        jobenv = dict(env, BMC_ROOT='rotated', HOST_UEFI='uefi', DPU_UEFI='uefi', HOST_FACTORY='factory_password', DPU_FACTORY='0penBmc')
        subprocess.run(['sh', '-eu', '-c', script], env=jobenv, check=True)
        calls = [json.loads(line) for line in (work / 'calls').read_text().splitlines()]
        devices = [call for call in calls if '--kind=bmc-root' in call]
        assert len(devices) == count, (count, devices)
        for number, call in enumerate(devices, 1):
            assert '--username=root' in call and '--password=0penBmc' in call
            assert f'--mac-address=02:00:00:{number:02d}:00:01' in call
    print('BMC credential seeding: default, two-DPU and eight-DPU cases passed')
