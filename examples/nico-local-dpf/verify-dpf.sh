#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$example_dir/topology.sh"
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-2700}

host_kube() {
  VM_BIN="$VM_BIN" timeout 30s "$example_dir/guest-kubectl.sh" --request-timeout=20s "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" timeout 30s "$example_dir/guest-dpu-kubectl.sh" --request-timeout=20s "$@"
}

. "$example_dir/dpu/wait-dpf-health.sh"

operator_config=$(host_kube get dpfoperatorconfig/dpfoperatorconfig \
  -n "$namespace" -o json)
if printf '%s' "$operator_config" | \
    jq -e '(.spec.overrides.paused // false) == true' >/dev/null; then
  echo "DPF operator reconciliation is paused" >&2
  exit 1
fi

service_controller=$(host_kube get deployment/dpuservice-controller-manager \
  -n "$namespace" -o json)
printf '%s' "$service_controller" | jq -e '
  (.spec.replicas // 0) > 0 and
  (.status.readyReplicas // 0) == .spec.replicas and
  (.status.availableReplicas // 0) == .spec.replicas
' >/dev/null || {
  echo "DPF service reconciliation controller is not fully available" >&2
  exit 1
}

credentials=$(host_kube get dpuservicecredentialrequests -n "$namespace" -o json)
now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
printf '%s' "$credentials" | jq -e --arg now "$now" '
  .items | length > 0 and all(.[];
    any(.status.conditions[]?;
      .type == "Ready" and .status == "True") and
    (.status.expirationTimestamp // "") > $now)
' >/dev/null || {
  echo "DPF service credentials are not Ready with unexpired tokens" >&2
  exit 1
}

: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
printf '%s' "$operator_config" | jq -e --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" \
  '.spec.ovsCNI.cni.image == $image' >/dev/null || {
  echo 'DPF operator does not select the validated OVS CNI image' >&2
  exit 1
}
deployments=$(host_kube get dpudeployments -n "$namespace" -o json)
owner=$(printf '%s' "$deployments" | jq -er '[.items[] | select(.spec.services["doca-hbn"] != null)] |
  if length == 1 then .[0] else error("expected one HBN deployment") end')
flavor_name=$(printf '%s' "$owner" | jq -er '.spec.dpus.flavor')
flavor=$(host_kube get "dpuflavor/$flavor_name" -n "$namespace" -o json)
budget=$(jq -cn --argjson deployment "$owner" --argjson flavor "$flavor" \
  '{deployment:$deployment,flavor:$flavor}' | python3 "$example_dir/dpu/sf-budget.py")
configured_sf=$(printf '%s' "$budget" | jq -er .configured)
wait_for_dpf_health
printf '%s' "$node_json" | jq -e --argjson count "$NICO_LOCAL_HOST_COUNT" -f "$example_dir/dpu/routable-nodes.jq" >/dev/null || {
  echo 'DPU nodes must advertise unique OOB InternalIP addresses, not QEMU NAT addresses' >&2
  exit 1
}

printf '%s' "$node_json" | jq -e --argjson count "$NICO_LOCAL_HOST_COUNT" --argjson configured "$configured_sf" \
  -f "$example_dir/dpu/native-sf-resources.jq" >/dev/null || {
  echo 'Every DPU node must advertise healthy native SF resources covering its selected flavor' >&2
  exit 1
}
for number in $host_numbers; do
  capacity=$("$VM_BIN" shell "nico-local-dpf-dpu-$number" -- sudo sh -s \
    <"$example_dir/dpu/native-sf-capacity.sh")
  "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- sudo sh -s -- "$capacity" <<'NATIVE_SFS'
set -eu
capacity=$1
test ! -d /sys/module/mlx5_ib
count=0
for auxiliary in /sys/bus/auxiliary/devices/mlx5_core.sf.*; do
  test -f "$auxiliary/sfnum"
  test "$(basename "$(readlink -f "$auxiliary/driver")")" = mlx5_core.sf
  count=$((count + 1))
done
test "$count" -eq "$capacity"
devlink -j port show | jq -e --argjson capacity "$capacity" '
  [.port[] | select(.flavour == "pcisf")] |
  length == $capacity and all(.[]; .function.opstate == "attached")' >/dev/null
NATIVE_SFS
done

[ "$(printf '%s' "$deployments" | jq '.items | length')" -ge 1 ] || {
  echo "NICo did not create a DPF DPUDeployment" >&2
  exit 1
}
referenced_bfbs=$(printf '%s' "$deployments" | jq -c '
  [.items[].spec.dpus.bfb // empty] | unique
')
[ "$(printf '%s' "$referenced_bfbs" | jq 'length')" -eq 1 ] || {
  echo "NICo DPUDeployments do not reference one unambiguous BFB" >&2
  printf '%s\n' "$referenced_bfbs" | jq -r '.[]' >&2
  exit 1
}
bfb_name=$(printf '%s' "$referenced_bfbs" | jq -r '.[0]')
bfb_json=$(host_kube get "bfb/$bfb_name" -n "$namespace" -o json)
printf '%s' "$bfb_json" | jq -e '
  .spec.url |
  test("^http://nico-pxe-external\\.nico-system\\.svc\\.cluster\\.local:8080/public/blobs/internal/dpu-image/layers/[0-9a-f]{64}/disk\\.bfb$")
' >/dev/null || {
  echo "NICo DPUDeployment does not reference a BFB created from the built DPU image" >&2
  printf 'referenced BFB: %s\n' "$bfb_name" >&2
  exit 1
}
[ "$(host_kube get dpuservices -n "$namespace" -o json | jq '.items | length')" -ge 6 ] || {
  echo "NICo did not create the six mandatory DPUService objects" >&2
  exit 1
}

expected_images='forge-dpu-agent forge-dhcp-server carbide-fmds otelcol-contrib'
service_deadline=$(( $(date +%s) + wait_seconds ))
for image in $expected_images; do
  found=false
  while [ "$(date +%s)" -lt "$service_deadline" ]; do
    if dpu_kube get pods -A -o json |
      jq -e --arg image "/$image:nico-local" --argjson count "$NICO_LOCAL_HOST_COUNT" \
        -f "$example_dir/dpu/ready-service-nodes.jq" \
        >/dev/null; then
      found=true
      break
    fi
    sleep 2
  done
  [ "$found" = true ] || {
    echo "DPF did not make the NICo service image $image Ready on all $NICO_LOCAL_HOST_COUNT nodes" >&2
    if ! dpu_kube get pods -A -o wide >&2; then
      echo "warning: could not collect DPF tenant pod diagnostics" >&2
    fi
    exit 1
  }
done

agent_pods=$(dpu_kube get pods -n "$namespace" \
  -l app.kubernetes.io/name=nico-dpu-agent -o json)
for number in $host_numbers; do
  "$VM_BIN" shell "nico-local-dpf-dpu-$number" -- \
    sudo test -s /var/lib/nico-local/dpf-firmware-media.sha256
  node=$(printf 'node-02-00-00-%02d-00-04-device-02-00-00-%02d-00-01' "$number" "$number")
  agent_ip=$(printf '%s' "$agent_pods" | jq -er --arg node "$node" '
    [.items[] | select(.spec.nodeName == $node and .metadata.deletionTimestamp == null) |
      select(any(.status.containerStatuses[]?; .name == "nico-dpu-agent" and .ready)) |
      .status.podIP | select(. != null)] |
    if length == 1 then .[0] else error("expected one Ready DPU agent per node") end
  ')
  metrics=$("$VM_BIN" shell "nico-local-dpf-dpu-$number" -- \
    curl --fail --silent --show-error --max-time 5 "http://$agent_ip:8888/metrics")
  printf '%s\n' "$metrics" | awk -f "$example_dir/dpu/external-fmds.awk" || {
    echo "DPU $number is not using external FMDS; pod readiness alone is insufficient" >&2
    echo '  hint: inspect the agent startup log and FMDS availability before restarting the affected agent' >&2
    exit 1
  }
done

echo "DPF's selected BFB and bf.cfg provisioned $NICO_LOCAL_HOST_COUNT OperationalReady DPU nodes with a stable OVS rollout, all four local NICo service workloads Ready and external FMDS connected"
