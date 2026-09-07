#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
receiver=$example_dir/dpu/dpf-provisioning-receiver.py

python3 - "$receiver" <<'PY'
import importlib.util
import json
import os
import pathlib
import stat
import sys
import tempfile

receiver_path = pathlib.Path(sys.argv[1])
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("dpf_receiver", receiver_path)
receiver = importlib.util.module_from_spec(spec)
spec.loader.exec_module(receiver)


class Completed:
    pass


with tempfile.TemporaryDirectory() as directory:
    root = pathlib.Path(directory)
    receiver.DPF_CFG_PATH = str(root / "etc/cloud/cloud.cfg.d/dpf.cfg")
    receiver.DATASOURCE_CFG_PATH = str(
        root / "etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg"
    )
    receiver.USER_DATA_PATH = str(root / "var/lib/cloud/seed/nocloud-net/user-data")
    receiver.META_DATA_PATH = str(root / "var/lib/cloud/seed/nocloud-net/meta-data")
    receiver.STATE_PATH = str(root / "var/lib/nico-local/dpf-provisioning-payload.sha256")
    calls = []
    receiver.subprocess.run = (
        lambda *args, **kwargs: calls.append((args, kwargs)) or Completed()
    )

    payload = json.dumps(
        {
            "dpf_cfg": "network:\n  config: disabled\n",
            "user_data": "#cloud-config\nwrite_files: []\n",
        },
        separators=(",", ":"),
    ).encode()
    receiver.install_payload(payload)
    assert pathlib.Path(receiver.DPF_CFG_PATH).read_text() == "network:\n  config: disabled\n"
    assert pathlib.Path(receiver.DATASOURCE_CFG_PATH).read_bytes() == receiver.DATASOURCE_CFG
    assert pathlib.Path(receiver.USER_DATA_PATH).read_text() == "#cloud-config\nwrite_files: []\n"
    assert pathlib.Path(receiver.META_DATA_PATH).read_text().startswith(
        "instance-id: nico-local-dpf-"
    )
    assert stat.S_IMODE(os.stat(receiver.DPF_CFG_PATH).st_mode) == 0o644
    assert stat.S_IMODE(os.stat(receiver.DATASOURCE_CFG_PATH).st_mode) == 0o644
    assert stat.S_IMODE(os.stat(receiver.USER_DATA_PATH).st_mode) == 0o600
    assert stat.S_IMODE(os.stat(receiver.META_DATA_PATH).st_mode) == 0o600
    assert stat.S_IMODE(os.stat(receiver.STATE_PATH).st_mode) == 0o600
    assert len(calls) == 1
    assert calls[0][0][0] == ["cloud-init", "clean", "--logs"]
    assert calls[0][1]["check"] is True

    # A Redfish retry must be idempotent and must not clean cloud-init again.
    receiver.install_payload(payload)
    assert len(calls) == 1

    # A partially lost compatibility seed must be repaired before a retry is
    # treated as idempotent.
    pathlib.Path(receiver.DATASOURCE_CFG_PATH).unlink()
    receiver.install_payload(payload)
    assert len(calls) == 2
    assert pathlib.Path(receiver.DATASOURCE_CFG_PATH).read_bytes() == receiver.DATASOURCE_CFG

    changed = json.dumps(
        {
            "dpf_cfg": "network:\n  config: disabled\n",
            "user_data": "#cloud-config\nruncmd: []\n",
        },
        separators=(",", ":"),
    ).encode()
    receiver.install_payload(changed)
    assert len(calls) == 3
    assert pathlib.Path(receiver.USER_DATA_PATH).read_text() == "#cloud-config\nruncmd: []\n"

    for invalid in (
        b"not-json",
        json.dumps({"dpf_cfg": "network: {}", "user_data": "#cloud-config\n"}).encode(),
        json.dumps({"dpf_cfg": "network:\n  config: disabled\n", "user_data": "bad"}).encode(),
        json.dumps(
            {
                "dpf_cfg": "network:\n  config: disabled\n",
                "user_data": "#cloud-config\n",
                "extra": "bad",
            }
        ).encode(),
    ):
        try:
            receiver.validate_payload(invalid)
        except ValueError:
            pass
        else:
            raise AssertionError("invalid DPF payload was accepted")
PY

grep -Fq 'CONTROL_PLANE_LINK_LOCAL = ipaddress.ip_address("fe80::ff:fe00:1")' \
  "$receiver"
grep -Fq 'RestrictAddressFamilies=AF_INET6' \
  "$example_dir/dpu/nico-local-dpf-provisioning-receiver.service"

if rg -n \
    'skip-dpu-provisioning|host_kube patch dpu[[:space:]]|join-dpf-cluster|create-dpf-join-data|kubeadm join|vm shell.*dpu' \
    "$example_dir/provision-dpf.sh"; then
  echo "DPF watcher must not provision or enter a DPU guest" >&2
  exit 1
fi
grep -Fq 'wait_for_dpu_node "$dpu"' "$example_dir/provision-dpf.sh"
grep -Fq 'dpu_kube get "node/$dpu" -o name' "$example_dir/provision-dpf.sh"
grep -Fq "'.status.phase // empty'" "$example_dir/provision-dpf.sh"

echo "NICo-local DPF lifecycle tests passed"
