#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

efibootmgr=$fixture/efibootmgr
state_directory=$fixture/state
calls=$fixture/calls

cat >"$efibootmgr" <<'EOF'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VM_NICO_TEST_CALLS"
case "$*" in
  -v)
    printf '%s\n' \
      'Boot0001* UEFI Misc Device' \
      'Boot0003* UEFI PXEv4 (MAC:020000010002) PciRoot(0x0)' \
      'Boot0004* UEFI PXEv6 (MAC:020000010002) PciRoot(0x0)' \
      'Boot0005* UEFI HTTPv4 (MAC:020000010002) PciRoot(0x0)'
    ;;
  '--bootnext 0005') ;;
  *) exit 2 ;;
esac
EOF
chmod 0755 "$efibootmgr"

PATH="$fixture:$PATH" \
VM_NICO_HOST_PXE_STATE_DIRECTORY=$state_directory \
VM_NICO_SYNC_BINARY=/bin/true \
VM_NICO_TEST_CALLS=$calls \
  "$example_dir/host/stage-pxe-boot.sh" 02:00:00:01:00:02

test "$(sed -n '1p' "$calls")" = -v
test "$(sed -n '2p' "$calls")" = '--bootnext 0005'
test "$(wc -l <"$calls")" -eq 2
test -f "$state_directory/pxe-boot-staged"

VM_NICO_EFIBOOTMGR_BINARY=$efibootmgr \
VM_NICO_HOST_PXE_STATE_DIRECTORY=$state_directory \
VM_NICO_SYNC_BINARY=/bin/true \
VM_NICO_TEST_CALLS=$calls \
  "$example_dir/host/stage-pxe-boot.sh" 02:00:00:01:00:02
test "$(wc -l <"$calls")" -eq 2

missing_state=$fixture/missing-state
if VM_NICO_EFIBOOTMGR_BINARY=$efibootmgr \
    VM_NICO_HOST_PXE_STATE_DIRECTORY=$missing_state \
    VM_NICO_SYNC_BINARY=/bin/true \
    VM_NICO_TEST_CALLS=$calls \
    "$example_dir/host/stage-pxe-boot.sh" 02:00:00:01:00:99 \
    >"$fixture/missing-output" 2>&1; then
  printf 'host PXE staging unexpectedly accepted a missing UEFI entry\n' >&2
  exit 1
fi
grep -Fq 'UEFI HTTPv4 boot entry was not found' "$fixture/missing-output"

printf 'NICo-local host boot staging selects NICo-compatible HTTPv4 over PXEv4.\n'
