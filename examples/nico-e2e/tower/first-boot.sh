#!/bin/sh
set -eu

state_dir=/var/lib/nico-tower
install -d -m 0700 "$state_dir"
rm -f "$state_dir/ready" "$state_dir/failed"

failed() {
  status=$?
  printf '%s\n' "NICo tower deployment failed with status $status" >"$state_dir/failed"
  exit "$status"
}
trap failed EXIT

. /etc/vm/environment
: "${NICO_TOWER_TOKEN:?NICO_TOWER_TOKEN is required}"
: "${NICO_IMAGE_REGISTRY:?NICO_IMAGE_REGISTRY is required}"
: "${NICO_CORE_IMAGE_TAG:?NICO_CORE_IMAGE_TAG is required}"
: "${NICO_REST_IMAGE_TAG:?NICO_REST_IMAGE_TAG is required}"
: "${NICO_DPU_ADAPTER_TOKEN:?NICO_DPU_ADAPTER_TOKEN is required}"

/opt/nico/bin/deploy
touch "$state_dir/ready"
trap - EXIT
