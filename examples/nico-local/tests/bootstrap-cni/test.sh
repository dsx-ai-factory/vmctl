#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
work=$(mktemp -d /tmp/nico-bootstrap-cni.XXXXXXXX)
trap 'rm -r -- "$work"' EXIT
source <(sed -n '/^configure_bootstrap_cni() {/,/^}/p' "$example_dir/dpu/build/install-kubernetes.sh")

# Model Noble's inherited Podman network alongside the DPF bootstrap payload.
printf '%s\n' '{"cniVersion":"0.3.1","name":"podman","type":"bridge"}' \
  >"$work/87-podman-bridge.conflist"
cp "$example_dir/dpu/build/99-loopback.conf" "$work/99-loopback.conf"
if declare -F configure_bootstrap_cni >/dev/null; then
  configure_bootstrap_cni "$work"
fi
python3 - "$work" <<'PY'
import json
from pathlib import Path
import sys

directory = Path(sys.argv[1])
networks = [json.loads(p.read_text()) for p in directory.iterdir()]
assert networks == [{"cniVersion": "0.3.1", "name": "dpf-bootstrap-loopback", "type": "loopback"}], \
    "Bootstrap needs a named loopback network, without the inherited Podman bridge"
PY

# Repeating preparation must preserve the network subsequently owned by DPF.
printf '%s\n' '{"cniVersion":"0.3.1","name":"multus-cni-network","type":"multus"}' \
  >"$work/00-multus.conf"
cp "$work/00-multus.conf" "$work/expected-multus"
configure_bootstrap_cni "$work"
cmp "$work/expected-multus" "$work/00-multus.conf"
cmp "$example_dir/dpu/build/99-loopback.conf" "$work/99-loopback.conf"
echo 'DPU bootstrap cannot select the inherited Podman network; DPF configuration is preserved'
