#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
VM_BIN=${VM_BIN:-$(command -v vm || true)}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
wait_seconds=${NICO_LOCAL_DPF_WAIT_SECONDS:-900}

host_kube() {
  VM_BIN="$VM_BIN" "$example_dir/guest-kubectl.sh" "$@"
}

dpu_kube() {
  VM_BIN="$VM_BIN" "$example_dir/guest-dpu-kubectl.sh" "$@"
}

deadline=$(( $(date +%s) + wait_seconds ))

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

dpu_json=
while :; do
  if dpu_json=$(host_kube get dpus -n "$namespace" -o json 2>/dev/null) &&
    [ "$(printf '%s' "$dpu_json" | jq '[.items[] | select(.status.phase == "Ready")] | length')" -eq 3 ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "expected three Ready DPF DPU objects" >&2
    [ -z "$dpu_json" ] || printf '%s\n' "$dpu_json" |
      jq -r '.items[] | [.metadata.name, .status.phase] | @tsv' >&2
    exit 1
  }
  sleep 2
done

node_json=
while :; do
  if node_json=$(dpu_kube get nodes -o json 2>/dev/null) &&
    [ "$(printf '%s' "$node_json" | jq '[.items[] | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | length')" -eq 3 ]; then
    break
  fi
  [ "$(date +%s)" -lt "$deadline" ] || {
    echo "expected three Ready nodes in the DPF tenant cluster" >&2
    exit 1
  }
  sleep 2
done

printf '%s' "$node_json" | jq -e -f "$example_dir/dpu/routable-nodes.jq" >/dev/null || {
  echo 'DPU nodes must advertise three unique OOB InternalIP addresses, not QEMU NAT addresses' >&2
  exit 1
}
: "${NICO_LOCAL_OVS_CNI_IMAGE:?Set the immutable image published by cni-image/publish.sh}"
printf '%s' "$operator_config" | jq -e --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" \
  '.spec.ovsCNI.cni.image == $image' >/dev/null || {
  echo 'DPF operator does not select the validated OVS CNI image' >&2
  exit 1
}
dpu_kube get daemonsets -n "$namespace" -o json | jq -e --arg image "$NICO_LOCAL_OVS_CNI_IMAGE" '
  [.items[] | select(any(.spec.template.spec.containers[]?; .image == $image))] |
  length == 1 and all(.[];
    .status.observedGeneration == .metadata.generation and
    .status.desiredNumberScheduled == 3 and .status.updatedNumberScheduled == 3 and
    .status.numberReady == 3 and .status.numberAvailable == 3)
' >/dev/null || {
  echo 'Validated OVS CNI image is not fully rolled out on all three DPU nodes' >&2
  exit 1
}

deployments=$(host_kube get dpudeployments -n "$namespace" -o json)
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
  test("^http://nico-pxe-external\\.nico-system\\.svc\\.cluster\\.local:8080/public/blobs/internal/dpu-image/layers/[0-9a-f]{64}/disk\\.qcow2$")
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
for image in $expected_images; do
  found=false
  for _attempt in $(seq 1 180); do
    if dpu_kube get pods -A -o json |
      jq -e --arg image "/$image:nico-local" \
        -f "$example_dir/dpu/ready-service-nodes.jq" \
        >/dev/null; then
      found=true
      break
    fi
    sleep 2
  done
  [ "$found" = true ] || {
    echo "DPF did not make the NICo service image $image Ready on all three nodes" >&2
    if ! dpu_kube get pods -A -o wide >&2; then
      echo "warning: could not collect DPF tenant pod diagnostics" >&2
    fi
    exit 1
  }
done

agent_pods=$(dpu_kube get pods -n "$namespace" \
  -l app.kubernetes.io/name=nico-dpu-agent -o json)
for number in 1 2 3; do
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

echo "DPF's selected BFB and bf.cfg provisioned three Ready DPU nodes with all four local NICo service workloads Ready and external FMDS connected"
