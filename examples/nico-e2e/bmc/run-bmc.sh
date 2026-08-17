#!/bin/sh
set -eu

. /etc/vm/environment
: "${BMC_MACHINE_ROLE:?BMC_MACHINE_ROLE is required}"
: "${BMC_INSTANCE_INDEX:?BMC_INSTANCE_INDEX is required}"
: "${NICO_BMC_IMAGE:?NICO_BMC_IMAGE is required}"

case "$BMC_MACHINE_ROLE" in host|dpu) ;; *) echo "invalid BMC_MACHINE_ROLE" >&2; exit 2 ;; esac
case "$BMC_INSTANCE_INDEX" in *[!0-9]*|'') echo "invalid BMC_INSTANCE_INDEX" >&2; exit 2 ;; esac

for attempt in $(seq 1 300); do
  if ip -4 route get 10.121.0.160 >/dev/null 2>&1; then
    break
  fi
  [ "$attempt" -ne 300 ] || { echo "timed out waiting for NICo DHCP lease" >&2; exit 1; }
  sleep 2
done

podman pull "$NICO_BMC_IMAGE"
touch /run/vm-nico-bmc-ready
set -- \
  --port 443 \
  --machine-role "$BMC_MACHINE_ROLE" \
  --state-backend internal \
  --hardware-profile generic_ami \
  --dpu-count 1 \
  --instance-index "$BMC_INSTANCE_INDEX"
if [ "$BMC_MACHINE_ROLE" = dpu ]; then
  # bmc-mock rejects --dpu-index for host BMCs. Only a DPU BMC
  # identifies which DPU it represents within its paired host.
  set -- "$@" --dpu-index 0
fi
exec podman run --rm --name nico-bmc --network host "$NICO_BMC_IMAGE" "$@"
