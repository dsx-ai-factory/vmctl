#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 && -d $1 ]] || { echo 'usage: disposable.sh PAYLOAD_DIRECTORY' >&2; exit 2; }
payload=$(cd -- "$1" && pwd)
slice_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
[[ $(uname -m) == aarch64 && -r /dev/kvm && -w /dev/kvm ]] || {
  echo 'This slice requires an ARM64 host with writable KVM, such as Spark.' >&2
  exit 1
}
for dependency in vm jq tar sed awk flock; do command -v "$dependency" >/dev/null; done
for binary in ovs ovs-upstream static hardware-init mlnx-sf; do [[ -x $payload/$binary ]]; done
[[ -f $payload/install-doca-openvswitch.sh ]]
if [[ -f $payload/cni-image.tar.gz ]]; then
  [[ -f $payload/cni-image.ref && -f $payload/cni-image.id && -f $payload/image-files.sha256 && -x $payload/ovs-stock-rebuilt ]]
fi
# The caller verifies installed vm/daemon identity and absence of earlier tests.
exec 9>/tmp/nico-cni-attachment.lock
flock -n 9 || { echo 'another focused CNI run is active' >&2; exit 1; }
source "$slice_dir/disposable-lifecycle.sh"
run_disposable
