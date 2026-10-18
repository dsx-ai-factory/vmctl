#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

repo_root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../../../.." && pwd)
configure_runtime=$repo_root/library/nico/control-plane/build/configure-runtime.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT

mkdir -p "$fixture/bin" "$fixture/network" "$fixture/sys/class/net"
for mapping in \
  admin0:02:00:00:00:00:01:nico-vm-admin \
  oob0:02:00:00:00:00:03:nico-vm-oob \
  fabric0:02:00:00:00:00:02:nico-vm-fabric; do
  interface=${mapping%%:*}
  remainder=${mapping#*:}
  bridge=${mapping##*:}
  mac=${remainder%:*}
  mkdir -p "$fixture/sys/class/net/$interface"
  printf '%s\n' "$mac" >"$fixture/sys/class/net/$interface/address"
  ln -s "../../$bridge" "$fixture/sys/class/net/$interface/master"
done
for bridge in nico-vm-admin nico-vm-oob nico-vm-fabric; do
  mkdir -p "$fixture/sys/class/net/$bridge"
done

cat >"$fixture/environment" <<'EOF'
NICO_ADMIN_MAC=02:00:00:00:00:01
NICO_OOB_MAC=02:00:00:00:00:03
NICO_FABRIC_MAC=02:00:00:00:00:02
NICO_ADMIN_ADDRESS=192.168.49.250/24
NICO_NETWORK_MTU=1500
EOF
cat >"$fixture/bin/ip" <<'EOF'
#!/bin/sh
set -eu
printf 'ip %s\n' "$*" >>"$VM_NICO_TEST_CALLS"
case "$*" in
  'link show dev nico-vm-admin'|\
  'link show dev nico-vm-oob'|\
  'link show dev nico-vm-fabric'|\
  '-d link show dev nico-vm-admin'|\
  '-d link show dev nico-vm-oob'|\
  '-d link show dev nico-vm-fabric') printf ' bridge ' ;;
esac
EOF
cat >"$fixture/bin/iptables" <<'EOF'
#!/bin/sh
set -eu
printf '%s %s\n' "$(basename "$0")" "$*" >>"$VM_NICO_TEST_CALLS"
case "$*" in *' -C '*) exit 1 ;; esac
EOF
cp "$fixture/bin/iptables" "$fixture/bin/ip6tables"
chmod +x "$fixture/bin/ip" "$fixture/bin/iptables" "$fixture/bin/ip6tables"

calls=$fixture/calls
PATH="$fixture/bin:$PATH" \
VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
VM_NICO_SYSTEMD_NETWORK_DIR="$fixture/network" \
VM_NICO_SYS_CLASS_NET="$fixture/sys/class/net" \
VM_NICO_TEST_CALLS="$calls" \
  sh "$configure_runtime"

for role in admin oob fabric; do
  test -s "$fixture/network/05-vm-nico-$role.netdev"
  test -s "$fixture/network/05-vm-nico-$role.network"
  test -s "$fixture/network/05-vm-nico-$role-port.network"
  grep -Fqx 'KeepConfiguration=yes' \
    "$fixture/network/05-vm-nico-$role.network"
done
grep -Fqx 'Address=192.168.49.250/24' \
  "$fixture/network/05-vm-nico-admin.network"
grep -Fqx 'MACAddress=02:00:00:00:00:03' \
  "$fixture/network/05-vm-nico-oob-port.network"
grep -Fqx 'Bridge=nico-vm-oob' \
  "$fixture/network/05-vm-nico-oob-port.network"
grep -Fqx 'MACAddress=02:00:00:00:00:02' \
  "$fixture/network/05-vm-nico-fabric-port.network"
grep -Fqx 'Bridge=nico-vm-fabric' \
  "$fixture/network/05-vm-nico-fabric-port.network"

# A networkd restart chooses the first matching .network file. These 05-
# definitions must precede the generic 10-netplan-runtime.network that caused
# the retained Spark lab to detach its physical bridge ports.
for role in admin oob fabric; do
  test "05-vm-nico-$role-port.network" \< '10-netplan-runtime.network'
done

echo 'NICo runtime bridge membership is persistent across networkd restarts.'
