#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: MIT
set -euo pipefail
here=$(cd -- "$(dirname -- "$0")" && pwd)
: "${VM_CHECKPOINT_TEST_OUTPUT:?Set a new private evidence directory}"
: "${VM_BMC_VIRSH:?Set the matching compiled vm-bmc-virsh executable}"
umask 077
mkdir -m 0700 "$VM_CHECKPOINT_TEST_OUTPUT"
cleanup(){ result=$?; trap - EXIT; vm stack down --force checkpoint-media || result=1; exit "$result"; }
trap cleanup EXIT
vm stack -f "$here/vm.yaml" up
vm cp "$VM_BMC_VIRSH" checkpoint-media-bmc:/tmp/vm-bmc-virsh
vm shell checkpoint-media-bmc -- chmod 0755 /tmp/vm-bmc-virsh
vm shell checkpoint-media-bmc -- python3 - <<'PY'
import pathlib
for slot in range(2):
 pathlib.Path('/tmp/checkpoint-slot-'+str(slot)).write_bytes(('checkpoint-media-slot-'+str(slot)).encode().ljust(4096,b'0'))
PY
for slot in 0 1; do
 vm shell checkpoint-media-bmc -- /tmp/vm-bmc-virsh media-import power-target "/tmp/checkpoint-slot-$slot" > "$VM_CHECKPOINT_TEST_OUTPUT/media-$slot.json"
 id=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["id"])' "$VM_CHECKPOINT_TEST_OUTPUT/media-$slot.json")
 vm shell checkpoint-media-bmc -- /tmp/vm-bmc-virsh media-insert power-target "$id"
done
# Managed insert updates next-boot hardware intent; restart through vm so both
# media are attached to QEMU before we capture its running execution state.
vm restart --force checkpoint-media-node
wait_guest(){
 deadline=$((SECONDS+120))
 until vm shell "$1" -- true >/dev/null 2>&1; do
  ((SECONDS<deadline)) || { echo "SSH did not reconnect: $1" >&2;return 1; }
  sleep 1
 done
}
wait_guest checkpoint-media-node
bmc=$(vm inspect checkpoint-media-bmc | python3 -c 'import json,sys;print(json.load(sys.stdin)["id"])')
node=$(vm inspect checkpoint-media-node | python3 -c 'import json,sys;print(json.load(sys.stdin)["id"])')
vm shell checkpoint-media-node -- sudo python3 - program "$bmc" "$node" < "$here/guest.py"
vm stack snapshot checkpoint-media --output "$VM_CHECKPOINT_TEST_OUTPUT/snapshot" --insecure
vm unpause checkpoint-media-node
vm unpause checkpoint-media-bmc
vm shell checkpoint-media-node -- sudo python3 - check < "$here/guest.py"
vm stack down --force checkpoint-media
vm stack restore "$VM_CHECKPOINT_TEST_OUTPUT/snapshot"
wait_guest checkpoint-media-node
wait_guest checkpoint-media-bmc
vm shell checkpoint-media-node -- sudo python3 - check < "$here/guest.py"
vm shell checkpoint-media-bmc -- /tmp/vm-bmc-virsh media-state power-target > "$VM_CHECKPOINT_TEST_OUTPUT/media-after.json"
python3 - "$VM_CHECKPOINT_TEST_OUTPUT" <<'PY'
import json,pathlib,sys
p=pathlib.Path(sys.argv[1])
expected={json.loads((p/('media-'+str(i)+'.json')).read_text())['id'] for i in range(2)}
actual=json.loads((p/'media-after.json').read_text())
assert {v['id'] for v in actual}==expected
assert all(v['inserted'] for v in actual)
print('PASS: BMC catalog and inserted media identities retained after restore')
PY
