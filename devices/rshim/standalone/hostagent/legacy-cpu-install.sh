#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Guest-only dependency for the unchanged amd64-only v25.10.1 containers.
set -euo pipefail
binary=${1:?usage: legacy-cpu-install.sh translator-binary}
[[ $(uname -m) == aarch64 ]]
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends qemu-user-binfmt
install -D -m 0755 "$binary" /usr/local/libexec/rshim-qemu-x86_64
sed 's|/usr/bin/qemu-x86_64|/usr/local/libexec/rshim-qemu-x86_64|g' \
    /usr/lib/binfmt.d/qemu-x86_64.conf >/etc/binfmt.d/qemu-x86_64.conf
systemctl restart systemd-binfmt
grep -Fx 'interpreter /usr/local/libexec/rshim-qemu-x86_64' \
    /proc/sys/fs/binfmt_misc/qemu-x86_64
# CRI cannot select amd64 from the old registry's index on an ARM host.
# Cache its original leaf manifest under its original tag; no layer changes.
image=nvcr.io/nvidia/doca/bfb-registry
manifest=sha256:6ea7801efd29a6a8ceb079dbb88254a331478debf5c6469c95f52e58f5b2c434
ctr -n k8s.io images pull --platform linux/amd64 "$image@$manifest"
ctr -n k8s.io images tag --force "$image@$manifest" "$image:v25.10.1"
ctr -n k8s.io run --rm "$image:v25.10.1" rshim-legacy-registry-check /usr/local/nginx/sbin/nginx -V
