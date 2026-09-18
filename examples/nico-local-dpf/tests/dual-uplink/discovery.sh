#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source "$example/dpu/interface-discovery.sh"
for number in $(seq 1 8); do
  [[ $(secondary_fabric_mac "02:00:00:0$number:00:02") == "52:54:00:22:00:2$number" ]]
done
if secondary_fabric_mac 02:00:00:09:00:02 >/dev/null; then
  echo 'Unknown DPU factory identity was accepted' >&2; exit 1
fi
fixture=$(mktemp -d /tmp/nico-dual-uplink-discovery.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
export VM_SYS_CLASS_NET_DIR=$fixture
mkdir "$fixture/renamed-uplink" "$fixture/egress"
printf '%s\n' 52:54:00:22:00:21 >"$fixture/renamed-uplink/address"
printf '%s\n' 52:54:00:12:34:56 >"$fixture/egress/address"
[[ $(interface_for_mac 52:54:00:22:00:21) == renamed-uplink ]]
if interface_for_mac 52:54:00:22:00:22 >/dev/null; then
  echo 'Missing second uplink was mistaken for egress' >&2; exit 1
fi
mkdir "$fixture/duplicate"
printf '%s\n' 52:54:00:22:00:21 >"$fixture/duplicate/address"
if interface_for_mac 52:54:00:22:00:21 >/dev/null; then
  echo 'Ambiguous second-uplink identity was accepted' >&2; exit 1
fi
echo 'Second-uplink discovery uses exact MAC identity and rejects absent/ambiguous hardware'
