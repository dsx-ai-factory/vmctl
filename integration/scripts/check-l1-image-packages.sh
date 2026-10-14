#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
python3 - "$SCRIPT_DIR/../bases/rocky-10.2/provision.sh" <<'PY'
import os
from pathlib import Path
import subprocess
import sys
import tempfile

# Execute the initial dependency-install phase with a recording package manager.
# The image customization phase that writes /etc is deliberately not executed.
source = Path(sys.argv[1]).read_text().split('\ndnf config-manager ', 1)[0]
with tempfile.TemporaryDirectory() as directory:
    arguments = Path(directory) / 'arguments'
    mocks = 'cloud-init() { :; }\ndnf() { printf "%s\\n" "$@" > "$PACKAGE_ARGS"; }\n'
    subprocess.run(['bash', '-c', mocks + source],
                   env=dict(os.environ, PACKAGE_ARGS=str(arguments)), check=True)
    installed = arguments.read_text().splitlines()
    assert installed[:2] == ['install', '-y'], installed
    for package in ('passt', 'qemu-kvm-core', 'qemu-img', 'openssh-clients', 'wireguard-tools'):
        assert package in installed[2:], f'Rocky host setup skips dependency installation; image must install {package}'
print('Rocky compatibility image installs its required runtime packages, including passt.')
PY
