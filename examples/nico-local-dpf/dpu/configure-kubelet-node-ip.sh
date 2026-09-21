#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

ip_command=${NICO_LOCAL_IP_COMMAND:-ip}
interface=${NICO_LOCAL_DPU_KUBELET_INTERFACE:-oob_net0}
defaults_file=${NICO_LOCAL_DPU_KUBELET_DEFAULTS:-/etc/default/kubelet}
attempts=${NICO_LOCAL_DPU_KUBELET_NODE_IP_ATTEMPTS:-30}
retry_delay=${NICO_LOCAL_DPU_KUBELET_NODE_IP_RETRY_DELAY:-2}

case "$interface" in
  *[!A-Za-z0-9_.-]*|'') echo "invalid DPU kubelet interface" >&2; exit 2 ;;
esac
case "$attempts:$retry_delay" in
  *[!0-9:]*|:*|*:) echo "invalid DPU kubelet address retry configuration" >&2; exit 2 ;;
esac
[ "$attempts" -gt 0 ] || {
  echo "DPU kubelet address attempts must be greater than zero" >&2
  exit 2
}

attempt=1
address_count=0
node_ip=
while [ "$attempt" -le "$attempts" ]; do
  addresses=$(
    "$ip_command" -4 -o address show dev "$interface" scope global |
      awk '{sub(/\/.*/, "", $4); if (NF) print $4}'
  )
  set -f
  # IPv4 addresses contain no shell metacharacters; word splitting lets us
  # reject both a missing address and ambiguous multi-address configuration.
  # shellcheck disable=SC2086
  set -- $addresses
  set +f
  address_count=$#
  if [ "$address_count" -eq 1 ]; then
    node_ip=$1
    break
  fi
  [ "$attempt" -eq "$attempts" ] || sleep "$retry_delay"
  attempt=$((attempt + 1))
done

[ -n "$node_ip" ] || {
  echo "expected exactly one global IPv4 address on $interface; found $address_count" >&2
  exit 1
}
printf '%s\n' "$node_ip" | awk -F. '
  NF != 4 { exit 1 }
  { for (i = 1; i <= 4; i++) if ($i !~ /^[0-9]+$/ || $i > 255) exit 1 }
' || {
  echo "invalid IPv4 address on $interface: $node_ip" >&2
  exit 1
}

defaults_dir=${defaults_file%/*}
[ "$defaults_dir" != "$defaults_file" ] || {
  echo "DPU kubelet defaults path must include a directory" >&2
  exit 2
}
install -d -m 0755 "$defaults_dir"
temporary=$(mktemp "$defaults_file.XXXXXX")
cleanup() {
  rm -f -- "$temporary"
}
trap cleanup EXIT HUP INT TERM
if [ -f "$defaults_file" ]; then
  awk '!/^[[:space:]]*KUBELET_EXTRA_ARGS=/' "$defaults_file" >"$temporary"
fi
# HBN attaches 17 SF interfaces. RDMA namespace/sysfs work under ARM emulation
# can exceed kubelet's default four-minute sandbox deadline and trigger costly
# cleanup/retry cycles. CRI sandbox creation gets twice this request timeout.
printf 'KUBELET_EXTRA_ARGS="--node-ip=%s --runtime-request-timeout=10m"\n' "$node_ip" >>"$temporary"
chmod 0644 "$temporary"
mv -f -- "$temporary" "$defaults_file"
trap - EXIT HUP INT TERM

printf 'configured kubelet node IP %s from %s\n' "$node_ip" "$interface"
