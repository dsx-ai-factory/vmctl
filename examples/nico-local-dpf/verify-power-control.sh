#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
number=${1:-1}
role=${2:-dpu}
BMC_USERNAME=${NICO_LOCAL_BMC_USERNAME:-root}
BMC_PASSWORD=${NICO_LOCAL_BMC_PASSWORD:-0penBmc}

case "$number" in [1-8]) ;; *) echo "usage: $0 [1..$NICO_LOCAL_HOST_COUNT] [dpu]" >&2; exit 2 ;; esac
[ "$number" -le "$NICO_LOCAL_HOST_COUNT" ] || { echo 'host is outside the configured topology' >&2; exit 2; }
case "$role" in
  dpu) system_id=Bluefield ;;
  *) echo "usage: $0 [1..$NICO_LOCAL_HOST_COUNT] [dpu]" >&2; exit 2 ;;
esac
target="nico-local-dpf-$role-$number"
bmc="nico-local-dpf-$role-bmc-$number"

before=$($VM_BIN shell "$target" -- cat /proc/sys/kernel/random/boot_id)
$VM_BIN shell "$bmc" -- \
  curl --fail --silent --show-error --insecure \
    --user "$BMC_USERNAME:$BMC_PASSWORD" \
    --header 'Content-Type: application/json' \
    --request POST \
    --data '{"ResetType":"ForceRestart"}' \
    "https://127.0.0.1/redfish/v1/Systems/$system_id/Actions/ComputerSystem.Reset" >/dev/null

for attempt in $(seq 1 120); do
  if after=$($VM_BIN shell "$target" -- cat /proc/sys/kernel/random/boot_id 2>/dev/null) &&
    [ "$after" != "$before" ]; then
    for report_attempt in $(seq 1 60); do
      if $VM_BIN shell "$target" -- sudo sh -ec '
        if [ -f /etc/nico-local-doca-on ]; then
          test -f /run/nico-native-ovs-configured
          systemctl is-active --quiet ovs-vswitchd.service
          for port in p0 p1 hostpf0; do
            ofport=$(ovs-vsctl --timeout=2 get Interface "$port" ofport)
            case "$ofport" in ""|*[!0-9]*) exit 1;; esac
            [ "$ofport" -gt 0 ]
            port_error=$(ovs-vsctl --timeout=2 get Interface "$port" error)
            case "$port_error" in "[]"|\"\") ;; *) exit 1;; esac
          done
        else
          test -f /run/nico-local-host-link-ready
        fi
      ' 2>/dev/null; then
        echo "$target rebooted through its NICo-facing Redfish BMC and restored the modeled host link"
        exit 0
      fi
      sleep 2
    done
    echo "$target rebooted but its NICo hardware boundary did not recover" >&2
    exit 1
  fi
  sleep 2
done
echo "$target did not obtain a new boot ID after the Redfish ForceRestart" >&2
exit 1
