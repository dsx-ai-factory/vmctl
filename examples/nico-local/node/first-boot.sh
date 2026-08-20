#!/bin/sh
set -eu

. /etc/vm/environment
: "${ENDPOINT_MAC:?ENDPOINT_MAC is required}"
: "${ENDPOINT_ADDRESS:?ENDPOINT_ADDRESS is required}"
ENDPOINT_INTERFACE=${ENDPOINT_INTERFACE:-fabric0}

interface_for_mac() {
  wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
  for address_file in /sys/class/net/*/address; do
    [ "$(cat "$address_file")" = "$wanted" ] || continue
    basename "$(dirname "$address_file")"
    return 0
  done
  return 1
}

configure_static() {
  mac=$1
  name=$2
  address=$3
  current=$(interface_for_mac "$mac") || {
    echo "interface with MAC $mac was not found" >&2
    exit 1
  }
  if [ "$current" != "$name" ]; then
    ip link set dev "$current" down
    ip link set dev "$current" name "$name"
  fi
  ip address flush dev "$name"
  ip address add "$address" dev "$name"
  ip link set dev "$name" up
}

configure_static "$ENDPOINT_MAC" "$ENDPOINT_INTERFACE" "$ENDPOINT_ADDRESS"
if [ -n "${ENDPOINT_MANAGEMENT_MAC:-}" ] || [ -n "${ENDPOINT_MANAGEMENT_ADDRESS:-}" ]; then
  : "${ENDPOINT_MANAGEMENT_MAC:?ENDPOINT_MANAGEMENT_MAC is required}"
  : "${ENDPOINT_MANAGEMENT_ADDRESS:?ENDPOINT_MANAGEMENT_ADDRESS is required}"
  configure_static "$ENDPOINT_MANAGEMENT_MAC" admin0 "$ENDPOINT_MANAGEMENT_ADDRESS"
fi

touch /run/vm-nico-local-node-ready
