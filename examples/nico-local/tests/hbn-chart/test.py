#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy, json, pathlib, subprocess, unittest
ROOT = pathlib.Path(__file__).resolve().parents[2]
class Stock(unittest.TestCase):
    def test_selection_preserves_other_config_and_is_idempotent(self):
        config = '# retained comment\n[other]\nvalue = 42\n[dpf.services.doca_hbn]\nhelm_repo_url = "old"\nhelm_chart = "old"\nhelm_version = "old"\n'
        obj = {'kind':'ConfigMap','metadata':{'resourceVersion':'13'},'data':{'site-config.toml':config,'other':'unchanged'}}
        script = ROOT.parents[1]/'library/nico/lab/build/hbn/select-chart.py'
        def run(value):
            return subprocess.run(['python3',str(script)],input=json.dumps(value),text=True,capture_output=True)
        result=run(obj); self.assertEqual(result.returncode,0,result.stderr)
        actual=json.loads(result.stdout)
        self.assertEqual(actual['metadata'],obj['metadata'])
        self.assertEqual(actual['data']['other'],'unchanged')
        expected=config.replace('helm_repo_url = "old"','helm_repo_url = "https://helm.ngc.nvidia.com/nvidia/doca"').replace('helm_chart = "old"','helm_chart = "doca-hbn"').replace('helm_version = "old"','helm_version = "3.4.0"')
        self.assertEqual(actual['data']['site-config.toml'],expected)
        self.assertEqual(json.loads(run(actual).stdout),actual)
        bad=copy.deepcopy(obj);bad['data']['site-config.toml']='SECRET invalid TOML'
        result=run(bad);self.assertNotEqual(result.returncode,0)
        self.assertEqual(result.stdout,'');self.assertNotIn('SECRET',result.stderr)
if __name__=='__main__':unittest.main()
