#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
configure=$repo_root/library/nico/lab/configure-static-dpf.sh

work_dir=$(mktemp -d)
cleanup() {
  rm -rf -- "$work_dir"
}
trap cleanup EXIT HUP INT TERM

jq -n '{
  apiVersion:"v1", kind:"List", items:[{
    apiVersion:"provisioning.dpu.nvidia.com/v1alpha1",
    kind:"DPUFlavor",
    metadata:{
      name:"carbide-dpu-flavor-test",
      namespace:"dpf-operator-system",
      creationTimestamp:"2026-09-07T00:00:00Z",
      generation:1,
      managedFields:[{}],
      resourceVersion:"123",
      uid:"00000000-0000-0000-0000-000000000001"
    },
    spec:{
      dpuMode:"zero-trust",
      nvconfig:[{device:"*", parameters:["HIDE_PORT2_PF=True"]}],
      grub:{kernelParameters:["earlycon=pl011,0x13010000"]},
      ovs:{rawConfigScript:"upstream hardware OVS configuration"}
    },
    status:{phase:"Ready"}
  }]
}' >"$work_dir/flavors.json"

cat >"$work_dir/kubectl" <<'FAKE_KUBECTL'
#!/usr/bin/env bash
set -euo pipefail

[[ "$1" == --kubeconfig ]]
shift 2
case "$1" in
  get)
    case "$2" in
      dpuflavors) cat "$FAKE_FLAVORS" ;;
      dpus) printf '%s\n' "$FAKE_DPUS" ;;
      dpusets) printf '%s\n' "$FAKE_DPUSETS" ;;
      dpudeployments) printf '%s\n' "$FAKE_DPUDEPLOYMENTS" ;;
      *) echo "unexpected get: $2" >&2; exit 2 ;;
    esac
    ;;
  patch)
    echo 'DPUFlavor spec is immutable' >&2
    exit 1
    ;;
  replace)
    [[ "$2" == --force && "$3" == -f && "$4" == - ]]
    replacement=$(cat)
    jq -e '
      .metadata.name == "carbide-dpu-flavor-test" and
      .metadata.namespace == "dpf-operator-system" and
      (.metadata.creationTimestamp | not) and
      (.metadata.generation | not) and
      (.metadata.managedFields | not) and
      (.metadata.resourceVersion | not) and
      (.metadata.uid | not) and
      (.status | not)
    ' <<<"$replacement" >/dev/null
    jq -n --argjson item "$replacement" \
      '{apiVersion:"v1", kind:"List", items:[$item]}' >"$FAKE_FLAVORS.next"
    mv "$FAKE_FLAVORS.next" "$FAKE_FLAVORS"
    printf 'replace\n' >>"$FAKE_OPERATIONS"
    ;;
  *)
    echo "unexpected fake kubectl operation: $*" >&2
    exit 2
    ;;
esac
FAKE_KUBECTL
chmod +x "$work_dir/kubectl"

export FAKE_FLAVORS=$work_dir/flavors.json
export FAKE_OPERATIONS=$work_dir/operations
export FAKE_DPUS='{"items":[]}'
export FAKE_DPUSETS='{"items":[]}'
export FAKE_DPUDEPLOYMENTS='{"items":[]}'
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  bash "$configure" >/dev/null

jq -e '
  .items[0].metadata.name == "carbide-dpu-flavor-test" and
  .items[0].spec.grub.kernelParameters == [] and
  (.items[0].spec.ovs.rawConfigScript | contains("datapath_type=system") | not) and
  (.items[0].spec.ovs.rawConfigScript | contains("set bridge br-sfc datapath_type=netdev")) and
  (.items[0].spec.ovs.rawConfigScript | contains("set bridge br-hbn datapath_type=netdev")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:default-datapath-type=netdev")) and
  (.items[0].spec.ovs.rawConfigScript | contains("configure_physical_uplinks")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:hw-offload=false"))
' "$work_dir/flavors.json" >/dev/null
[[ $(wc -l <"$work_dir/operations") -eq 1 ]]

# NICo reuses the same immutable flavor on restart. Reconfiguration must be a
# no-op once its virtual-hardware script is already present.
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  bash "$configure" >/dev/null
[[ $(wc -l <"$work_dir/operations") -eq 1 ]]

# Execute the actual physical-port adapter, with command boundaries recorded.
ovs_script=$(jq -r '.items[0].spec.ovs.rawConfigScript' "$work_dir/flavors.json")
source <(sed -n '/^configure_physical_uplinks() {/,/^}/p' <<<"$ovs_script")
calls=()
ip() { [[ "$*" == 'link show dev p0' || "$*" == 'link show dev p1' ]]; }
ovs-vsctl() { calls+=("$*"); }
configure_physical_uplinks
[[ ${#calls[@]} == 2 ]]
for index in 0 1; do
  expected="--timeout 15 --may-exist add-port br-sfc p$index -- set interface p$index type=system mtu_request=9216 -- clear interface p$index options -- set port p$index external_ids:dpf-type=physical"
  [[ ${calls[$index]} == "$expected" ]]
done
calls=()
ip() { [[ "$*" == 'link show dev p0' ]]; }
if configure_physical_uplinks 2>/dev/null; then
  echo 'Missing p1 accepted by hardware configuration' >&2; exit 1
fi
[[ ${#calls[@]} == 0 ]]

# Keep the site-configured peer bridges and uplink metadata, without inventing
# Linux VF devices or programming the DPF/HBN service-chain flows.
source <(sed -n '/^configure_intercept_bridges() {/,/^}/p' <<<"$ovs_script")
configure_intercept_bridges
[[ ${#calls[@]} == 45 ]]
for vf in {-1..13}; do
  if (( vf == -1 )); then bridge=br-vpc; patch=phost
  else bridge=br-vf$vf; patch=pvf$vf; fi
  offset=$(( (vf + 1) * 3 ))
  [[ ${calls[$offset]} == "--timeout 15 --may-exist add-br $bridge" ]]
  [[ ${calls[$((offset + 1))]} == "--timeout 15 set bridge $bridge datapath_type=netdev fail_mode=standalone" ]]
  [[ ${calls[$((offset + 2))]} == "--timeout 15 br-set-external-id $bridge bridge-uplink $patch" ]]
done

# The immutable flavor must never be removed while an enrolled DPU uses it.
jq '.items[0].spec.grub.kernelParameters = ["stale-hardware-argument"]' \
  "$work_dir/flavors.json" >"$work_dir/drift.json"
if FAKE_DPUS='{"items":[{"metadata":{"name":"enrolled"},"spec":{"dpuFlavor":"carbide-dpu-flavor-test"}}]}' \
  FAKE_FLAVORS=$work_dir/drift.json NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
  NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig bash "$configure" >"$work_dir/refused.log" 2>&1; then
  echo 'An enrolled immutable flavor was replaced' >&2; exit 1
fi
grep -F 'Cannot replace a DPU flavor referenced by enrolled DPUs' "$work_dir/refused.log" >/dev/null
[[ $(wc -l <"$work_dir/operations") -eq 1 ]]

# Admission also protects future DPUSet references, and the owning deployment
# retains a dependency finalizer even before any DPU has enrolled.
for resource in DPUSETS DPUDEPLOYMENTS; do
  jq '.items[0].spec.grub.kernelParameters = ["stale-hardware-argument"]' \
    "$work_dir/flavors.json" >"$work_dir/dependency-drift.json"
  if [[ "$resource" == DPUSETS ]]; then
    dependency='{"items":[{"spec":{"dpuTemplate":{"spec":{"dpuFlavor":"carbide-dpu-flavor-test"}}}}]}'
  else
    dependency='{"items":[{"spec":{"dpus":{"flavor":"carbide-dpu-flavor-test"}}}]}'
  fi
  if env "FAKE_$resource=$dependency" FAKE_FLAVORS="$work_dir/dependency-drift.json" \
    NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
    bash "$configure" >"$work_dir/dependency-refused.log" 2>&1; then
    echo "A flavor referenced by $resource was replaced" >&2; exit 1
  fi
  grep -F 'Cannot replace a DPU flavor referenced by a DPF provisioning owner' \
    "$work_dir/dependency-refused.log" >/dev/null
  [[ $(wc -l <"$work_dir/operations") -eq 1 ]]
done

echo 'Static DPF flavor configuration legally replaces the immutable object and is restart-idempotent.'
