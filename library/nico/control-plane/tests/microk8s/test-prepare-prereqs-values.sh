#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
prepare_script=$test_dir/../../build/prepare-prereqs-values.py

python3 - "$prepare_script" <<'PY'
import importlib.util
import pathlib
import sys

script = pathlib.Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("prepare_prereqs_values", script)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

values = """nico-rest-api:
  replicaCount: 3
  nodePort:
    enabled: true
    port: 30388
  config:
    keycloak:
      enabled: true
"""
configured = module.configure_nico_rest_values(values)
expected = """nico-rest-api:
  replicaCount: 3
  nodePort:
    enabled: true
    port: 30083
  config:
    # FMDS serves metadata and NICo's phone-home endpoint on port 80.
    # Pin the supported REST setting so older releases do not inject
    # their legacy :7777 default into instance cloud-init data.
    site:
      phoneHomeUrl: "http://169.254.169.254/latest/meta-data/phone_home"
    keycloak:
      enabled: true
"""
if configured != expected:
    raise AssertionError(f"unexpected rendered NICo REST values:\n{configured}")

# The pinned upstream values include guidance inside the nodePort block.
# Preserve those comments while configuring the existing endpoint.
commented = values.replace(
    "  nodePort:\n",
    "  nodePort:\n"
    "    # Set false when enabling ingress; the chart rejects exposing plaintext\n"
    "    # NodePort alongside TLS ingress.\n",
)
commented_expected = expected.replace(
    "  nodePort:\n",
    "  nodePort:\n"
    "    # Set false when enabling ingress; the chart rejects exposing plaintext\n"
    "    # NodePort alongside TLS ingress.\n",
)
assert module.configure_nico_rest_values(commented) == commented_expected

try:
    module.configure_nico_rest_values("config: {}\n")
except ValueError:
    pass
else:
    raise AssertionError("missing upstream REST values anchor was accepted")

temporal = """server:
  replicaCount: 1
web:
  enabled: true
  service:
    type: NodePort
    port: 8080
    nodePort: 30233
    annotations: {}
"""
configured = module.configure_temporal_values(temporal)
if configured != temporal.replace("nodePort: 30233", "nodePort: 30080"):
    raise AssertionError(f"unexpected rendered Temporal values:\n{configured}")

for configure, original, anchor in (
    (module.configure_nico_rest_values, values, "port: 30388"),
    (module.configure_temporal_values, temporal, "nodePort: 30233"),
):
    for invalid in (original.replace(anchor, "port: 31000"), original + original):
        try:
            configure(invalid)
        except ValueError:
            pass
        else:
            raise AssertionError("missing or duplicate upstream NodePort anchor was accepted")
PY
