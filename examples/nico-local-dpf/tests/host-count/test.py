# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import yaml

EXAMPLE = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("render_stack", EXAMPLE / "render-stack.py")
RENDERER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(RENDERER)
PREFIX = "nico-local-dpf"


class HostCountTest(unittest.TestCase):
    def test_switch_ports_are_independent_of_connected_hosts(self):
        initial = RENDERER.render(2)
        expanded = RENDERER.render(7)
        tor = initial["vms"][f"{PREFIX}-tor"]
        self.assertEqual(tor, expanded["vms"][f"{PREFIX}-tor"])
        self.assertEqual(tor["max_nic_slots"], 33)
        self.assertEqual(len(tor["nics"]), 33)
        self.assertNotIn("NICO_LOCAL_HOST_COUNT", tor.get("env", {}))
        for nic in tor["nics"]:
            self.assertEqual(initial["networks"][nic["network"]],
                             expanded["networks"][nic["network"]])
        self.assertIn({"network": f"{PREFIX}-uplink-16b", "mac": "52:54:00:30:00:20"}, tor["nics"])

    def test_factory_mac_matches_bmc_expected_host_mac(self):
        for count in (2, 3, 7):
            stack = RENDERER.render(count)
            for number in range(1, count + 1):
                mac = stack["devices"][f"mlx5nic-{number}"]["parameters"]["mac"]
                self.assertEqual(mac, f"02:00:00:{number:02x}:00:02")
                self.assertIn(f"{mac}=192.168.49.{number + 4}",
                              stack["vms"][f"{PREFIX}-nico"]["env"]["NICO_LOCAL_HOST_LEASES"]["value"])

    def test_hosts_have_only_native_network_device(self):
        import runpy
        stacks = [RENDERER.render(count) for count in (2, 3, 7)]
        stacks.append(runpy.run_path(str(EXAMPLE / "render-spark.py"))["render"]())
        for stack in stacks:
            self.assertEqual(stack["version"], "0.6")
            for name, host in stack["vms"].items():
                if name.startswith(f"{PREFIX}-host-") and "-bmc-" not in name:
                    self.assertEqual(host["nics"], [], name)
                    self.assertEqual(host["devices"]["nic"]["port"], "host")

    def test_vmaas_hosts_and_control_plane_capacity(self):
        for architecture in ("aarch64", "x86_64"):
            with patch("platform.machine", return_value=architecture):
                stack = RENDERER.render(3)
            control = stack["vms"][f"{PREFIX}-nico"]
            self.assertEqual((control["cpus"], control["memory_mib"]), (32, 49152))
            for number in range(1, 4):
                host = stack["vms"][f"{PREFIX}-host-{number}"]
                self.assertEqual((host["cpus"], host["memory_mib"]), (8, 32768))
                self.assertEqual(host["accelerator"], "kvm")
                if architecture == "aarch64":
                    self.assertEqual(host["machine_type"], "virt,virtualization=on")
                    self.assertEqual(host["cpu_model"], "host,sve=off")
                    self.assertEqual(host["firmware"], "/opt/qemu-efi-aarch64/QEMU_EFI.fd")
                else:
                    self.assertNotIn("machine_type", host)
                    self.assertEqual(host["cpu_model"], "host")
                for role in ("dpu", "host-bmc", "dpu-bmc"):
                    self.assertNotIn("machine_type", stack["vms"][f"{PREFIX}-{role}-{number}"])

    def test_dpu_cpu_supports_doca_atomics_without_forcing_native_emulation(self):
        for architecture, accelerator, cpu in (
            ("x86_64", "tcg", "max"), ("amd64", "tcg", "max"),
            ("aarch64", "kvm", "host"), ("arm64", "kvm", "host"),
        ):
            for count in (2, 7):
                with self.subTest(architecture=architecture, count=count), \
                        patch("platform.machine", return_value=architecture):
                    vms = RENDERER.render(count)["vms"]
                    for number in range(1, count + 1):
                        dpu = vms[f"{PREFIX}-dpu-{number}"]
                        self.assertEqual(dpu.get("cpu_model"), cpu)
                        self.assertEqual(dpu.get("accelerator"), accelerator)
                        self.assertEqual(dpu["arch"], "aarch64")
                        self.assertEqual(dpu.get("cpus"), 8)

    def test_each_host_controls_only_its_own_dpu(self):
        for count in (2, 3, 7):
            stack = RENDERER.render(count)
            for number in range(1, count + 1):
                source = f"board-power-{number}"
                self.assertTrue(stack["devices"][source]["build"].endswith("devices/power_reset_controller"))
                bindings = [(name, device) for name, vm in stack["vms"].items()
                            for device in vm.get("devices", {}).values()
                            if device["source"] == source]
                self.assertEqual(len(bindings), 2)
                for role, port, grant in (("host", "host", "observe"), ("dpu", "chip", "ensure_on")):
                    binding = stack["vms"][f"{PREFIX}-{role}-{number}"]["devices"]["board_power"]
                    self.assertEqual(binding, {"source": source, "port": port, "lifecycle": [grant]})
                self.assertEqual(stack["vms"][f"{PREFIX}-host-{number}"]["devices"]["nic"]["source"],
                                 f"mlx5nic-{number}")

    def test_dpu_pfs_match_bluefield_addresses(self):
        for count in (2, 7):
            stack = RENDERER.render(count)
            for number in range(1, count + 1):
                devices = stack["vms"][f"{PREFIX}-dpu-{number}"]["devices"]
                addresses = sorted(d["pci_address"] for d in devices.values() if "pci_address" in d)
                self.assertEqual(addresses, ["0000:03:00.0", "0000:03:00.1"])

    def test_default_matches_checked_in_topology(self):
        expected = yaml.safe_load((EXAMPLE / "vm.yaml").read_text())
        for device in expected["devices"].values():
            device["build"] = str(EXAMPLE / device["build"])
        for vm in expected["vms"].values():
            vm["firmware"] = str(EXAMPLE / vm["firmware"])
            image = vm.get("image")
            if isinstance(image, dict) and "build" in image:
                image["build"]["path"] = str(EXAMPLE / image["build"]["path"])
        expected["vms"][f"{PREFIX}-tor"]["max_nic_slots"] = 33
        for number in (1, 2):
            expected["vms"][f"{PREFIX}-dpu-{number}"].update(
                cpu_model="max", accelerator="tcg")
        for number in (1, 2):
            host = expected["vms"][f"{PREFIX}-host-{number}"]
            host.pop("machine_type")
            host["cpu_model"] = "host"
            host["firmware"] = str(EXAMPLE / "host/output/host-firmware.fd")
        with patch("platform.machine", return_value="x86_64"):
            self.assertEqual(RENDERER.render(2), expected)

    def test_inventory_and_native_preflight(self):
        for count in (2, 3, 4, 7):
            with self.subTest(count=count):
                stack = RENDERER.render(count)
                self.assertEqual(len(stack["vms"]), 2 + 4 * count)
                self.assertEqual(len(stack["networks"]), 35 + 3 * count)
                nics = [nic for vm in stack["vms"].values() for nic in vm["nics"]]
                self.assertEqual(len(nics), len({nic["mac"] for nic in nics}))
                self.assertTrue(all(nic["network"] in stack["networks"] for nic in nics))
                control = stack["vms"][f"{PREFIX}-nico"]
                leases = control["env"]["NICO_LOCAL_HOST_LEASES"]["value"].split(",")
                self.assertEqual(len(leases), count)
                for number in range(1, count + 1):
                    for role in ("host", "dpu"):
                        name = f"{PREFIX}-{role}-{number}"
                        self.assertEqual(stack["vms"][f"{PREFIX}-{role}-bmc-{number}"]["power_target"], name)
                    self.assertEqual(leases[number - 1], f"02:00:00:{number:02x}:00:02=192.168.49.{number + 4}")
                state = {"machines": [{"name": name, "nics": [
                    {"slot": slot, "network_name": nic["network"]}
                    for slot, nic in enumerate(vm["nics"])]}
                    for name, vm in stack["vms"].items()]}
                for machine in state["machines"]:
                    machine["devices"] = []
                    for name, device in stack["vms"][machine["name"]].get("devices", {}).items():
                        if "network" not in device:
                            continue
                        port = device["port"]
                        machine["nics"].append({"native_device": name, "network_name": device["network"]})
                        machine["devices"].append({"name": name, "port": port,
                                                   "descriptor": {"ports": {port: {"network": True}}}})
                args = ["jq", "-e", "--argjson", "count", str(count), "--argjson", "allow_empty", "false",
                        "-f", str(EXAMPLE / "dpu/native-stack.jq")]
                self.assertEqual(subprocess.run(args, input=json.dumps(state), text=True, capture_output=True).returncode, 0)
                tor = next(vm for vm in state["machines"] if vm["name"] == f"{PREFIX}-tor")
                uplink = tor["nics"].pop()
                self.assertNotEqual(subprocess.run(args, input=json.dumps(state), text=True, capture_output=True).returncode, 0)
                tor["nics"].append(uplink)
                state["machines"] = [vm for vm in state["machines"] if vm["name"] != f"{PREFIX}-dpu-{count}"]
                self.assertNotEqual(subprocess.run(args, input=json.dumps(state), text=True, capture_output=True).returncode, 0)

    def test_runtime_memory_is_independent_of_build_defaults(self):
        for count in (2, 3, 4, 7):
            with self.subTest(count=count):
                vms = RENDERER.render(count)["vms"]
                self.assertEqual(vms[f"{PREFIX}-nico"].get("memory_mib"), 49152)
                for number in range(1, count + 1):
                    self.assertGreaterEqual(vms[f"{PREFIX}-host-{number}"].get("memory_mib"), 8192,
                                            "Scout loader and its RAM root filesystem need at least 8 GiB")
                    self.assertEqual(vms[f"{PREFIX}-dpu-{number}"].get("memory_mib"), 12288)

    def test_frr_peers_and_health_follow_count(self):
        for count in (2, 3, 4, 7, 16):
            with self.subTest(count=count):
                command = ["awk", "-v", f"count={count}", "-f", str(EXAMPLE / "fabric/peers.awk")]
                config = subprocess.check_output(command + [str(EXAMPLE / "fabric/frr.conf")], text=True)
                peers = [line for line in config.splitlines() if line.startswith(" neighbor dpu")]
                self.assertEqual(len(peers), count * 2)
                self.assertIn(f" neighbor dpu{count}b interface peer-group DPUS", peers)
                self.assertEqual(subprocess.check_output(command, input=config, text=True), config)
                self.assertIn("neighbor DPUS attribute-unchanged next-hop", config)
                dpus = {"items": [{"metadata": {"name": f"dpu-{n}", "generation": 1}, "status": {
                    "phase": "Ready", "observedGeneration": 1, "operationalConditions": [
                        {"type": condition, "status": "True"} for condition in ("OperationalReady", "NodeProblemsReady")]}}
                    for n in range(count)]}
                nodes = {"items": [{"metadata": {"name": f"node-{n}"}, "status": {
                    "nodeInfo": {"bootID": f"boot-{n}"}, "conditions": [{"type": "Ready", "status": "True"}],
                    "addresses": [{"type": "InternalIP", "address": f"192.168.50.{n + 5}"}]}}
                    for n in range(count)]}
                ds = {"items": [{"metadata": {"generation": 1}, "spec": {"template": {"spec": {
                    "containers": [{"image": "ovs"}]}}}, "status": {"observedGeneration": 1,
                    "desiredNumberScheduled": count, "updatedNumberScheduled": count,
                    "numberReady": count, "numberAvailable": count}}]}
                command = ["jq", "-se", "--arg", "image", "ovs", "--argjson", "count", str(count),
                           "-f", str(EXAMPLE / "dpu/health-ready.jq")]
                healthy = "\n".join(json.dumps(value) for value in (dpus, nodes, ds))
                self.assertEqual(subprocess.run(command, input=healthy, text=True, capture_output=True).returncode, 0)
                ds["items"][0]["status"]["numberReady"] -= 1
                unhealthy = "\n".join(json.dumps(value) for value in (dpus, nodes, ds))
                self.assertNotEqual(subprocess.run(command, input=unhealthy, text=True, capture_output=True).returncode, 0)
                args = ["jq", "-e", "--argjson", "count", str(count), "-f", str(EXAMPLE / "dpu/routable-nodes.jq")]
                self.assertEqual(subprocess.run(args, input=json.dumps(nodes), text=True, capture_output=True).returncode, 0)

    def test_saved_count_and_invalid_changes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "output").mkdir()
            env = dict(os.environ)
            env.pop("NICO_LOCAL_HOST_COUNT", None)
            command = ["sh", "-ec", 'example_dir=$1; . "$2"; printf "%s" "$NICO_LOCAL_HOST_COUNT"',
                       "topology-test", directory, str(EXAMPLE / "topology.sh")]
            self.assertEqual(subprocess.check_output(command, env=env, text=True), "2")
            env["NICO_LOCAL_HOST_COUNT"] = "8"
            self.assertNotEqual(subprocess.run(command, env=env, capture_output=True).returncode, 0)
            env.pop("NICO_LOCAL_HOST_COUNT")
            # Management helpers must still accept an existing eight-host stack.
            (root / "output/stack.yaml").write_text("vms:\n" + "".join(
                f"  nico-local-dpf-host-{number}:\n" for number in range(1, 9)))
            self.assertEqual(subprocess.check_output(command, env=env, text=True), "8")
            (root / "output/stack.yaml").write_text(yaml.safe_dump(RENDERER.render(4), sort_keys=False))
            self.assertEqual(subprocess.check_output(command, env=env, text=True), "4")
            for invalid in ("0", "1", "9", "two", "2"):
                env["NICO_LOCAL_HOST_COUNT"] = invalid
                self.assertNotEqual(subprocess.run(command, env=env, capture_output=True).returncode, 0)


if __name__ == "__main__":
    unittest.main()
