# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

DPU = Path(__file__).resolve().parents[2]

class ScoutBuild(unittest.TestCase):
    def test_guest_build_uses_pinned_source_and_only_scout(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            script = root / 'build-scout.sh'
            shutil.copy2(DPU / 'build/build-scout.sh', script)
            digest = hashlib.sha256(b'fixture').hexdigest()
            (root / 'scout-toolchain.env').write_text(
                f'RUST_VERSION=1.97.1\nRUST_SHA256={digest}\nPROTOC_VERSION=3.15.8\nPROTOC_SHA256={digest}\n')
            commands = root / 'bin'
            commands.mkdir()
            stub = commands / 'stub'
            stub.write_text('''#!/usr/bin/env python3
import json, os, pathlib, sys
name=pathlib.Path(sys.argv[0]).name
args=sys.argv[1:]
with open(os.environ['CALLS'],'a') as log: log.write(json.dumps([name,*args])+'\\n')
if name=='uname': print('aarch64')
elif name=='curl': pathlib.Path(args[args.index('-o')+1]).write_bytes(b'fixture')
elif name=='tar':
 root=pathlib.Path(args[args.index('-C')+1]); target=root/'rust-1.97.1-aarch64-unknown-linux-gnu'
 target.mkdir(); p=target/'install.sh'; p.write_text('#!/bin/sh\\nexit 0\\n'); p.chmod(0o755)
elif name=='git' and args[0]=='init': pathlib.Path(args[1]).mkdir()
elif name=='cargo':
 if os.environ.get('FAIL_CARGO'): sys.exit(9)
 p=pathlib.Path(os.environ['CARGO_TARGET_DIR'])/'aarch64-unknown-linux-gnu/release/forge-scout'
 p.parent.mkdir(parents=True); p.write_text('scout'); p.chmod(0o755)
elif name=='readelf': print('Machine: AArch64')
''')
            stub.chmod(0o755)
            for name in ('uname','apt-get','curl','tar','unzip','git','cargo','strip','readelf'):
                (commands/name).symlink_to(stub)
            revision = root/'revision'
            revision.write_text('a'*40+'\n')
            output=root/'forge-scout'
            log=root/'calls'
            env={**os.environ,'PATH':str(commands)+':'+os.environ['PATH'],'CALLS':str(log)}
            result=subprocess.run(['bash',str(script),str(revision),str(output)],env=env,capture_output=True,text=True)
            self.assertEqual(result.returncode,0,result.stderr)
            self.assertEqual(output.read_text(),'scout')
            calls=[json.loads(line) for line in log.read_text().splitlines()]
            cargo=[c for c in calls if c[0]=='cargo']
            self.assertEqual(cargo,[['cargo','build','--locked','--release','--target','aarch64-unknown-linux-gnu','--bin','forge-scout']])
            fetch=next(c for c in calls if 'fetch' in c)
            self.assertEqual(fetch[-1],'a'*40)
            work=Path(next(c for c in calls if c[0]=='tar')[-1])
            self.assertFalse(work.exists())
            output.unlink()
            failed=subprocess.run(['bash',str(script),str(revision),str(output)],env={**env,'FAIL_CARGO':'1'},capture_output=True)
            self.assertNotEqual(failed.returncode,0)
            self.assertFalse(output.exists())
            log.unlink()
            revision.write_text('main\n')
            failed=subprocess.run(['bash',str(script),str(revision),str(output)],env=env,capture_output=True)
            self.assertNotEqual(failed.returncode,0)
            self.assertFalse(log.exists())

if __name__=='__main__': unittest.main()
