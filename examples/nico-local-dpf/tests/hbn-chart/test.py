#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Local Helm/config regressions. No Kubernetes, VM, registry writes or Git."""
import configparser
import copy
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import tomllib
import unittest

import yaml

HERE = Path(__file__).resolve().parent
EXAMPLE = HERE.parents[1]
CHART = EXAMPLE / "src/hbn-chart"
HELM = os.environ.get("HELM", "helm")
META = yaml.safe_load((CHART / "Chart.yaml").read_text())
REPO = "oci://192.168.50.250:32443/nico"


def run(*args, input=None, check=True):
    return subprocess.run(args, input=input, text=True, capture_output=True, check=check)


def render(values, chart=CHART):
    result = run(HELM, "template", "doca-hbn", str(chart), "-f", "-", input=json.dumps(values))
    return {obj["metadata"]["name"]: obj for obj in yaml.safe_load_all(result.stdout) if obj}


def daemonset(objects):
    return next(obj for obj in objects.values() if obj["kind"] == "DaemonSet")


def select(mode, obj, check=True):
    return run("python3", str(CHART / "tools/select-chart.py"), mode, "--repository", REPO,
               input=json.dumps(obj), check=check)


class ChartTests(unittest.TestCase):
    def test_native_startup_retries_failure_without_repeating_success(self):
        fixture = (EXAMPLE / "tests/dpf-lifecycle/hbn-supervisor.conf").read_text()
        original = configparser.ConfigParser(interpolation=None, strict=False)
        original.read_string(fixture)
        with tempfile.TemporaryDirectory(prefix="nico-hbn-startup-") as temp:
            config = Path(temp) / "supervisord.conf"
            config.write_text(fixture)
            run("sh", str(CHART / "files/configure-supervisor.sh"), str(config))
            prepared = config.read_text()
            actual = configparser.ConfigParser(interpolation=None)
            actual.read_string(prepared)
            startup = actual["program: nvued-startup"]
            self.assertEqual(startup["autorestart"], "unexpected")
            self.assertEqual(startup["exitcodes"], "0")
            self.assertEqual(startup["startsecs"], "0")
            expected = dict(original["program: nvued-startup"],
                            autorestart="unexpected", exitcodes="0")
            self.assertEqual(dict(startup), expected)
            for section in ("program: nvued", "program:startup-yaml-validator", "program: unrelated"):
                self.assertEqual(dict(actual[section]), dict(original[section]))
            run("sh", str(CHART / "files/configure-supervisor.sh"), str(config))
            self.assertEqual(config.read_text(), prepared)

    def test_vxlan_startup_probe_timeout(self):
        for configured, expected in ((None, 10), (30, 30)):
            with self.subTest(timeout=configured):
                values = {} if configured is None else {
                    "hbnSidecar": {"vxlanStartupProbe": {"timeoutSeconds": configured}}}
                spec = daemonset(render(values))["spec"]["template"]["spec"]
                sidecar = next(c for c in spec["initContainers"] if c["name"] == "hbn-sidecar")
                probe = sidecar["startupProbe"]
                self.assertEqual(probe.get("timeoutSeconds", 1), expected)
                self.assertIn("--timeout=5", probe["exec"]["command"][-1])
                self.assertIn("list interface vxlan0", probe["exec"]["command"][-1])

    def test_native_contract_and_hardware_for_both_layouts(self):
        for count in (17, 4):
            with self.subTest(sfs=count):
                values = yaml.safe_load((HERE / "testdata/nico-values.yaml").read_text())
                values["resources"]["nvidia.com/bf_sf"] = count
                if count == 4:
                    networks = [{"interface": name} for name in ("p0_if", "p1_if", "pf0vf3_if", "pf1vf3_if")]
                    networks += [{"name": "iprequest", "interface": name} for name in ("ip_lo", "ip_pf0vf3", "ip_pf1vf3")]
                    values["serviceDaemonSet"]["annotations"]["k8s.v1.cni.cncf.io/networks"] = json.dumps(networks)
                objects = render(values)
                ds = daemonset(objects)
                pod = ds["spec"]["template"]
                spec = pod["spec"]
                main = spec["containers"][0]
                self.assertEqual(main["image"], "nvcr.io/nvidia/doca/doca_hbn:3.4.0-doca3.4.0")
                self.assertFalse(spec.get("hostPID", False))
                self.assertFalse(spec.get("shareProcessNamespace", False))
                self.assertNotIn("hostNetwork", spec)
                self.assertEqual(main["resources"]["requests"], values["resources"])
                self.assertEqual(pod["metadata"]["annotations"]["k8s.v1.cni.cncf.io/networks"],
                                 values["serviceDaemonSet"]["annotations"]["k8s.v1.cni.cncf.io/networks"])
                self.assertEqual([c["name"] for c in spec["initContainers"]],
                                 ["hbn-init", "nico-local-hbn-supervisor", "hbn-sidecar"])
                self.assertEqual(spec["initContainers"][1]["image"], main["image"])
                self.assertNotIn("securityContext", spec["initContainers"][1])
                self.assertIn("sh /configuration/configure-uplink-mtu.sh 9216",
                              spec["initContainers"][0]["args"][0])
                self.assertIn("mount -o rw,remount /sys &&\n",
                              spec["initContainers"][0]["args"][0])
                hardware_mount = next(m for m in spec["initContainers"][0]["volumeMounts"]
                                      if m["mountPath"] == "/configuration")
                self.assertEqual(hardware_mount, {"name": "nico-local-hbn-supervisor-script",
                                                 "mountPath": "/configuration", "readOnly": True})
                for container in (main, spec["initContainers"][0]):
                    mounts = {m["name"]: m for m in container["volumeMounts"]}
                    for name in ("nico-platform-detect",):
                        self.assertTrue(mounts[name]["readOnly"])
                        self.assertNotIn("subPath", mounts[name])
                self.assertIn("/run/nvue/nvue.sock", main["readinessProbe"]["exec"]["command"])
                self.assertEqual(objects["doca-hbn-hardware"]["data"]["configure.sh"],
                                 (CHART / "files/configure-supervisor.sh").read_text())
                self.assertEqual(objects["doca-hbn-hardware"]["data"]["configure-uplink-mtu.sh"],
                                 (CHART / "files/configure-uplink-mtu.sh").read_text())
                rotation = objects["doca-hbn-hardware"]["data"]["nvued-logrotate.conf"]
                self.assertEqual(rotation, (CHART / "files/nvued-logrotate.conf").read_text())
                self.assertEqual(rotation.count("pkill -HUP -x rsyslogd"), 2)
                rotation_mount = next(m for m in main["volumeMounts"]
                                      if m["mountPath"] == "/etc/logrotate.d/nvued")
                self.assertEqual(rotation_mount, {"name": "nico-local-hbn-supervisor-script",
                                                 "mountPath": "/etc/logrotate.d/nvued",
                                                 "subPath": "nvued-logrotate.conf", "readOnly": True})
                run("jq", "-e", "-f", str(EXAMPLE / "dpu/hbn-hardware-ready.jq"), input=json.dumps(ds))
                for field in ("hostPID", "shareProcessNamespace"):
                    unsafe = copy.deepcopy(ds)
                    unsafe["spec"]["template"]["spec"][field] = True
                    self.assertNotEqual(run("jq", "-e", "-f", str(EXAMPLE / "dpu/hbn-hardware-ready.jq"),
                                            input=json.dumps(unsafe), check=False).returncode, 0)
                selected = run("jq", "-e", "-f", str(EXAMPLE / "dpu/native-hbn-daemonset.jq"),
                               input=json.dumps({"items": [ds]}))
                self.assertEqual(json.loads(selected.stdout), ds)

                # Red/green regression: the same native render without chart
                # accommodations must be rejected, not silently patched Ready.
                values["labHardware"] = {"enabled": False}
                native = render(values)
                self.assertNotEqual(run("jq", "-e", "-f", str(EXAMPLE / "dpu/hbn-hardware-ready.jq"),
                                        input=json.dumps(daemonset(native)), check=False).returncode, 0)
                # Removing only our documented additions gives the native render.
                del objects["doca-hbn-hardware"]
                del pod["metadata"]["annotations"]["nico-local.nvidia.com/hbn-hardware"]
                del pod["metadata"]["annotations"]["checksum/hardware-configuration"]
                del main["startupProbe"], main["readinessProbe"]
                spec["initContainers"] = [c for c in spec["initContainers"] if c["name"] != "nico-local-hbn-supervisor"]
                spec["volumes"] = [v for v in spec["volumes"] if not v["name"].startswith("nico-")]
                for c in [main, spec["initContainers"][0]]:
                    c["volumeMounts"] = [m for m in c["volumeMounts"] if not m["name"].startswith("nico-")]
                spec["initContainers"][0]["args"][0] = spec["initContainers"][0]["args"][0].replace(
                    "sh /configuration/configure-uplink-mtu.sh 9216\n", "").replace(
                    "mount -o rw,remount /sys &&\n", "mount -o rw,remount /sys\n")
                self.assertEqual(objects, native)
                # Optional exact comparison to the pinned original archive.
                if upstream := os.environ.get("HBN_UPSTREAM_CHART"):
                    original = render(values, chart=upstream)
                    for obj in original.values():
                        obj["metadata"]["labels"]["helm.sh/chart"] = f'{META["name"]}-{META["version"]}'
                    # Our explicit emulation timeout is also applied when the
                    # hardware mounts are disabled; upstream omits this field.
                    comparable = copy.deepcopy(native)
                    sidecar = next(c for c in daemonset(comparable)["spec"]["template"]["spec"]["initContainers"]
                                   if c["name"] == "hbn-sidecar")
                    del sidecar["startupProbe"]["timeoutSeconds"]
                    self.assertEqual(comparable, original)

    def test_site_selection_preserves_every_other_field(self):
        source = '''# retained site comment
[dpf]
enabled = true
[dpf.services.doca_hbn]
helm_repo_url = "https://helm.ngc.nvidia.com/nvidia/doca"
helm_chart = "doca-hbn"
helm_version = "3.4.0"
docker_repo_url = "nvcr.io/nvidia/doca/doca_hbn"
docker_image_tag = "3.4.0-doca3.4.0"
[dpf.services.doca_hbn.extra_helm_values.resources]
memory = "6Gi"
[dpf.deployments.bf3]
bfb_url = "keep-exact-image"
'''
        obj = {"kind": "ConfigMap", "metadata": {"resourceVersion": "42"},
               "data": {"nico-api-site-config.toml": source, "other": "keep"}}
        result = json.loads(select("site-config", obj).stdout)
        expected = tomllib.loads(source)
        expected["dpf"]["services"]["doca_hbn"].update(helm_repo_url=REPO, helm_chart=META["name"], helm_version=META["version"])
        self.assertEqual(tomllib.loads(result["data"]["nico-api-site-config.toml"]), expected)
        self.assertEqual(result["metadata"], obj["metadata"])
        self.assertEqual(result["data"]["other"], "keep")
        self.assertTrue(result["data"]["nico-api-site-config.toml"].startswith("# retained site comment"))
        self.assertEqual(json.loads(select("site-config", result).stdout), result)
        obj["data"]["nico-api-site-config.toml"] = source.replace("helm_chart =", "wrong_field =")
        rejected = select("site-config", obj, check=False)
        self.assertNotEqual(rejected.returncode, 0)
        self.assertEqual(rejected.stdout, "")

    def test_upstream_selection_changes_only_chart_reference(self):
        obj = {"kind": "DPUService", "metadata": {"name": "doca-hbn"}, "spec": {
            "serviceID": "doca-hbn", "interfaces": ["p0-sf", "p1-sf", "pf0vf3-sf", "pf1vf3-sf"],
            "helmChart": {"source": {"repoURL": "https://helm.ngc.nvidia.com/nvidia/doca", "chart": "doca-hbn", "version": "3.4.0"},
                          "values": {"configuration": {"startupYAMLJ2": "native {{ config.vrf1 }}", "perDPUValuesYAML": "RED / BLUE"},
                                     "resources": {"nvidia.com/bf_sf": 4}, "image": {"tag": "3.4.0-doca3.4.0"}}}}}
        expected = copy.deepcopy(obj)
        expected["spec"]["helmChart"]["source"].update(repoURL=REPO, chart=META["name"], version=META["version"])
        result = json.loads(select("dpu-service", obj).stdout)
        self.assertEqual(result, expected)
        self.assertEqual(json.loads(select("dpu-service", result).stdout), result)
        obj["spec"]["serviceID"] = "another-service"
        rejected = select("dpu-service", obj, check=False)
        self.assertNotEqual(rejected.returncode, 0)
        self.assertEqual(rejected.stdout, "")

    def test_package_is_self_contained_and_matches_source(self):
        run(HELM, "lint", str(CHART), "--strict")
        with tempfile.TemporaryDirectory(prefix="nico-hbn-package-") as temp:
            run(HELM, "package", str(CHART), "--destination", temp)
            package, = Path(temp).glob("*.tgz")
            with tarfile.open(package) as archive:
                paths = archive.getnames()
                self.assertTrue(any(p.endswith("/files/configure-supervisor.sh") for p in paths))
                self.assertFalse(any("/tools/" in p for p in paths))
            self.assertEqual(render({}, chart=package), render({}))


if __name__ == "__main__":
    unittest.main(verbosity=2)
