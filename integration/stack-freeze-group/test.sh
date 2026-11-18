#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: MIT
set -euo pipefail
here=$(cd -- "$(dirname -- "$0")" && pwd)
: "${VM_CHECKPOINT_TEST_OUTPUT:?Set a new private evidence directory}"
mkdir -m 0700 "$VM_CHECKPOINT_TEST_OUTPUT"
cleanup(){
 result=$?
 trap - EXIT
 vm stack down --force checkpoint-group-compute || result=1
 vm stack down --force checkpoint-group-fabric || result=1
 exit "$result"
}
trap cleanup EXIT
vm stack -f "$here/fabric.yaml" up
vm stack -f "$here/compute.yaml" up
vm shell checkpoint-group-switch -- sudo python3 - program 02:00:00:60:01:02 192.0.2.2 < "$here/guest.py"
vm shell checkpoint-group-node -- sudo python3 - program 02:00:00:60:01:01 192.0.2.1 < "$here/guest.py"
vm shell checkpoint-group-node -- ping -c 3 -W 2 192.0.2.2
vm stack snapshot checkpoint-group-compute,checkpoint-group-fabric --output "$VM_CHECKPOINT_TEST_OUTPUT/snapshot" --insecure
vm stack down --force checkpoint-group-compute
vm stack down --force checkpoint-group-fabric
vm stack restore "$VM_CHECKPOINT_TEST_OUTPUT/snapshot"
for name in checkpoint-group-node checkpoint-group-switch; do
 deadline=$((SECONDS+90))
 until vm shell "$name" -- true >/dev/null 2>&1; do
  ((SECONDS<deadline)) || { echo "restored SSH did not reconnect: $name" >&2;exit 1; }
  sleep 1
 done
done
vm shell checkpoint-group-switch -- sudo python3 - check 02:00:00:60:01:02 192.0.2.2 < "$here/guest.py"
vm shell checkpoint-group-node -- sudo python3 - check 02:00:00:60:01:01 192.0.2.1 < "$here/guest.py"
vm shell checkpoint-group-node -- ping -c 3 -W 2 192.0.2.2
vm shell checkpoint-group-switch -- ping -c 3 -W 2 192.0.2.1
echo 'PASS: connected stacks restored together with separate SSH identities, default egress and fabric traffic'
