#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"

VM_BIN=${VM_BIN:-$(command -v vm || true)}
[ -n "$VM_BIN" ] && [ -x "$VM_BIN" ] || {
  echo "installed vm is unavailable in PATH" >&2
  exit 1
}

kube() {
  timeout --kill-after=5s 30s "$VM_BIN" shell nico-local-dpf-nico -- sudo -n \
    /snap/microk8s/current/kubectl \
    --kubeconfig /var/snap/microk8s/current/credentials/client.config "$@"
}

architecture=$(timeout --kill-after=5s 30s "$VM_BIN" shell nico-local-dpf-nico -- uname -m) || {
  echo "cannot determine control-plane architecture for ARM iPXE verification" >&2
  exit 1
}
[ "$architecture" = aarch64 ] || exit 0

relay_logs=$(kube logs -n nico-system deployment/nico-local-dhcp-relay -c relay)
tftp_logs=$(kube logs -n nico-system deployment/nico-pxe -c nico-local-tftp)
pxe_logs=$(kube logs -n nico-system deployment/nico-pxe -c nico-local-pxe-http-80)

if printf '%s\n' "$relay_logs" | grep -Eq 'fallback|host-qcow-imager'; then
  echo "ARM host boot activated the removed installer fallback" >&2
  exit 1
fi

for number in $host_numbers; do
  mac=$(printf '02:00:00:%02x:00:02' "$number")
  address=192.168.49.$((number + 4))
  for client in firmware ipxe; do
    printf '%s\n' "$relay_logs" |
      grep -F "served lab-local host DHCP client=$client mac=$mac lease=$address boot=aarch64/ipxe.efi" >/dev/null || {
        echo "ARM host $mac did not receive its deterministic $client DHCP lease" >&2
        exit 1
      }
  done
  printf '%s\n' "$tftp_logs" |
    grep -E "served aarch64/ipxe\\.efi .* to $address:" >/dev/null || {
      echo "ARM host $mac did not fetch the exact NICo aarch64/ipxe.efi NBP" >&2
      exit 1
    }
  printf '%s\n' "$pxe_logs" |
    grep -E "remote_ip=$address .*request_path=/api/v0/pxe/boot .*response_status=200" >/dev/null || {
      echo "ARM iPXE on $mac did not reach NICo's boot API successfully" >&2
      exit 1
    }
done

kube exec -n nico-system deployment/nico-pxe -c nico-local-tftp -- \
  grep -a -F '/api/v0/pxe/boot?buildarch=' /tftp/aarch64/ipxe.efi >/dev/null

echo "exact ARM iPXE received its second lease and reached NICo's boot API"
