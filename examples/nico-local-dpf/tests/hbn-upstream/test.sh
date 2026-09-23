#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Shell/config regression checks; never contacts Kubernetes.
set -euo pipefail
example=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
source "$example/hbn-upstream/fixture.sh"
scratch=$(mktemp -d /tmp/nico-hbn-fixture-test.XXXXXXXX)
trap 'rm -r -- "$scratch"' EXIT

# A wrapper legitimately carries /path/e2e.test as an argument before the
# executable starts. Match the process name, not arbitrary command arguments.
(
  k() { printf '0'; }
  pgrep() {
    if [[ "$*" == '-x e2e.test' ]]; then return "$probe_status"; fi
    # The old -f expression also finds the wrapper's binary-path argument.
    if [[ $1 == -f ]]; then return 0; fi
    return 2
  }
  probe_status=1
  assert_idle
  probe_status=0
  if assert_idle; then
    echo 'Running upstream executable was not rejected' >&2; exit 1
  fi
  probe_status=2
  if assert_idle; then
    echo 'Failed process inspection was ignored' >&2; exit 1
  fi
)

assert_idle() { return 0; }
k() {
  case "$*" in
    'get dpudeployments -A -o json'|'get dpusets -A -o json'|'get dpus -A -o json'|'get dpuclusters -A -o json')
      printf '%s\n' '{"items":[]}' ;;
    'wait --for=condition=Ready dpfoperatorconfig/dpfoperatorconfig -n dpf-operator-system --timeout=5m') ;;
    'get dpuservices -A -o json') jq -n --argjson count "$service_count" '{items:[range($count) | {metadata:{name:("service-"+tostring)}}]}' ;;
    *) echo "Unexpected Kubernetes action in preflight: $*" >&2; return 1 ;;
  esac
}
service_count=14
if fresh_preflight > "$scratch/retained.log" 2>&1; then
  echo 'Retained provisioned fixture incorrectly accepted' >&2; exit 1
fi
grep -q 'requires 11 base DPUServices' "$scratch/retained.log"
service_count=11
fresh_preflight
jq -n '{items:[{metadata:{namespace:"dpf-operator-system",uid:"test-uid",
  labels:{"dpf-operator-e2e-test-cleanup":"true"}}}]}' > "$scratch/roots.json"
assert_suite_roots "$scratch/roots.json"
jq '.items[0].metadata.labels={}' "$scratch/roots.json" > "$scratch/unowned.json"
if assert_suite_roots "$scratch/unowned.json"; then
  echo 'Non-suite resources incorrectly accepted for reset' >&2; exit 1
fi
jq -n '{kind:"DPUFlavor",spec:{nvconfig:[{device:"*",parameters:["NUM_OF_VFS=16"]}],
  configFiles:[{path:"/keep",raw:"native config"},
    {path:"/etc/systemd/system/nico-local-vf-link@.service.d/40-wire-lock.conf",raw:"obsolete image override"},
    {path:"/usr/local/libexec/vm-first-boot",raw:"#!/bin/sh\nsystemctl restart nico-local-hardware-init.service\n"}]}}' > "$scratch/flavor.json"
jq -f "$example/hbn-upstream/vf-flavor.jq" "$scratch/flavor.json" > "$scratch/prepared.json"
jq -f "$example/hbn-upstream/vf-flavor.jq" "$scratch/prepared.json" > "$scratch/again.json"
cmp "$scratch/prepared.json" "$scratch/again.json"
jq -e '.spec | .nvconfig[0].parameters == ["NUM_OF_VFS=16"] and
  (.configFiles | length == 5) and
  any(.configFiles[]; .path == "/keep" and .raw == "native config") and
  any(.configFiles[]; .path == "/usr/local/libexec/vm-first-boot" and
    .raw == "#!/bin/sh\nsystemctl daemon-reload\nsystemctl restart nico-local-hardware-init.service\n") and
  any(.configFiles[]; .path == "/etc/nico-local/vfs/pf1vf3.conf" and .raw == "SIDE=dpu\nWIRE=host0\nPF=1\nVF=3\n")' \
  "$scratch/prepared.json" >/dev/null
# A fixture override must not hide stale OS image contents.
jq -e '.spec.configFiles | all(
  .path!="/etc/systemd/system/nico-local-vf-link@.service.d/40-wire-lock.conf")' "$scratch/prepared.json" >/dev/null

# SFC controllers run on the DPUs and own ServiceInterface finalizers. The
# operator must uninstall service chains BEFORE it deallocates those nodes.
# Deleting the DPUSet first strands ServiceInterfaces in the target API.
snapshot_dir=$scratch/reset
mkdir "$snapshot_dir"
printf '%s\n' test-cluster > "$snapshot_dir/cluster-uid"
printf '%s\n' '{"items":[]}' > "$snapshot_dir/dpudeployments.json"
for resource in dpusets dpuclusters dpfoperatorconfigs; do
  jq -n --arg resource "$resource" '{items:[{
    apiVersion:"example.test/v1", kind:$resource,
    metadata:{name:$resource,namespace:"dpf-operator-system",uid:($resource+"-uid")}
  }]}' > "$snapshot_dir/$resource.json"
done
jq '.items[0]' "$snapshot_dir/dpfoperatorconfigs.json" > "$snapshot_dir/operator-restore.json"
sha256sum "$snapshot_dir"/*.json "$snapshot_dir/cluster-uid" > "$snapshot_dir/SHA256SUMS"
k() {
  case "$1" in
    get)
      if [[ $2 == namespace/kube-system ]]; then
        printf '%s' test-cluster
      elif [[ $2 == dpuservices ]]; then
        jq -n '{items:[range(11)|{}]}'
      elif [[ -f $snapshot_dir/uninstalled || $2 == dpus ]]; then
        printf '%s\n' '{"items":[]}'
      else
        cat "$snapshot_dir/$2.json"
      fi ;;
    delete)
      [[ "$*" == 'delete --raw /apis/example.test/v1/namespaces/dpf-operator-system/dpfoperatorconfigs/dpfoperatorconfigs -f -' ]] || {
        echo 'DPU lifecycle was deleted before native service-interface teardown' >&2
        return 1
      }
      jq -e '.preconditions.uid == "dpfoperatorconfigs-uid" and .propagationPolicy == "Foreground"' >/dev/null
      touch "$snapshot_dir/uninstalled"
      ;;
    wait)
      test -f "$snapshot_dir/uninstalled"
      ;;
    apply)
      [[ "$*" == "apply -f $snapshot_dir/operator-restore.json" ]]
      test -f "$snapshot_dir/uninstalled"
      touch "$snapshot_dir/restored"
      ;;
    *) echo "Unexpected reset action: $*" >&2; return 1 ;;
  esac
}
reset_fixture "$snapshot_dir"
test -f "$snapshot_dir/restored"

# The SDN cases do not create Redfish discovery outside ZeroTrust mode. An
# otherwise fresh11-service fixture must not enter a45-minute node wait with
# no discovered hardware. Both native inventory kinds are required.
k() {
  case "$*" in
    'get dpudevices -n dpf-operator-system -o json') count=$device_count ;;
    'get dpunodes -n dpf-operator-system -o json') count=$node_count ;;
    *) echo "Unexpected hardware preflight action: $*" >&2; return 1 ;;
  esac
  jq -n --argjson count "$count" '{items:[range($count)|{}]}'
}
device_count=0 node_count=0
if hardware_preflight; then echo 'Missing discovery was accepted' >&2; exit 1; fi
device_count=2 node_count=1
if hardware_preflight; then echo 'Incomplete discovery was accepted' >&2; exit 1; fi
node_count=2
hardware_preflight

# Standalone management pods must use the node's OOB route, not the chart's
# hardcoded shared NAT gateway. Configure only the two native gateway consumers.
(
  source "$example/hbn-upstream/configure-management-ovn.sh"
  export TMPDIR="$scratch"
  assert_idle() { return 0; }
  accelerated=0
  gateway=shared
  k() {
    case "$*" in
      "get daemonset/ovn-kubernetes-node-dpu-host -n ovn-kubernetes -o jsonpath={.status.desiredNumberScheduled}") printf '%s' "$accelerated" ;;
      'get deployment/ovn-kubernetes-cluster-manager -n ovn-kubernetes -o json'|'get daemonset/ovn-kubernetes-node -n ovn-kubernetes -o json')
        if [[ $2 == deployment/* ]]; then container=ovnkube-cluster-manager; else container=ovnkube-controller; fi
        jq -n --arg container "$container" --arg gateway "$gateway" '{spec:{template:{spec:{containers:[{
          name:$container,env:[{name:"OVN_GATEWAY_MODE",value:$gateway}]}]}}}}' ;;
      'set env deployment/ovn-kubernetes-cluster-manager -n ovn-kubernetes --containers=ovnkube-cluster-manager OVN_GATEWAY_MODE=local'|'set env daemonset/ovn-kubernetes-node -n ovn-kubernetes --containers=ovnkube-controller OVN_GATEWAY_MODE=local')
        printf '%s\n' "$*" >> "$scratch/gateway-actions" ;;
      'rollout status deployment/ovn-kubernetes-cluster-manager -n ovn-kubernetes --timeout=6m'|'rollout status daemonset/ovn-kubernetes-node -n ovn-kubernetes --timeout=6m') ;;
      'get nodes -o json')
        jq -n '{items:[{metadata:{annotations:{"k8s.ovn.org/l3-gateway-config":"{\"default\":{\"mode\":\"local\"}}"}},
          status:{conditions:[{type:"Ready",status:"True"}]}}]}' ;;
      *) echo "Unexpected gateway operation: $*" >&2; return 1 ;;
    esac
  }
  configure_management_ovn
  [[ $(wc -l < "$scratch/gateway-actions") == 2 ]]
  accelerated=1
  if configure_management_ovn; then echo 'Accelerated CNI was incorrectly accepted' >&2; exit 1; fi
  accelerated=0 gateway=unexpected
  if configure_management_ovn; then echo 'Unknown gateway configuration was accepted' >&2; exit 1; fi
  [[ $(wc -l < "$scratch/gateway-actions") == 2 ]]
)
echo 'PASS: fresh baseline, ownership, VF configuration, and native service-first teardown'
