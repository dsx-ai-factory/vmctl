#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
repo_root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../../../.." && pwd)
python3 - "$repo_root" <<'PY'
from pathlib import Path
import sys
root = Path(sys.argv[1])
example = root / 'examples/nico-local'
assert not (root / 'examples' / ('nico-local' + '-dpf')).exists(), 'DPF example must use the canonical path'
assert (example / 'provision-dpf.sh').is_file(), 'Canonical example must provision DPF'
assert not (example / 'refresh-dpu-shim.sh').exists(), 'Retired NVUE refresh workflow must be removed'
recipe = (root / 'library/nico/lab/Image.pkr.hcl').read_text()
for asset in ('hbn', 'src/dpu-hardware-chart', 'cni-image', 'configure-ovs-cni.sh'):
    assert f'../../../examples/nico-local/{asset}' in recipe, f'Lab recipe must use canonical path for {asset}'
    assert (example / asset).exists(), f'Missing lab build input: {asset}'
print('Canonical NICo example contains DPF and resolves its lab build inputs.')
PY
