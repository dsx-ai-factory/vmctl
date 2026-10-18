#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
python3 - "$example_dir" "$repo_root" <<'PYTHON'
from pathlib import Path
import sys
example, repo = map(Path, sys.argv[1:])
recipe = (example / 'dpu/build/Image.pkr.hcl').read_text()
assert 'sudo bash /tmp/remove-software-stack.sh' in recipe
assert '/usr/local/bin/flint' in (example / 'dpu/build/remove-software-stack.sh').read_text()
assert '/usr/bin/flint -v' in recipe
assert '/run/udev/nico-local/factory-mac' not in recipe
container = (repo / 'library/nico/images/build/arm64-services.Dockerfile').read_text()
assert 'FROM mft-runtime AS dpu-agent' in container
assert 'mft_4.34.1-25_arm64.deb' in container
assert 'sha256sum --check --status' in container
assert 'COPY nico-local-flint' not in container
for name in ['images/build', 'images-arm64/build']:
    assert 'nico_local_flint_binary' not in (repo / 'library/nico' / name / 'Image.pkr.hcl').read_text()
assert 'build_binary arm64 flint' not in (example / 'prepare.sh').read_text()
PYTHON
echo 'DPU OS and NICo agent select vendor MFT without a synthetic factory-identity file'
