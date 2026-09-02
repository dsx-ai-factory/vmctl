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

configured_marker=$fixture/host-configured
ready_marker=$fixture/host-ready
environment_file=$fixture/environment
generated_netplan=$fixture/50-vm-library.yaml
netplan=$fixture/netplan
ip=$fixture/ip
readiness_calls=$fixture/readiness-calls
VM_NICO_HOST_CONFIGURED_MARKER=$configured_marker \
VM_NICO_HOST_READY_MARKER=$ready_marker \
  "$example_dir/host/restore-ready.sh"
test ! -e "$ready_marker"

: >"$configured_marker"
printf '%s\n' 'ENDPOINT_ADDRESS=10.123.0.13/24' >"$environment_file"
: >"$generated_netplan"
cat >"$netplan" <<'EOF'
#!/bin/sh
set -eu
printf 'netplan %s\n' "$*" >>"$VM_NICO_TEST_CALLS"
test "$*" = apply
EOF
cat >"$ip" <<'EOF'
#!/bin/sh
set -eu
printf 'ip %s\n' "$*" >>"$VM_NICO_TEST_CALLS"
test "$*" = '-4 -o address show dev host0'
printf '%s\n' '2: host0    inet 10.123.0.13/24 scope global host0'
EOF
chmod 0755 "$netplan" "$ip"
VM_NICO_HOST_CONFIGURED_MARKER=$configured_marker \
VM_NICO_HOST_READY_MARKER=$ready_marker \
VM_NICO_HOST_ENVIRONMENT_FILE=$environment_file \
VM_NICO_HOST_GENERATED_NETPLAN=$generated_netplan \
VM_NICO_HOST_NETPLAN_BINARY=$netplan \
VM_NICO_HOST_IP_BINARY=$ip \
VM_NICO_TEST_CALLS=$readiness_calls \
  "$example_dir/host/restore-ready.sh"
test -f "$ready_marker"
test ! -e "$generated_netplan"
test "$(sed -n '1p' "$readiness_calls")" = 'netplan apply'
test "$(sed -n '2p' "$readiness_calls")" = 'ip -4 -o address show dev host0'
grep -Fqx 'ConditionPathExists=/var/lib/vm-nico-local-host/configured' \
  "$example_dir/host/vm-nico-local-host-ready.service"
grep -Fqx 'After=cloud-init-network.service network-online.target' \
  "$example_dir/host/vm-nico-local-host-ready.service"
grep -Fq 'systemctl enable vm-nico-local-host-ready.service' \
  "$example_dir/host/Image.pkr.hcl"

printf 'NICo-local host boot staging and reboot readiness are valid.\n'
