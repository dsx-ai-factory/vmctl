#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$repo_root/build/bin/vm}
STATE_DIR=${VM_STATE_DIR:-$repo_root/.state}
WAIT_SECONDS=${NICO_LOCAL_VPC_WAIT_SECONDS:-600}

dpu_dataplane() {
  number=$1
  "$VM_BIN" --state-dir "$STATE_DIR" shell "nico-local-dpu-$number" -- sh -ec '
    curl --fail --silent --show-error --insecure \
      --header "Authorization: Bearer nico-local-dpu" \
      https://127.0.0.1:8765/v1/status
  ' | jq -c '. as $s | $s.revisions[$s.applied_revision].dataplane // null'
}

host_ping() {
  source=$1
  destination=$2
  "$VM_BIN" --state-dir "$STATE_DIR" shell "nico-local-host-$source" -- \
    ping -c 3 -W 1 "$destination" >/dev/null 2>&1
}

deadline=$(( $(date +%s) + WAIT_SECONDS ))
while :; do
  dataplane1=$(dpu_dataplane 1 2>/dev/null || printf 'null')
  dataplane2=$(dpu_dataplane 2 2>/dev/null || printf 'null')
  dataplane3=$(dpu_dataplane 3 2>/dev/null || printf 'null')
  vni1=$(printf '%s\n' "$dataplane1" | jq -r '.vni // empty')
  vni2=$(printf '%s\n' "$dataplane2" | jq -r '.vni // empty')
  vni3=$(printf '%s\n' "$dataplane3" | jq -r '.vni // empty')

  if [ -n "$vni1" ] && [ "$vni1" = "$vni2" ] && [ "$vni3" != "$vni1" ]; then
    "$VM_BIN" --state-dir "$STATE_DIR" shell nico-local-host-1 -- \
      sudo -n ip neigh flush dev host0 >/dev/null 2>&1 || true
    "$VM_BIN" --state-dir "$STATE_DIR" shell nico-local-host-3 -- \
      sudo -n ip neigh flush dev host0 >/dev/null 2>&1 || true
    if host_ping 1 10.123.0.12 && \
      ! host_ping 1 10.123.0.13 && \
      ! host_ping 3 10.123.0.11; then
      break
    fi
  fi

  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "VPC dataplane did not converge within ${WAIT_SECONDS}s" >&2
    printf 'dpu1=%s\ndpu2=%s\ndpu3=%s\n' "$dataplane1" "$dataplane2" "$dataplane3" >&2
    exit 1
  }
  sleep 5
done

for number in 1 2 3; do
  case $number in
    1) dataplane=$dataplane1 ;;
    2) dataplane=$dataplane2 ;;
    3) dataplane=$dataplane3 ;;
  esac
  if [ "$dataplane" = null ]; then
    if "$VM_BIN" --state-dir "$STATE_DIR" shell "nico-local-dpu-$number" -- \
      sudo -n ovs-vsctl br-exists br-vpc >/dev/null 2>&1; then
      echo "DPU $number has no NICo dataplane but still owns br-vpc" >&2
      exit 1
    fi
    continue
  fi
  flows=$("$VM_BIN" --state-dir "$STATE_DIR" shell "nico-local-dpu-$number" -- \
    sudo -n ovs-ofctl -O OpenFlow13 dump-flows br-vpc)
  if printf '%s\n' "$flows" | grep -Eq 'dl_vlan|mod_vlan_vid|strip_vlan|push_vlan|pop_vlan'; then
    echo "DPU $number unexpectedly programs host-side VLAN actions" >&2
    printf '%s\n' "$flows" >&2
    exit 1
  fi
done

echo "hosts 1 and 2 share VNI $vni1 and can communicate"
if [ -n "$vni3" ]; then
  echo "host 3 remains isolated on VNI $vni3"
else
  echo "host 3 remains isolated with no allocated dataplane"
fi
