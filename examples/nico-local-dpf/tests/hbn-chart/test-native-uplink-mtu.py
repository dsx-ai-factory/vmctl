#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / 'src/hbn-chart/files/configure-uplink-mtu.sh'


class NativeUplinkMTUTests(unittest.TestCase):
    def exercise(self, scenario):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            parent = root / 'sys/0000:01:00.0'
            for name, index, number in [('p0_if', 7, 26), ('p1_if', 9, 17)]:
                aux = parent / f'mlx5_core.sf.{index}'
                aux.mkdir(parents=True)
                (aux/'sfnum').write_text(str(number))
                net = root/'net'/name
                net.mkdir(parents=True)
                (net/'device').symlink_to(aux)
            ports = {f'pci/0000:01:00.0/{index}':{'flavour':'pcisf','sfnum':number,'netdev':name}
                     for index, number, name in [(32768,26,'enp1s0f0pf0sf26'),(32769,17,'enp1s0f0pf0sf17')]}
            if scenario == 'missing': (parent/'mlx5_core.sf.9/sfnum').unlink()
            if scenario == 'absent': ports.pop('pci/0000:01:00.0/32769')
            if scenario == 'ambiguous': ports['pci/0000:01:00.0/32770'] = ports['pci/0000:01:00.0/32769']
            if scenario == 'unrelated': ports['pci/0000:01:00.0/32769']['flavour'] = 'physical'
            if scenario == 'duplicate': ports['pci/0000:01:00.0/32769']['netdev'] = 'enp1s0f0pf0sf26'
            (root/'ports').write_text(json.dumps({'port':ports}))
            shim = root/'chroot'
            shim.write_text('''#!/usr/bin/env python3
import json,os,sys,pathlib
root=pathlib.Path(os.environ['FIXTURE'])
if sys.argv[1:]==['/host','/usr/sbin/devlink','-j','port','show']:
 # chroot changes filesystem roots, not the pod's network namespace.
 print('{"port":{}}' if os.environ['SCENARIO']=='pod-namespace' else (root/'ports').read_text())
elif sys.argv[1:]==['/host','/usr/bin/nsenter','--net=/proc/1/ns/net','/usr/sbin/devlink','-j','port','show']:
 if os.environ['SCENARIO']=='lookup-error': sys.exit(1)
 print((root/'ports').read_text())
elif sys.argv[1:6]==['/host','/usr/bin/nsenter','--net=/proc/1/ns/net','/usr/sbin/ethtool','-K']:
 path=root/'offloads'
 calls=json.loads(path.read_text()) if path.exists() else []
 calls.append(sys.argv[6:]); path.write_text(json.dumps(calls))
 if os.environ['SCENARIO']=='offload-error': sys.exit(1)
else:
 assert sys.argv[1:4]==['/host','/usr/bin/ovs-vsctl','--timeout=15'],sys.argv
 (root/'writes').write_text(' '.join(sys.argv[4:]))
 if os.environ['SCENARIO']=='update-error': sys.exit(1)
''')
            shim.chmod(0o755)
            result = subprocess.run(['sh',str(SCRIPT),'9216'],text=True,capture_output=True,
                                    env=dict(os.environ,PATH=str(root)+':'+os.environ['PATH'],
                                             FIXTURE=str(root),SCENARIO=scenario,NICO_LOCAL_NET_SYSFS_ROOT=str(root/'net')))
            writes = (root/'writes').read_text() if (root/'writes').exists() else ''
            offloads = json.loads((root/'offloads').read_text()) if (root/'offloads').exists() else []
            return result,writes,offloads

    def test_native_representors_are_not_veth_peers(self):
        result,writes,offloads=self.exercise('valid')
        self.assertEqual(result.returncode,0,result.stderr)
        self.assertEqual(writes,'set interface p0 mtu_request=9216 -- set interface p1 mtu_request=9216 -- set interface enp1s0f0pf0sf26 mtu_request=9216 -- set interface enp1s0f0pf0sf17 mtu_request=9216')
        self.assertEqual(offloads, [[port,'gro','off'] for port in
                                   ['p0','p1','enp1s0f0pf0sf26','enp1s0f0pf0sf17']])

    def test_representors_are_discovered_in_dpu_network_namespace(self):
        result,writes,offloads=self.exercise('pod-namespace')
        self.assertEqual(result.returncode,0,result.stderr)
        self.assertIn('set interface enp1s0f0pf0sf26 mtu_request=9216',writes)
        self.assertIn('set interface enp1s0f0pf0sf17 mtu_request=9216',writes)

    def test_missing_or_ambiguous_identity_cannot_mutate_ovs(self):
        for scenario in ['missing','absent','ambiguous','unrelated','duplicate','lookup-error','update-error']:
            with self.subTest(scenario=scenario):
                result,writes,offloads=self.exercise(scenario)
                self.assertNotEqual(result.returncode,0)
                self.assertIn('Cannot configure native HBN uplinks:',result.stderr)
                if scenario != 'update-error': self.assertEqual(writes,'')
                self.assertEqual(offloads,[])

    def test_offload_failure_stops_hbn_initialization(self):
        result,writes,offloads=self.exercise('offload-error')
        self.assertNotEqual(result.returncode,0)
        self.assertIn('Cannot configure native HBN uplinks: cannot disable GRO on p0',result.stderr)
        self.assertNotEqual(writes,'')
        self.assertEqual(offloads,[['p0','gro','off']])


if __name__ == '__main__': unittest.main()
