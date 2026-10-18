#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
python3 - "$example_dir/dpu/build" <<'PY'
import configparser
import fnmatch
import pathlib
import sys

directory = pathlib.Path(sys.argv[1])
name = "00-vm-nico-host.network"
config = configparser.ConfigParser()
with (directory / name).open() as stream:
    config.read_file(stream)
assert config["Match"]["Name"] == "host0"
for key in ("DHCP", "LinkLocalAddressing", "IPv6AcceptRA"):
    assert config["Network"][key] == "no", key
assert config["Link"]["MTUBytes"] == "9000"
assert config["Link"]["RequiredForOnline"] == "no"
assert name < "10-netplan-runtime.network"
recipe = (directory / "Image.pkr.hcl").read_text()
assert f'source      = "{name}"' in recipe
assert f'sudo install -m 0644 /tmp/{name} /etc/systemd/network/{name}' in recipe
pf_name = "00-vm-nico-pf.network"
pf = configparser.ConfigParser()
with (directory / pf_name).open() as stream:
    pf.read_file(stream)
patterns = pf["Match"]["Name"].split()
for interface in ("hostpf0", "pfl0", "en3f0pf0sf4", "en3f1pf0sf17", "enp3s0f0s0", "enp3s0f0s63"):
    assert any(fnmatch.fnmatchcase(interface, p) for p in patterns), interface
for interface in ("oob_net0", "eth0", "enp3s0f0", "enp3s0f1"):
    assert not any(fnmatch.fnmatchcase(interface, p) for p in patterns), interface
for key in ("DHCP", "LinkLocalAddressing", "IPv6AcceptRA"):
    assert pf["Network"][key] == "no", key
assert "MTUBytes" not in pf["Link"]  # the hardware shim owns frame capacity
assert f'source      = "{pf_name}"' in recipe
assert f'sudo install -m 0644 /tmp/{pf_name} /etc/systemd/network/{pf_name}' in recipe
PY
echo 'DPU host-facing wire has no DHCP client or L3 address; native service pods own tenant networking.'
