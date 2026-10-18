#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 && -d $1 ]] || { echo 'usage: install-ovs-cni.sh LINKED_BUILD_DIRECTORY' >&2; exit 2; }
artifacts=$(realpath -- "$1")
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-vm}
for file in cni-image.tar.gz cni-image.id cni-image.ref; do
  [[ -s $artifacts/$file ]] || { echo "missing CNI build artifact: $artifacts/$file" >&2; exit 1; }
done
[[ $(bash "$repo_root/library/nico/lab/build/cni-image/archive-config-id.sh" "$artifacts/cni-image.tar.gz") == "$(<"$artifacts/cni-image.id")" ]] || {
  echo 'packaged CNI archive identity mismatch' >&2; exit 1;
}
guest_work=$("$VM_BIN" shell nico-local-dpf-nico -- mktemp -d /tmp/nico-cni-install.XXXXXXXX)
[[ $guest_work =~ ^/tmp/nico-cni-install\.[a-zA-Z0-9]{8}$ ]] || {
  echo 'invalid guest CNI workspace path' >&2; exit 1;
}
cleanup() {
  local status=$?
  trap - EXIT
  if ! "$VM_BIN" shell nico-local-dpf-nico -- sudo rm -r -- "$guest_work"; then
    echo "failed to remove guest CNI workspace: $guest_work" >&2; status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
tar -C "$repo_root/library/nico/lab/build/cni-image" -cf - publish.sh archive-config-id.sh \
  -C "$artifacts" cni-image.tar.gz cni-image.id cni-image.ref |
  "$VM_BIN" shell nico-local-dpf-nico -- tar -C "$guest_work" -xf -
"$VM_BIN" shell nico-local-dpf-nico -- sudo bash "$guest_work/publish.sh" "$guest_work"
image=$("$VM_BIN" shell nico-local-dpf-nico -- cat "$guest_work/cni-cluster.ref")
VM_BIN="$VM_BIN" KUBECTL_BIN="$example_dir/guest-kubectl.sh" \
  bash "$repo_root/library/nico/lab/build/configure-ovs-cni.sh" "$image"
printf '%s\n' "$image" > "$artifacts/cni-cluster.ref"
echo 'CNI publication and owner selection complete; DPF rollout is verified separately.'
