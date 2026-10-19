#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy, json
from pathlib import Path
import subprocess, unittest
EXAMPLE = Path(__file__).resolve().parents[2]

class Verification(unittest.TestCase):
    def check(self, machines):
        return subprocess.run(['jq','-e','--argjson','count','2','--argjson','allow_empty','false','-f',str(EXAMPLE/'dpu/build/native-stack.jq')], input=json.dumps({'machines':machines}), text=True,capture_output=True).returncode == 0

    def test_direct_links_and_invalid_bindings(self):
        machines=[]
        for n in (1,2):
            machine={'name':f'nico-local-dpf-dpu-{n}', 'nics':[], 'devices':[]}
            for slot,port,suffix in [(16,'dpu',''),(17,'dpu-b','b')]:
                machine['nics'].append({'native_device':port,'slot':slot,'network_name':f'nico-local-dpf-uplink-{n}{suffix}'})
                machine['devices'].append({'name':port,'port':port,'descriptor':{'ports':{port:{'network':True}}}})
            machines.append(machine)
        machines.append({'name':'nico-local-dpf-tor','nics':[{'network_name':f'nico-local-dpf-uplink-{n}{s}'} for n in range(1,17) for s in ('','b')]+[{'network_name':'nico-local-dpf-fabric'}]})
        self.assertTrue(self.check(machines))
        for mutation in ('missing','wrong-port','not-network','duplicate','software'):
            bad=copy.deepcopy(machines)
            if mutation=='missing': bad[0]['devices'].pop()
            if mutation=='wrong-port': bad[0]['devices'][0]['port']='host'
            if mutation=='not-network': bad[0]['devices'][0]['descriptor']['ports']['dpu']['network']=False
            if mutation=='software':
                for nic in bad[0]['nics']:
                    nic.pop('native_device'); nic['slot'] = 1 if nic['network_name'].endswith('-1') else 2
            if mutation=='duplicate': bad[0]['nics'].append(copy.deepcopy(bad[0]['nics'][0]))
            self.assertFalse(self.check(bad),mutation)

if __name__=='__main__': unittest.main()
