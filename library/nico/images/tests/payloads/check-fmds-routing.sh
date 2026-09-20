#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

case "${NICO_LIBRARY_ARCH:-x86_64}" in
  x86_64) routing_vm=fmds-arm; engine=podman ;;
  aarch64) routing_vm=nico-images; engine=docker ;;
  *) echo "unsupported NICo payload architecture: $NICO_LIBRARY_ARCH" >&2; exit 2 ;;
esac

# Check the VM kernel outside the container: user-mode emulation can report an
# ARM uname inside an ARM container while still forwarding to an x86 kernel.
vm shell "$routing_vm" -- sh -ec '
  if [ "$(uname -m)" != aarch64 ]; then
    echo "FMDS routing validation requires an ARM guest kernel" >&2
    exit 1
  fi
'

image=localhost:32000/nico/carbide-fmds:nico-local
vm shell nico-images -- sudo docker pull --platform linux/arm64 "$image"
if [[ "$routing_vm" != nico-images ]]; then
  # Transfer the built payload, not a base image or a replacement routing tool.
  # pipefail makes either export or import failure terminal.
  vm shell nico-images -- sudo docker image save --platform linux/arm64 "$image" |
    vm shell "$routing_vm" -- sudo podman load
fi
vm shell "$routing_vm" -- sudo "$engine" run --rm --platform linux/arm64 \
  --pull=never --network none --cap-drop=ALL --entrypoint /busybox/sh "$image" \
  -ec 'test -x "$(command -v ip)"; ip rule show >/dev/null; ip route show table 100 >/dev/null'
