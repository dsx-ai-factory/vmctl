#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import textwrap
import unittest

import yaml

EXAMPLE = Path(__file__).resolve().parents[2]
CHART = EXAMPLE / "src/dpu-hardware-chart"
HELM = os.environ.get("HELM", "helm")


def run(*args, **kwargs):
    return subprocess.run(args, check=True, text=True, capture_output=True, **kwargs)


def render(values, chart=CHART):
    raw = run(HELM, "template", "dpu-cluster-1-sfc-controller", str(chart),
              "--namespace", "dpf-operator-system", "-f", "-", input=json.dumps(values))
    return {f'{d["kind"]}/{d["metadata"]["name"]}': d for d in yaml.safe_load_all(raw.stdout) if d}


class HardwareChartTests(unittest.TestCase):
    def test_native_health_checks_unchanged_except_oom_journal_query(self):
        values = {"node-problem-detector": {"enabled": True}}
        rendered = render(values)
        values["global"] = {"labHardware": {"enabled": False}}
        baseline = render(values)
        config, = [key for key in rendered if key.startswith("ConfigMap/")]
        rendered[config]["data"]["check_ovs_oom.sh"] = baseline[config]["data"]["check_ovs_oom.sh"]
        self.assertEqual(rendered, baseline)
        if original := os.environ.get("DPF_UPSTREAM_CHART"):
            self.assertEqual(render(values, original), baseline)

    def test_ovs_oom_check_queries_kernel_and_preserves_failures(self):
        rendered = render({"node-problem-detector": {"enabled": True}})
        config, = [d for d in rendered.values() if d["kind"] == "ConfigMap"]
        with tempfile.TemporaryDirectory(prefix="nico-ovs-oom-") as temp:
            directory = Path(temp)
            script = directory / "check.sh"
            script.write_text(config["data"]["check_ovs_oom.sh"])
            nsenter = directory / "nsenter"
            nsenter.write_text('''#!/bin/bash
set -euo pipefail
printf '%s\\n' "$@" > "$TEST_DIRECTORY/arguments"
cat "$TEST_DIRECTORY/journal"
exit "${JOURNAL_EXIT:-0}"
''')
            nsenter.chmod(0o755)
            env = dict(os.environ, PATH=f"{temp}:{os.environ['PATH']}", TEST_DIRECTORY=temp)
            for log, journal_exit, expected in (
                ("", 0, 0),
                ("Out of memory: Killed process 42 (ovs-vswitchd)", 0, 1),
                ("Out of memory: Killed process 43 (ovsdb-server)", 0, 1),
                ("Out of memory: Killed process 44 (unrelated)", 0, 0),
                ("", 1, 2),
            ):
                with self.subTest(log=log, journal_exit=journal_exit):
                    (directory / "journal").write_text(log + "\n")
                    result = subprocess.run(["bash", str(script)], text=True, capture_output=True,
                                            env=dict(env, JOURNAL_EXIT=str(journal_exit)))
                    self.assertEqual(result.returncode, expected, result.stdout + result.stderr)
                    arguments = (directory / "arguments").read_text().splitlines()
                    self.assertIn("--dmesg", arguments)
                    self.assertIn("--boot", arguments)
                    self.assertIn("--no-pager", arguments)
                    self.assertIn("5 minutes ago", arguments)

    def test_native_resources_are_unchanged_except_hardware_mounts(self):
        for component in ("sfc-controller", "sriov-device-plugin"):
            with self.subTest(component=component):
                values = {component: {"enabled": True, "imagePullSecrets": [{"name": "native-secret"}]}}
                if component == "sfc-controller":
                    values[component]["controllerManager"] = {"manager": {"image": {
                        "repository": "nvcr.io/nvidia/doca/dpf-system", "tag": "v26.4.0"}}}
                rendered = render(values)
                ds, = [d for d in rendered.values() if d["kind"] == "DaemonSet"]
                pod = ds["spec"]["template"]["spec"]
                mount = {"name": "nico-host-sys", "mountPath": "/sys", "readOnly": True,
                         "mountPropagation": "HostToContainer"}
                volume = {"name": "nico-host-sys", "hostPath": {"path": "/sys", "type": "Directory"}}
                self.assertIn(mount, pod["containers"][0]["volumeMounts"])
                self.assertIn(volume, pod["volumes"])
                values["global"] = {"labHardware": {"enabled": False}}
                baseline = render(values)
                base_ds, = [d for d in baseline.values() if d["kind"] == "DaemonSet"]
                self.assertNotIn(mount, base_ds["spec"]["template"]["spec"]["containers"][0]["volumeMounts"])
                pod["containers"][0]["volumeMounts"].remove(mount)
                pod["volumes"].remove(volume)
                if component == "sfc-controller":
                    self.assertEqual(len(pod["containers"]), 1)
                    self.assertNotIn("initContainers", pod)
                    self.assertTrue(pod["hostNetwork"])
                    native_mount = {"name": "nico-native-ovs", "mountPath": "/run/nico-native-ovs", "readOnly": True}
                    native_volume = {"name": "nico-native-ovs", "hostPath": {
                        "path": "/var/run/openvswitch", "type": "Directory"}}
                    self.assertIn(native_mount, pod["containers"][0]["volumeMounts"])
                    self.assertIn(native_volume, pod["volumes"])
                    pod["containers"][0]["volumeMounts"].remove(native_mount)
                    pod["volumes"].remove(native_volume)
                    ofctl_mount = {"name": "nico-native-ovs-ofctl",
                                   "mountPath": "/usr/local/libexec/nico-native-ovs-ofctl", "readOnly": True}
                    ofctl_volume = {"name": "nico-native-ovs-ofctl", "hostPath": {
                        "path": "/usr/bin/ovs-ofctl", "type": "File"}}
                    self.assertIn(ofctl_mount, pod["containers"][0]["volumeMounts"])
                    self.assertIn(ofctl_volume, pod["volumes"])
                    pod["containers"][0]["volumeMounts"].remove(ofctl_mount)
                    pod["volumes"].remove(ofctl_volume)
                    ofctl, = [v for v in pod["volumes"] if v["name"] == "ovs-ofctl"]
                    self.assertEqual(ofctl["hostPath"]["path"], "/usr/local/libexec/nico-local-ovs-ofctl")
                    ofctl["hostPath"]["path"] = "/usr/bin/ovs-ofctl"
                    ovs, = [v for v in pod["volumes"] if v["name"] == "ovs"]
                    self.assertEqual(ovs["hostPath"], {"path": "/run/nico-local-ovs", "type": "Directory"})
                    ovs["hostPath"] = {"path": "/var/run/openvswitch"}
                self.assertEqual(rendered, baseline)
                if original := os.environ.get("DPF_UPSTREAM_CHART"):
                    self.assertEqual(render(values, original), baseline)

    def test_disabled_by_default_and_package_matches_source(self):
        self.assertEqual(render({}), {})
        run(HELM, "lint", str(CHART), "--strict", "--set", "sfc-controller.enabled=true",
            "--set", "sriov-device-plugin.enabled=true")
        with tempfile.TemporaryDirectory(prefix="nico-dpu-chart-") as temp:
            run(HELM, "package", str(CHART), "--destination", temp)
            package, = Path(temp).glob("*.tgz")
            for component in ("sfc-controller", "sriov-device-plugin", "node-problem-detector"):
                values = {component: {"enabled": True}}
                self.assertEqual(render(values, package), render(values))

    def test_provisioning_selects_rendered_daemonsets_not_pod_labels(self):
        rendered = render({component: {"enabled": True}
                           for component in ("sfc-controller", "sriov-device-plugin")})
        daemonsets = [d for d in rendered.values() if d["kind"] == "DaemonSet"]
        self.assertEqual(len(daemonsets), 2)
        for daemonset in daemonsets:
            self.assertNotIn("name", daemonset["metadata"]["labels"])
            self.assertIn("name", daemonset["spec"]["template"]["metadata"]["labels"])
        with tempfile.TemporaryDirectory(prefix="nico-dpu-consumers-") as temp:
            directory = Path(temp)
            (directory / "daemonsets.json").write_text(json.dumps({"items": daemonsets}))
            result = subprocess.run(
                ["bash", str(Path(__file__).parent / "testdata/check-consumers.sh")],
                env=dict(os.environ, EXAMPLE=str(EXAMPLE), CONSUMER_FIXTURE=temp),
                text=True, capture_output=True, check=False)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertCountEqual((directory / "rollouts").read_text().splitlines(),
                                  [f'daemonset/{d["metadata"]["name"]}' for d in daemonsets])

    def test_selection_changes_only_charts_and_health_check_cpu_limit(self):
        with tempfile.TemporaryDirectory(prefix="nico-dpu-chart-owner-") as temp:
            directory = Path(temp)
            owner = {"metadata": {"name": "owner", "resourceVersion": "42"}, "spec": {
                "sfcController": {"helmChart": "old", "controller": {"image": "native-sfc"}},
                "sriovDevicePlugin": {"helmChart": "old", "deviceplugin": {"image": "native-plugin"}},
                "networking": {"highSpeedMTU": 9000}}}
            (directory / "owner.json").write_text(json.dumps({"items": [owner]}))
            shim = directory / "kubectl"
            shim.write_text('''#!/bin/bash
set -euo pipefail
shift 3
case "$1" in
  get) cat "$TEST_DIRECTORY/owner.json" ;;
  patch)
    [[ "$2" == dpfoperatorconfig/owner ]]
    printf '%s\\n' "${!#}" > "$TEST_DIRECTORY/patch.json" ;;
  *) exit 99 ;;
esac
''')
            shim.chmod(0o755)
            env = dict(os.environ, NICO_LOCAL_KUBECTL_BIN=str(shim), TEST_DIRECTORY=temp)
            chart = yaml.safe_load((CHART / "Chart.yaml").read_text())
            # Exercise the actual build cloud-init environment as well as the
            # explicit CLI path: runtime vm.yaml values do not reach Packer.
            image = (EXAMPLE.parents[1] / "library/nico/lab/Image.pkr.hcl").read_text()
            user_data = re.search(r'"user-data" = <<-CLOUD\n(.*?)^\s*CLOUD$', image, re.M | re.S)
            self.assertIsNotNone(user_data)
            cloud_config = yaml.safe_load(textwrap.dedent(user_data[1]))
            environment, = [f["content"] for f in cloud_config["write_files"]
                            if f["path"] == "/etc/vm/environment"]
            build_env = dict(line.split("=", 1) for line in environment.splitlines() if line)
            env.pop("NICO_DPF_HELM_REPOSITORY", None)
            for label, args, variables, repository in (
                ("explicit", ["oci://registry.example:32443/nico"], env,
                 "oci://registry.example:32443/nico"),
                ("image build", [], dict(env, **build_env), "oci://192.168.49.250:32443/nico"),
            ):
                with self.subTest(configuration=label):
                    run("bash", str(CHART / "tools/configure.sh"), *args, env=variables)
                    patch = json.loads((directory / "patch.json").read_text())
                    reference = f'{repository}/{chart["name"]}:{chart["version"]}'
                    self.assertEqual(patch, {"metadata": {"resourceVersion": "42"}, "spec": {
                        "sfcController": {"helmChart": reference}, "sriovDevicePlugin": {"helmChart": reference},
                        "monitoring": {"nodeProblemDetector": {"helmChart": reference, "daemon": {"resources": {
                            "limits": {"cpu": "2"}}}}}}})


if __name__ == "__main__":
    unittest.main(verbosity=2)
