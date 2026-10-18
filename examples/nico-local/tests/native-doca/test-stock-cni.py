#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import hashlib, json, os
from pathlib import Path
import subprocess, tempfile, unittest
EXAMPLE = Path(__file__).resolve().parents[2]
MOCK = '''#!/usr/bin/env python3
import hashlib, io, json, os, sys, tarfile
with open(os.environ['LOG'],'a') as f: f.write(json.dumps(sys.argv[1:])+'\\n')
a=sys.argv[1:]
if a[0]=='pull' or a[0]=='tag': pass
elif a[:2]==['image','inspect']: print(os.environ.get('PLATFORM','linux/arm64'))
elif a[:2]==['image','save']:
 config=b'{"architecture":"arm64","os":"linux"}'
 name=hashlib.sha256(config).hexdigest()+'.json'
 with tarfile.open(fileobj=sys.stdout.buffer, mode='w|') as tar:
  for path,content in [('manifest.json',json.dumps([{'Config':name,'Layers':[]}]).encode()),(name,config)]:
   info=tarfile.TarInfo(path);info.size=len(content);tar.addfile(info,io.BytesIO(content))
else: sys.exit(9)
'''
class Stock(unittest.TestCase):
 def test_unchanged_vendor_export_and_no_overwrite(self):
  with tempfile.TemporaryDirectory() as tmp:
   p=Path(tmp);(p/'bin').mkdir();(p/'out').mkdir()
   mock=p/'bin/docker';mock.write_text(MOCK);mock.chmod(0o755)
   env=dict(os.environ,PATH=str(p/'bin')+':'+os.environ['PATH'],LOG=str(p/'log'))
   cmd=['bash',str(EXAMPLE.parents[1]/'library/nico/lab/build/cni-image/export-stock.sh'),str(p/'out')]
   result=subprocess.run(cmd,env=env,capture_output=True,text=True)
   self.assertEqual(result.returncode,0,result.stderr)
   expected='sha256:'+hashlib.sha256(b'{"architecture":"arm64","os":"linux"}').hexdigest()
   self.assertEqual((p/'out/cni-image.id').read_text().strip(),expected)
   calls=[json.loads(x) for x in (p/'log').read_text().splitlines()]
   self.assertEqual([x[0] for x in calls],['pull','image','tag','image'])
   self.assertIn('@sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e',calls[0][-1])
   result=subprocess.run(cmd,env=env,capture_output=True,text=True)
   self.assertNotEqual(result.returncode,0)
   self.assertIn('output already exists',result.stderr)
if __name__=='__main__': unittest.main()
