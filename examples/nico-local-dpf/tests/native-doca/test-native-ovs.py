#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json, os, pathlib, subprocess, tempfile, unittest
SCRIPT = pathlib.Path(os.environ.get('NATIVE_OVS_SCRIPT', pathlib.Path(__file__).resolve().parents[2] / 'dpu/native-ovs.sh'))
MOCK = r'''#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os,sys,json,pathlib
cmd=pathlib.Path(sys.argv[0]).name; a=sys.argv[1:]
with open(os.environ['LOG'],'a') as f: f.write(json.dumps([cmd]+a)+'\n')
fail=os.environ.get('FAIL','')
if fail==cmd: sys.exit(7)
if cmd=='sleep': pass
elif cmd=='devlink': print('mode legacy' if fail=='mode' else ('value smfs' if fail=='dmfs' else ('value dmfs' if 'param' in a else 'mode switchdev')))
elif cmd=='ip':
 if '-4' in a: print('2: oob_net0 inet 192.168.50.5/24 scope global' if fail!='oob' else '')
elif cmd=='systemctl':
 unit=next((x for x in a if x.endswith('.service')),'')
 if a[0]=='show':
  if unit=='ovs-vswitchd.service': print('{ path=/usr/sbin/ovs-vswitchd ; argv[]=vendor ; }' if fail!='vendor' else 'software')
  else: print('/bin/mount --bind /run/openvswitch /run/nico-local-ovs' if fail!='proxy' else 'translator')
 elif a[0]=='is-active':
  if unit=='nico-local-host-link.service': sys.exit(0 if fail=='hostlink' else 3)
  sys.exit(0 if pathlib.Path(os.environ['ACTIVE']).exists() else 3)
 elif a[0]=='start' and unit=='ovs-vswitchd.service': pathlib.Path(os.environ['ACTIVE']).touch()
elif cmd=='ovs-vsctl':
 if 'get' in a and 'Interface' in a:
  if a[-1]=='options:dpdk-devargs':
   port=a[a.index('Interface')+1]; pci={'p0':'0000:03:00.0','p1':'0000:03:00.1','hostpf0':'0000:03:00.0'}[port]
   print(pci if fail=='devargs-'+port else pci+',dv_xmeta_en=4,dv_flow_en=2,probe_opt_en=1'+(',representor=pf0vf65535' if port=='hostpf0' else ''))
  elif a[-1]=='error': print('device failed' if fail=='porterror' or (fail=='hostpf-error' and a[a.index('Interface')+1]=='hostpf0') else '[]')
  else:
   counter=pathlib.Path(os.environ['ACTIVE']+'.poll'); n=int(counter.read_text()) if counter.exists() else 0; counter.write_text(str(n+1))
   print('-1' if fail=='ofport' or (fail=='delay' and n<4) else '7')
 elif 'get' in a:
  k=a[-1].split(':')[1]; print('wrong' if fail=='config' else {'doca-init':'true','dpdk-init':'true','hw-offload':'true','default-datapath-type':'netdev','hw-offload-ct-size':'0','flow-limit':'128'}[k])
 if 'br-exists' in a and fail=='bridge': sys.exit(1)
'''
class Native(unittest.TestCase):
 def setUp(self):
  self.tmp=tempfile.TemporaryDirectory(); self.addCleanup(self.tmp.cleanup)
  self.p=pathlib.Path(self.tmp.name); (self.p/'bin').mkdir(); (self.p/'run').mkdir()
  for name in ['devlink','ip','systemctl','sysctl','ovs-vsctl','sleep']:
   f=self.p/'bin'/name; f.write_text(MOCK); f.chmod(0o755)
  for name,content in [('etc/nico-local-doca-on','yes'),('etc/mellanox/mlnx-ovs.conf','OTHER=keep\nOVS_DOCA="no"\n'),('proc/sys/vm/nr_hugepages','512')]:
   f=self.p/name; f.parent.mkdir(parents=True,exist_ok=True); f.write_text(content)
  self.env=dict(os.environ,PATH=str(self.p/'bin')+':'+os.environ['PATH'],NICO_NATIVE_ROOT=str(self.p),LOG=str(self.p/'log'),ACTIVE=str(self.p/'active'))
 def run_script(self,fail=''):
  return subprocess.run(['bash',str(SCRIPT)],env=dict(self.env,FAIL=fail),capture_output=True,text=True)
 def log(self): return [json.loads(x) for x in (self.p/'log').read_text().splitlines()]
 def test_cold_and_repeat(self):
  for _ in range(2):
   r=self.run_script(); self.assertEqual(r.returncode,0,r.stderr)
  calls=self.log(); self.assertEqual(sum(c==['systemctl','start','ovs-vswitchd.service'] for c in calls),1)
  self.assertFalse(any('restart' in c or 'stop' in c or 'del-br' in c or 'del-flows' in c for c in calls))
  self.assertTrue(any('mtu_request=9100' in c for c in calls))
  self.assertTrue((self.p/'run/nico-native-ovs-configured').is_file())
  self.assertTrue(any('phost' in c for c in calls)); self.assertTrue(any('pvf13' in c for c in calls))
  self.assertEqual((self.p/'etc/mellanox/mlnx-ovs.conf').read_text(),'OTHER=keep\nOVS_DOCA="yes"\n')
 def test_cni_common_probe_options(self):
  r=self.run_script(); self.assertEqual(r.returncode,0,r.stderr)
  for pci in ['0000:03:00.0','0000:03:00.1']:
   # Stock CNI appends representor=(pf0)sfN to these common probe arguments.
   expected='options:dpdk-devargs='+pci+',dv_xmeta_en=4,dv_flow_en=2,probe_opt_en=1'
   self.assertEqual(sum(expected in c for c in self.log()),1)
 def test_hostpf_native_binding_before_start(self):
  r=self.run_script(); self.assertEqual(r.returncode,0,r.stderr)
  expected='options:dpdk-devargs=0000:03:00.0,dv_xmeta_en=4,dv_flow_en=2,probe_opt_en=1,representor=pf0vf65535'
  calls=self.log(); matches=[c for c in calls if expected in c]
  self.assertEqual(len(matches),1)
  call=matches[0]
  self.assertIn('br-vpc',call); self.assertIn('hostpf0',call)
  self.assertIn('type=dpdk',call); self.assertIn('mtu_request=9100',call)
  self.assertLess(calls.index(call),calls.index(['systemctl','start','ovs-vswitchd.service']))
  self.assertFalse(any('clear' in c or 'del-port' in c for c in calls))
 def test_hostpf_readiness_required(self):
  r=self.run_script('hostpf-error')
  self.assertNotEqual(r.returncode,0)
  self.assertIn('hostpf0',r.stderr)
 def test_running_probe_mismatch_is_read_only(self):
  for port in ['p0','p1','hostpf0']:
   with self.subTest(port=port):
    (self.p/'active').touch(); (self.p/'log').write_text('')
    original=(self.p/'etc/mellanox/mlnx-ovs.conf').read_text()
    r=self.run_script('devargs-'+port)
    self.assertNotEqual(r.returncode,0)
    self.assertIn('explicit transition required',r.stderr)
    self.assertEqual((self.p/'etc/mellanox/mlnx-ovs.conf').read_text(),original)
    calls=self.log()
    self.assertFalse(any(c[0]=='sysctl' or (c[0]=='systemctl' and any(v in c for v in ['start','stop','restart'])) or (c[0]=='ovs-vsctl' and any(v in c for v in ['set','add-port','add-br'])) for c in calls))
    queries=[c for c in calls if c[0]=='ovs-vsctl' and c[-1]=='options:dpdk-devargs']
    self.assertEqual(len(queries),{'p0':1,'p1':2,'hostpf0':3}[port])
 def test_failures(self):
  for failure in ['mode','dmfs','vendor','proxy','hostlink','oob','bridge','devlink','ip','systemctl','ovs-vsctl']:
   with self.subTest(failure=failure): self.assertNotEqual(self.run_script(failure).returncode,0)
 def test_running_config_mismatch_no_restart(self):
  (self.p/'active').touch(); r=self.run_script('config'); self.assertNotEqual(r.returncode,0)
  self.assertFalse(any('restart' in c or 'stop' in c for c in self.log()))
 def test_missing_marker_and_insufficient_pages(self):
  (self.p/'etc/nico-local-doca-on').unlink(); self.assertNotEqual(self.run_script().returncode,0)
  (self.p/'etc/nico-local-doca-on').touch(); (self.p/'proc/sys/vm/nr_hugepages').write_text('511')
  self.assertNotEqual(self.run_script().returncode,0)
 def test_larger_pool_unchanged(self):
  (self.p/'proc/sys/vm/nr_hugepages').write_text('1024')
  self.assertEqual(self.run_script().returncode,0)
  self.assertFalse(any(c[0]=='sysctl' for c in self.log()))
  self.assertEqual((self.p/'proc/sys/vm/nr_hugepages').read_text(),'1024')
 def test_port_readiness(self):
  self.assertEqual(self.run_script('delay').returncode,0)
  for failure in ['ofport','porterror']:
   with self.subTest(failure=failure):
    r=self.run_script(failure); self.assertNotEqual(r.returncode,0); self.assertIn('15 checks',r.stderr)
 def test_hugepage_growth_failure(self):
  (self.p/'proc/sys/vm/nr_hugepages').write_text('511')
  self.assertNotEqual(self.run_script('sysctl').returncode,0)
if __name__=='__main__': unittest.main()
