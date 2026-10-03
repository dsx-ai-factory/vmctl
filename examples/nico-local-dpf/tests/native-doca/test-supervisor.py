# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import configparser,os,pathlib,subprocess,tempfile,unittest
ROOT=pathlib.Path(__file__).parent
class Supervisor(unittest.TestCase):
 def check(self,native):
  with tempfile.TemporaryDirectory() as d:
   p=pathlib.Path(d); cfg=p/'supervisor'; cfg.write_text((ROOT/'supervisor.fixture').read_text())
   if native: (p/'etc').mkdir(); (p/'etc/nico-local-doca-on').touch()
   env=dict(os.environ,NICO_NATIVE_HOST_ROOT=str(p))
   for repeat in range(2):
    r=subprocess.run(['sh',os.environ.get('HBN_SUPERVISOR_SCRIPT', str(ROOT.parents[1]/'src/hbn-chart/files/configure-supervisor.sh')),str(cfg)],env=env,capture_output=True,text=True)
    self.assertEqual(r.returncode,0,r.stderr)
    c=configparser.ConfigParser(interpolation=None,strict=False); c.read(cfg)
    self.assertEqual(c['program: nl2doca']['autostart'],'true' if native else 'false')
    self.assertEqual(c['program: nl2doca']['autorestart'],'true' if native else 'false')
    self.assertEqual(c['program: nl2doca-reload']['command'],'/usr/cumulus/bin/nl2doca-reload' if native else '/usr/bin/supervisorctl stop nl2doca')
    self.assertEqual(c['program: nvued-startup']['autorestart'],'unexpected')
    self.assertEqual(c['program: nvued-startup']['exitcodes'],'0')
    self.assertIn('/run/rsyslogd.pid',c['program: rsyslog']['command'])
    self.assertEqual(c['program: unrelated']['command'],'unrelated --daemon')
    self.assertEqual(c['program: decrypt-user-add']['command'],'/usr/bin/current-user-setup')
 def test_native(self): self.check(True)
 def test_software(self): self.check(False)
if __name__=='__main__': unittest.main()
