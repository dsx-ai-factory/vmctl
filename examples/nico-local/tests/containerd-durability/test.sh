#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source <(sed -n '/^configure_containerd() {/,/^}/p' "$example_dir/dpu/build/install-kubernetes.sh")
work=$(mktemp -d)
trap 'rm -r -- "$work"' EXIT
cat >"$work/config.toml" <<'EOF'
version = 3
[plugins."io.containerd.cri.v1.images"]
image_pull_with_sync_fs = false
use_local_image_pull = false
[plugins."io.containerd.cri.v1.images".registry]
config_path = ""
[plugins."io.containerd.cri.v1.runtime".containerd.runtimes.runc.options]
SystemdCgroup = false
EOF
configure_containerd "$work/config.toml"
grep -Fxq 'image_pull_with_sync_fs = true' "$work/config.toml"
grep -Fxq 'use_local_image_pull = true' "$work/config.toml"
grep -Fxq 'SystemdCgroup = true' "$work/config.toml"
grep -Fxq 'config_path = "/etc/containerd/certs.d"' "$work/config.toml"
cp "$work/config.toml" "$work/expected.toml"
configure_containerd "$work/config.toml"
cmp "$work/expected.toml" "$work/config.toml"
sed -i '/use_local_image_pull/d' "$work/config.toml"
if configure_containerd "$work/config.toml"; then
  echo 'Missing durability configuration was silently accepted' >&2
  exit 1
fi
echo 'Containerd image durability configuration is enforced and idempotent'
