#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json, os
from pathlib import Path
import subprocess, tempfile, unittest
import yaml
EXAMPLE = Path(__file__).resolve().parents[2]
SCRIPT = EXAMPLE.parents[1] / 'library/nico/lab/build/configure-static-dpf.sh'
MOCK = '''#!/usr/bin/env python3
import json, os, pathlib, sys
p=pathlib.Path(os.environ['STATE']); a=sys.argv[3:]
if a[0]=='get':
 if a[1]=='dpuflavors': print(p.read_text())
 elif a[1] in ('dpus','dpusets','dpudeployments'): print(os.environ.get('REFERENCES','{"items":[]}') if a[1]=='dpus' else '{"items":[]}')
 else: sys.exit(2)
elif a[0]=='replace':
 x=json.load(sys.stdin); p.write_text(json.dumps({'items':[x]}))
 with open(os.environ['OPS'],'a') as f: f.write('replace\\n')
else: sys.exit(2)
'''
class Selection(unittest.TestCase):
 def test_native_selection_idempotency_and_in_use_refusal(self):
  with tempfile.TemporaryDirectory() as temp:
   p=Path(temp); mock=p/'kubectl'; mock.write_text(MOCK); mock.chmod(0o755)
   spec=yaml.safe_load((EXAMPLE/'flavors/doca-on-v1.yaml').read_text())['spec']
   native=p/'native.json'; native.write_text(json.dumps(spec))
   state=p/'state'; state.write_text(json.dumps({'items':[{'metadata':{'name':'generated'},'spec':dict(spec,ovs={'rawConfigScript':'old'})}]}))
   env=dict(os.environ,NICO_LOCAL_KUBECTL_BIN=str(mock),NICO_LOCAL_NATIVE_DOCA_SPEC=str(native),STATE=str(state),OPS=str(p/'ops'))
   missing = subprocess.run(['bash',str(SCRIPT)],env=dict(env,NICO_LOCAL_NATIVE_DOCA_SPEC=str(p/'missing')),capture_output=True,text=True)
   self.assertNotEqual(missing.returncode,0)
   self.assertIn('Native DOCA flavor spec is required',missing.stderr)
   self.assertFalse((p/'ops').exists())
   for _ in range(2):
    result=subprocess.run(['bash',str(SCRIPT)],env=env,capture_output=True,text=True)
    self.assertEqual(result.returncode,0,result.stderr)
   self.assertEqual(json.loads(state.read_text())['items'][0]['spec'],spec)
   self.assertEqual((p/'ops').read_text(),'replace\n')
   # Even a config-file-only change must not be ignored or rewrite an in-use flavor.
   spec['configFiles'][0]['raw']+='\n# changed\n';native.write_text(json.dumps(spec))
   env['REFERENCES']=json.dumps({'items':[{'spec':{'dpuFlavor':'generated'}}]})
   result=subprocess.run(['bash',str(SCRIPT)],env=env,capture_output=True,text=True)
   self.assertNotEqual(result.returncode,0)
   self.assertIn('referenced by enrolled DPUs',result.stderr)
   self.assertEqual((p/'ops').read_text(),'replace\n')
if __name__=='__main__': unittest.main()
