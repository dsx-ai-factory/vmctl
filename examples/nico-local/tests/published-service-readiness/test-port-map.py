# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Validate the example's explicit port configuration, not internal allocations."""

import importlib.util
import pathlib
import unittest

import yaml


EXAMPLE = pathlib.Path(__file__).resolve().parents[2]
LIBRARY = EXAMPLE.parents[1] / "library/nico"
SPEC = importlib.util.spec_from_file_location(
    "prepare_prereqs_values", LIBRARY / "control-plane/build/prepare-prereqs-values.py"
)
VALUES = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(VALUES)


class PublishedPortMapTest(unittest.TestCase):
    def test_all_published_ports_are_unique_and_in_static_band(self):
        rest = yaml.safe_load(VALUES.configure_nico_rest_values("""nico-rest-api:
  nodePort:
    enabled: true
    port: 30388
  config:
    keycloak:
      enabled: true
"""))
        temporal = yaml.safe_load(VALUES.configure_temporal_values("""web:
  service:
    type: NodePort
    port: 8080
    nodePort: 30233
"""))
        ports = {
            "temporal-web": temporal["web"]["service"]["nodePort"],
            "adminer-nodeport": 30081,  # Unchanged upstream prerequisite.
            "nico-rest-api-nodeport": rest["nico-rest-api"]["nodePort"]["port"],
        }
        for filename in ("external-services.yaml", "dpf-bfb-registry-service.yaml"):
            for service in yaml.safe_load_all((LIBRARY / "lab/build/k8s" / filename).read_text()):
                self.assertEqual(service["kind"], "Service")
                self.assertEqual(service["spec"]["type"], "NodePort")
                self.assertEqual(len(service["spec"]["ports"]), 1)
                ports[service["metadata"]["name"]] = service["spec"]["ports"][0]["nodePort"]
        self.assertEqual(ports, {
            "temporal-web": 30080,
            "adminer-nodeport": 30081,
            "keycloak-nodeport": 30082,
            "nico-rest-api-nodeport": 30083,
            "nico-local-nico-api-nodeport": 30084,
            "nico-local-dpf-bfb-registry": 30085,
        })
        self.assertEqual(len(set(ports.values())), len(ports))
        self.assertTrue(all(30000 <= port <= 30085 for port in ports.values()))

    def test_host_ports_stay_unchanged_and_forward_to_new_guest_ports(self):
        stack = yaml.safe_load((EXAMPLE / "vm.yaml").read_text())
        published = stack["vms"]["nico-local-dpf-nico"]["publish"]
        self.assertEqual(published, [
            {"host_port": 18443, "guest_port": 30084, "protocol": "tcp"},
            {"host_port": 18388, "guest_port": 30083, "protocol": "tcp"},
            {"host_port": 18082, "guest_port": 30082, "protocol": "tcp"},
            {"host_port": 18088, "guest_port": 30080, "protocol": "tcp"},
        ])


if __name__ == "__main__":
    unittest.main()
