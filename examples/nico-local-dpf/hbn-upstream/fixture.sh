#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run on the management control plane. The test runner owns this lifecycle,
# never a hardware shim. Snapshot/inspect are read-only against Kubernetes.
set -euo pipefail
umask 077
namespace=dpf-operator-system
k() { "${KUBECTL:-kubectl}" --request-timeout=30s "$@"; }

assert_idle() {
  local status
  # run.sh carries the binary path as an argument before starting it. Matching
  # command lines would mistake that wrapper for the upstream executable.
  if pgrep -x e2e.test >/dev/null; then
    echo 'Refusing fixture work while an upstream test is running' >&2; return 1
  else
    status=$?
    [[ $status == 1 ]] || { echo 'Cannot check for an active test process' >&2; return "$status"; }
  fi
  [[ $(k get deployment/nico-api -n nico-system -o jsonpath='{.spec.replicas}') == 0 ]] || {
    echo 'Pause NICo reconciliation before standalone DPF fixture work' >&2; return 1;
  }
}

assert_suite_roots() {
  jq -e '
    all(.items[];
      .metadata.namespace == "dpf-operator-system" and
      .metadata.labels["dpf-operator-e2e-test-cleanup"] == "true" and
      (.metadata.uid | type == "string" and length > 0) and
      .metadata.deletionTimestamp == null)
  ' "$1" >/dev/null || {
    echo 'Found a non-suite-owned or already-deleting root; no reset is safe' >&2; return 1;
  }
}

fresh_preflight() {
  local resource services
  assert_idle
  for resource in dpudeployments dpusets dpus dpuclusters; do
    [[ $(k get "$resource" -A -o json | jq '.items | length') == 0 ]] || {
      echo "Fixture is already provisioned: $resource still exist; reset its lifecycle roots first" >&2; return 1;
    }
  done
  k wait --for=condition=Ready dpfoperatorconfig/dpfoperatorconfig -n "$namespace" --timeout=5m
  services=$(k get dpuservices -A -o json)
  jq -e '.items | length == 11' <<<"$services" >/dev/null || {
    echo 'Fresh upstream setup requires 11 base DPUServices before DPUCluster creation' >&2
    jq -r '.items[].metadata.name' <<<"$services" >&2
    return 1
  }
  echo 'Fresh provisioning baseline verified; this is not an HBN test result'
}

hardware_preflight() {
  local resource count
  # Both native HBN cases require exactly two real host/DPU pairs. The SDN
  # suite creates Redfish discovery only when its ZeroTrust mode is selected;
  # these modeled PCI devices instead need native discovery as lab preparation.
  for resource in dpudevices dpunodes; do
    count=$(k get "$resource" -n "$namespace" -o json | jq '.items | length')
    [[ $count == 2 ]] || {
      echo "HBN requires two discovered $resource; found $count. Run fixture.sh discover before the test." >&2
      return 1
    }
  done
}

discover_hardware() {
  local input=${1:?DPUDiscovery JSON input required} name attempt devices nodes
  fresh_preflight
  jq -e --arg namespace "$namespace" '.kind=="DPUDiscovery" and
    .apiVersion=="provisioning.dpu.nvidia.com/v1alpha1" and
    .metadata.namespace==$namespace and .metadata.uid==null' "$input" >/dev/null
  name=$(jq -er '.metadata.name' "$input")
  # Do not replace a foreign or existing scan; a fresh native reset removes
  # the previous discovery object. The input owns the exact BMC scan range.
  k create -f "$input"
  k wait "dpudiscovery/$name" -n "$namespace" \
    --for=jsonpath='{.status.foundDPUs}'=2 --timeout=5m
  for attempt in $(seq 1 150); do
    devices=$(k get dpudevices -n "$namespace" -o json | jq '.items | length')
    nodes=$(k get dpunodes -n "$namespace" -o json | jq '.items | length')
    if [[ $devices == 2 && $nodes == 2 ]]; then
      hardware_preflight
      echo 'Native Redfish discovery prepared both host/DPU pairs; no DPU was allocated'
      return 0
    fi
    sleep 2
  done
  echo "Native discovery did not create two host/DPU pairs: devices=$devices nodes=$nodes" >&2
  return 1
}

snapshot() {
  local directory resource
  assert_idle
  directory=$(mktemp -d "${TMPDIR:-/tmp}/nico-hbn-fixture.XXXXXXXX")
  for resource in namespaces dpudeployments dpusets dpus dpuclusters dpfoperatorconfigs dpuservices bfbs dpuflavors dpunodes dpudevices; do
    k get "$resource" -A -o json > "$directory/$resource.json"
  done
  for resource in dpudeployments dpusets dpuclusters; do
    assert_suite_roots "$directory/$resource.json"
  done
  jq -e '.items | length == 1 and .[0].metadata.name == "dpfoperatorconfig" and
    .[0].metadata.namespace == "dpf-operator-system" and .[0].metadata.deletionTimestamp == null' \
    "$directory/dpfoperatorconfigs.json" >/dev/null
  jq -er '.items[] | select(.metadata.name == "kube-system") | .metadata.uid' \
    "$directory/namespaces.json" > "$directory/cluster-uid"
  jq -s '[.[].items[] | {apiVersion,kind,metadata:{name:.metadata.name,namespace:.metadata.namespace,uid:.metadata.uid}}]' \
    "$directory/dpudeployments.json" "$directory/dpusets.json" \
    "$directory/dpuclusters.json" "$directory/dpfoperatorconfigs.json" > "$directory/targets.json"
  # No credentials or Kubernetes Nodes are deleted/restored by this workflow.
  jq '.items[0] | {apiVersion,kind,metadata:{name:.metadata.name,namespace:.metadata.namespace},spec}' \
    "$directory/dpfoperatorconfigs.json" > "$directory/operator-restore.json"
  sha256sum "$directory"/*.json "$directory/cluster-uid" > "$directory/SHA256SUMS"
  jq '.' "$directory/targets.json"
  printf 'Snapshot: %s\nReview the exact roots and their dependent DPU cluster before authorizing reset.\n' "$directory"
}

delete_root() {
  local object=$1 resource=$2 api name ns uid path
  api=$(jq -er '.apiVersion' <<<"$object")
  name=$(jq -er '.metadata.name' <<<"$object")
  ns=$(jq -er '.metadata.namespace' <<<"$object")
  uid=$(jq -er '.metadata.uid' <<<"$object")
  path="/apis/$api/namespaces/$ns/$resource/$name"
  # Native kubectl transports DeleteOptions with an atomic UID precondition.
  # Never remove finalizers, force deletion, or delete individual system services.
  jq -n --arg uid "$uid" '{apiVersion:"v1",kind:"DeleteOptions",
    propagationPolicy:"Foreground",preconditions:{uid:$uid}}' |
    k delete --raw "$path" -f -
  k wait --for=delete "$resource/$name" -n "$ns" --timeout=15m
}

reset_fixture() {
  local directory=${1:?reviewed snapshot directory required} resource object current expected
  assert_idle
  sha256sum --check --strict "$directory/SHA256SUMS"
  expected=$(<"$directory/cluster-uid")
  [[ $(k get namespace/kube-system -o jsonpath='{.metadata.uid}') == "$expected" ]] || {
    echo 'The Kubernetes context does not match the reviewed snapshot' >&2; return 1;
  }
  # Reject changed root identities or newly added roots before any mutation.
  for resource in dpudeployments dpusets dpuclusters dpfoperatorconfigs; do
    current=$(k get "$resource" -A -o json)
    expected=$(jq -c '[.items[].metadata.uid] | sort' "$directory/$resource.json")
    [[ $(jq -c '[.items[].metadata.uid] | sort' <<<"$current") == "$expected" ]] || {
      echo "Root identities changed since review: $resource" >&2; return 1;
    }
  done
  # Keep DPU nodes AND their SFC controllers alive for interface finalizers.
  # DPF uninstalls service chains before deployments, services and provisioning
  # resources. Deleting a DPUSet here first strands its ServiceInterfaces.
  # Let the operator own that complete order, not just the DPUCluster teardown.
  object=$(jq -c '.items[0]' "$directory/dpfoperatorconfigs.json")
  delete_root "$object" dpfoperatorconfigs
  [[ $(k get dpus -A -o json | jq '.items | length') == 0 ]] || {
    echo 'DPF uninstall retained DPUs; inspect, do not force cleanup' >&2; return 1;
  }
  [[ $(k get dpuclusters -A -o json | jq '.items | length') == 0 ]] || {
    echo 'DPF uninstall retained a DPUCluster; inspect before restoring the operator configuration' >&2; return 1;
  }
  k apply -f "$directory/operator-restore.json"
  fresh_preflight
}

main() {
  local mode=${1:-preflight}
  if (( $# > 0 )); then shift; fi
  # The same lock is held for the entire upstream invocation by run.sh.
  exec 9>"${HBN_TEST_LOCK:-/run/lock/nico-hbn-upstream.lock}"
  flock --nonblock 9 || { echo 'An HBN test or fixture operation already owns the lab' >&2; return 1; }
  case "$mode" in
    preflight) fresh_preflight ;;
    discover) discover_hardware "$@" ;;
    snapshot) snapshot ;;
    reset) reset_fixture "$@" ;;
    *) echo 'Usage: fixture.sh preflight | discover DISCOVERY.json | snapshot | reset REVIEWED_SNAPSHOT' >&2; return 2 ;;
  esac
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then main "$@"; fi
