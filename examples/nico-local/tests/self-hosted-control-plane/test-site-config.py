# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import os
import importlib.util
from unittest import mock
import pathlib
import subprocess
import sys
import tempfile
import tomllib
import unittest

import yaml


TEST_DIR = pathlib.Path(__file__).resolve().parent
CONTROL_PLANE = TEST_DIR.parents[3] / "library/nico/control-plane/build"


class UpstreamDNSTest(unittest.TestCase):
    def test_auto_uses_host_supplied_resolvers_without_loopback(self):
        spec = importlib.util.spec_from_file_location("core_values", CONTROL_PLANE / "prepare-core-values.py")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        with mock.patch.dict(os.environ, {"NICO_SITE_UPSTREAM_DNS": "192.0.2.53@5353"}):
            self.assertEqual(module.upstream_dns_servers(), ["192.0.2.53@5353"])
        with mock.patch.dict(os.environ, {"NICO_SITE_UPSTREAM_DNS": "auto"}), \
             mock.patch.object(pathlib.Path, "exists", return_value=True), \
             mock.patch.object(pathlib.Path, "read_text", return_value=
                 "nameserver 127.0.0.53\nnameserver 10.0.2.2\nnameserver 192.0.2.53\nnameserver 169.254.169.253\nnameserver 10.0.2.2\n"):
            self.assertEqual(module.upstream_dns_servers(), ["10.0.2.2", "192.0.2.53", "169.254.169.253"])
        with mock.patch.dict(os.environ, {"NICO_SITE_UPSTREAM_DNS": "auto"}), \
             mock.patch.object(pathlib.Path, "exists", return_value=True), \
             mock.patch.object(pathlib.Path, "read_text", return_value="nameserver 127.0.0.53\n"):
            with self.assertRaisesRegex(ValueError, "no pod-reachable upstream DNS"):
                module.upstream_dns_servers()


class SiteConfigurationTest(unittest.TestCase):
    def render(self, mode="dpf", architecture="arm64", registry="registry.example/nico"):
        environment = os.environ.copy()
        for line in (CONTROL_PLANE / "topology.env").read_text().splitlines():
            if line and not line.startswith("#"):
                name, value = line.split("=", 1)
                environment[name] = value
        environment.update(
            NICO_PROVISIONING_MODE=mode,
            NICO_SITE_UPSTREAM_DNS="192.0.2.53",
            NICO_DPF_HELM_REPOSITORY=f"oci://{registry}",
            NICO_DPF_SERVICE_REGISTRY=registry,
        )
        with tempfile.TemporaryDirectory() as work_dir:
            output = pathlib.Path(work_dir) / "values.yaml"
            subprocess.run(
                [
                    sys.executable,
                    str(CONTROL_PLANE / "prepare-core-values.py"),
                    str(TEST_DIR / "testdata/nico-core-blank.yaml"),
                    str(output),
                    registry,
                    "test-version",
                    architecture,
                ],
                env=environment,
                check=True,
                capture_output=True,
                text=True,
            )
            values = yaml.safe_load(output.read_text())
        return tomllib.loads(values["nico-api"]["siteConfig"]["nicoApiSiteConfig"])

    def test_supported_hbn_and_agent_defaults_are_site_owned(self):
        for architecture in ("amd64", "arm64"):
            with self.subTest(architecture=architecture):
                config = self.render(architecture=architecture)
                services = config["dpf"]["services"]
                hbn = services["doca_hbn"]
                self.assertEqual(hbn["helm_repo_url"], "https://helm.ngc.nvidia.com/nvidia/doca")
                self.assertEqual(hbn["helm_chart"], "doca-hbn")
                self.assertEqual(hbn["helm_version"], "3.4.0")
                self.assertEqual(hbn["docker_repo_url"], "nvcr.io/nvidia/doca/doca_hbn")
                self.assertEqual(hbn["docker_image_tag"], "3.4.0-doca3.4.0")

                hbn_values = hbn["extra_helm_values"]
                self.assertEqual(hbn_values["resources"], {"memory": "6Gi"})
                self.assertEqual(hbn_values["configuration"], {
                    "user": {
                        "create": True,
                        "username": "carbide",
                        "password": {"secretName": "hbn-user-password", "secretKey": "password"},
                    },
                })
                for container in ("docaHbn", "hbnInit", "hbnSidecar"):
                    self.assertEqual(hbn_values[container]["imagePullPolicy"], "IfNotPresent")

                agent_values = services["dpu_agent"]["extra_helm_values"]
                self.assertEqual(agent_values, {
                    "certsDir": "/opt/forge",
                    "image": {"pullPolicy": "IfNotPresent"},
                    "hbn": {
                        "nvue_credentials_secret_name": "hbn-user-password",
                        "nvue_password_key": "password",
                    },
                })
                self.assertEqual(config["dpf"]["dpu_agent_bootstrap_ca"], {
                    "source": "mounted", "object_kind": "secret",
                    "name": "nico-local-site-root", "key": "ca.crt",
                })
                # Do not disguise fields unsupported by the installed charts as values.
                for values in (hbn_values, agent_values):
                    self.assertTrue({"hostPID", "hostNetwork", "interface_type", "serviceDaemonSet"}.isdisjoint(values))

    def test_render_uses_current_registry_inputs(self):
        for registry in ("registry.example/nico", "172.20.50.250:32000/lab"):
            with self.subTest(registry=registry):
                services = self.render(registry=registry)["dpf"]["services"]
                for service, image in (
                    ("dpu_agent", "forge-dpu-agent"),
                    ("dhcp_server", "forge-dhcp-server"),
                    ("fmds", "carbide-fmds"),
                    ("otel", "otelcol-contrib"),
                ):
                    self.assertEqual(services[service]["helm_repo_url"], f"oci://{registry}")
                    self.assertEqual(services[service]["docker_repo_url"], f"{registry}/{image}")
                    self.assertEqual(services[service]["docker_image_tag"], "test-version")

    def test_pxe_configuration_does_not_enable_dpf(self):
        self.assertNotIn("dpf", self.render(mode="pxe"))
        self.assertNotIn("vmaas_config", self.render(mode="pxe"))

    def test_dpf_intercept_inventory_is_site_owned(self):
        config = self.render()
        bridging = config["vmaas_config"]["bridging"]
        self.assertEqual(bridging["hbn_bridge"], "br-hbn")
        interfaces = bridging["host_representor_intercept_bridging"]
        self.assertEqual(len(interfaces), 15)
        self.assertEqual(interfaces["pf0hpf"], {
            "bridge": "br-vpc", "patch_port": "phost",
            "dpf_interface": {"controller_id": 0, "pf_id": 0},
        })
        for vf in range(14):
            self.assertEqual(interfaces[f"pf0vf{vf}"], {
                "bridge": f"br-vf{vf}", "patch_port": f"pvf{vf}",
                "dpf_interface": {"controller_id": 0, "pf_id": 0, "vf_id": vf},
            })

    def test_intercept_ports_are_valid_dpf_ovsdb_transaction_identifiers(self):
        # DPF AddPort uses the port name directly as an OVSDB named UUID.
        # A legal Linux/OVS interface name is not sufficient: '-' is rejected.
        interfaces = self.render()["vmaas_config"]["bridging"]["host_representor_intercept_bridging"]
        for interface in interfaces.values():
            patch = interface["patch_port"]
            for identifier in (patch, f"iface{patch}", f"p_brsfc_to_{patch}"):
                with self.subTest(identifier=identifier):
                    self.assertRegex(identifier, r"^[A-Za-z_][A-Za-z0-9_]*$")

    def test_fmds_serves_native_phone_home_port_without_replacing_metadata(self):
        values = self.render()["dpf"]["services"]["fmds"].get("extra_helm_values", {})
        self.assertEqual(values.get("compatibilityRestAddress"), "0.0.0.0:7777")
        # Leave FMDS's normal port 80 listener in place for cloud-init discovery.
        self.assertNotIn("restAddress", values)

    def test_fmds_init_can_traverse_agent_credentials_directory(self):
        values = self.render()["dpf"]["services"]["fmds"]["extra_helm_values"]
        # The upstream distroless image defaults to UID 1000. The agent owns
        # /opt/forge as root:root 0700; a main-container-only securityContext
        # leaves wait-for-certs unable to stat the files indefinitely.
        self.assertEqual(values.get("podSecurityContext"), {
            "runAsUser": 0,
            "runAsGroup": 0,
        })

    def test_dpf_uses_source_ip_discovery_without_an_interface_id_override(self):
        for architecture in ("amd64", "arm64"):
            with self.subTest(architecture=architecture):
                config = self.render(architecture=architecture)
                self.assertIs(config["allow_insecure_discovery"], False)


if __name__ == "__main__":
    unittest.main()
