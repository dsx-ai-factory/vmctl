#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd -- "$fixture/../../../.." && pwd)
role=${1:-management}
case "$role" in
    management) image=rshim/dpf-node:latest; context="$repo/.test-builds/rshim-dpf-node/build" ;;
    control-plane) image=rshim/dpf-control-plane:latest; context="$repo/.test-builds/rshim-dpf-control-plane/build" ;;
    *) echo 'Role must be management or control-plane.' >&2; exit 2 ;;
esac
mkdir -p "$context"
# Stage every recipe input before vm's cache lookup. The management image has
# the common node tools plus Helm and can also serve as a host/control plane.
cp "$repo/examples/dpf/images/node/Image.pkr.hcl" "$context/Image.pkr.hcl"
cp "$repo/examples/dpf/images/node/install.sh" "$context/install.sh"
cp "$repo/examples/dpf/versions.env" "$context/versions.env"
python3 - "$context" "$role" <<'PY'
import pathlib, sys
root = pathlib.Path(sys.argv[1])
if sys.argv[2] == 'control-plane':
    # DPF 26.4's unchanged cluster setup asserts this exact API-server version.
    p = root / 'versions.env'
    text = p.read_text()
    text = '\n'.join('KUBERNETES_VERSION=v1.34.0' if line.startswith('KUBERNETES_VERSION=') else line for line in text.splitlines()) + '\n'
    p.write_text(text)
p = root / 'Image.pkr.hcl'
p.write_text(p.read_text().replace('../../versions.env', 'versions.env'))
p = root / 'install.sh'
text = p.read_text().replace('cloud-init clean --logs', '''# CUSE is required by the released RShim host daemon.
if ! modprobe cuse; then
  apt-get install -y --no-install-recommends "linux-modules-extra-$(uname -r)"
  modprobe cuse
fi
cloud-init clean --logs''')
p.write_text(text)
PY
vm image build -t "$image" --arg "dpf_role=$role" "$context"
