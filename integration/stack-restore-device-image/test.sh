#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: MIT
set -euo pipefail
here=$(cd -- "$(dirname -- "$0")" && pwd)
: "${VM_CHECKPOINT_TEST_OUTPUT:?Set a new private evidence directory}"
mkdir -m 0700 "$VM_CHECKPOINT_TEST_OUTPUT"
fixed=$(mktemp -d "$here/fixed-XXXXXX")
cleanup(){
 result=$?
 trap - EXIT
 vm stack down --force checkpoint-image || result=1
 rm -rf -- "$fixed"
 exit "$result"
}
trap cleanup EXIT
cp "$here/device/go.mod" "$fixed/go.mod"
sed 's/const canRestore = false/const canRestore = true/' "$here/device/main.go" > "$fixed/main.go"
vm devices build "$here/device" --tag localhost/checkpoint-image:test
vm devices build "$fixed" --tag localhost/checkpoint-image:fixed
vm stack up -f "$here/stack.yaml"
vm shell checkpoint-image-node -- sudo python3 - program < "$here/program.py"
vm shell checkpoint-image-node -- cat /proc/sys/kernel/random/boot_id > "$VM_CHECKPOINT_TEST_OUTPUT/boot-before.txt"
vm shell checkpoint-image-node -- sh -ceu 'printf "image-checkpoint-proof\n" > /dev/shm/checkpoint-proof'
export VM_STACK_SNAPSHOT_PASSWORD=fixture-password-not-a-secret
vm stack snapshot checkpoint-image --output "$VM_CHECKPOINT_TEST_OUTPUT/snapshot"
sha256sum "$VM_CHECKPOINT_TEST_OUTPUT/snapshot/bundle.json" "$VM_CHECKPOINT_TEST_OUTPUT/snapshot"/*.age > "$VM_CHECKPOINT_TEST_OUTPUT/original.sha256"
vm stack down --force checkpoint-image
if vm stack restore "$VM_CHECKPOINT_TEST_OUTPUT/snapshot" > "$VM_CHECKPOINT_TEST_OUTPUT/old-restore.log" 2>&1; then
 printf 'old decoder unexpectedly restored\n' >&2
 exit 1
fi
python3 - "$VM_CHECKPOINT_TEST_OUTPUT" <<'PYINNER'
import pathlib,sys,re
p=pathlib.Path(sys.argv[1])
text=(p/'old-restore.log').read_text()
paths=[pathlib.Path(s) for s in re.findall(r'QEMU log: (.+)',text)]
for path in paths:
    if path.is_file(): text+='\n'+path.read_text()
assert 'fixture old decoder rejects saved state' in text,text[-3000:]
PYINNER
vm stack down --force checkpoint-image
vm stack restore "$VM_CHECKPOINT_TEST_OUTPUT/snapshot" --device-image checkpoint-image/nic=localhost/checkpoint-image:fixed
deadline=$((SECONDS+90))
until vm shell checkpoint-image-node -- true >/dev/null 2>&1; do
 ((SECONDS<deadline)) || { printf 'restored SSH did not reconnect\n' >&2; exit 1; }
 sleep 1
done
vm shell checkpoint-image-node -- cat /proc/sys/kernel/random/boot_id > "$VM_CHECKPOINT_TEST_OUTPUT/boot-after.txt"
cmp "$VM_CHECKPOINT_TEST_OUTPUT/boot-before.txt" "$VM_CHECKPOINT_TEST_OUTPUT/boot-after.txt"
vm shell checkpoint-image-node -- sh -ceu 'test "$(cat /dev/shm/checkpoint-proof)" = image-checkpoint-proof'
vm shell checkpoint-image-node -- sudo python3 - check < "$here/program.py"
sha256sum --check "$VM_CHECKPOINT_TEST_OUTPUT/original.sha256"
manifest=$(vm stack list | awk '$1=="checkpoint-image" {print $2}')
test -n "$manifest"
grep -q 'localhost/checkpoint-image@sha256:' "$manifest"
vm inspect checkpoint-image-node > "$VM_CHECKPOINT_TEST_OUTPUT/before-up.json"
vm stack up -f "$manifest"
vm inspect checkpoint-image-node > "$VM_CHECKPOINT_TEST_OUTPUT/after-up.json"
python3 - "$VM_CHECKPOINT_TEST_OUTPUT" <<'PYUP'
import json,pathlib,sys
p=pathlib.Path(sys.argv[1])
a=json.loads((p/'before-up.json').read_text()); b=json.loads((p/'after-up.json').read_text())
assert a['runtime']['pid']==b['runtime']['pid'], 'stack up restarted the restored machine'
PYUP
printf 'PASS: same protected snapshot restored with replacement decoder, guest RAM and device register preserved\n'
