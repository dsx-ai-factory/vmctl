#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/nico-local-defaults
. /etc/vm/environment
: "${BMC_MAC:?BMC_MAC is required}"
: "${BMC_MACHINE_ROLE:?BMC_MACHINE_ROLE is required}"
: "${BMC_INSTANCE_INDEX:?BMC_INSTANCE_INDEX is required}"
: "${NICO_BMC_IMAGE:?NICO_BMC_IMAGE is required}"

case "$BMC_MACHINE_ROLE" in host|dpu) ;; *) echo "invalid BMC_MACHINE_ROLE" >&2; exit 2 ;; esac
case "$BMC_INSTANCE_INDEX" in *[!0-9]*|'') echo "invalid BMC_INSTANCE_INDEX" >&2; exit 2 ;; esac

interface_for_mac() {
  wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
  for address_file in /sys/class/net/*/address; do
    [ "$(cat "$address_file")" = "$wanted" ] || continue
    basename "$(dirname "$address_file")"
    return 0
  done
  return 1
}

interface=$(interface_for_mac "$BMC_MAC") || {
  echo "BMC interface with MAC $BMC_MAC was not found" >&2
  exit 1
}
for attempt in $(seq 1 300); do
  if ip -4 -o address show dev "$interface" scope global | grep -q .; then
    break
  fi
  [ "$attempt" -ne 300 ] || { echo "timed out waiting for NICo DHCP lease on $interface" >&2; exit 1; }
  sleep 2
done

registry=${NICO_BMC_IMAGE%%/*}
case "$registry" in
  *.*|*:*|localhost)
    printf '%s\n' '[[registry]]' "location = \"$registry\"" 'insecure = true' \
      >/etc/containers/registries.conf.d/nico-local.conf
    ;;
esac
podman pull "$NICO_BMC_IMAGE"
touch /run/vm-nico-bmc-ready
set -- \
  --port 8443 \
  --machine-role "$BMC_MACHINE_ROLE" \
  --state-backend internal \
  --hardware-profile generic_ami \
  --dpu-count 1 \
  --instance-index "$BMC_INSTANCE_INDEX"
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  set -- "$@" --dpu-index 0
fi
exec podman run --rm --replace --name nico-bmc --network host "$NICO_BMC_IMAGE" "$@"
