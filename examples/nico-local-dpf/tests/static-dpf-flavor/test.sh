#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
configure=${NICO_LOCAL_STATIC_DPF_TEST_COMMAND:-$repo_root/library/nico/lab/configure-static-dpf.sh}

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
      nvconfig:[{device:"*", parameters:["HIDE_PORT2_PF=True", "LAG_RESOURCE_ALLOCATION=1", "PF_NUM_PF_MSIX=228"]}],
      configFiles:[{path:"/etc/mellanox/mlnx-bf.conf",raw:"ENABLE_ESWITCH_MULTIPORT=\"yes\"\n"},
                   {path:"/etc/mellanox/mlnx-ovs.conf",raw:"OVS_DOCA=\"yes\"\n"}],
      grub:{kernelParameters:["earlycon=pl011,0x13010000"]},
      ovs:{rawConfigScript:"upstream hardware OVS configuration"}
    },
    status:{phase:"Ready"}
  }]
}' >"$work_dir/flavors.json"
cp "$work_dir/flavors.json" "$work_dir/original-flavors.json"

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
      dpus,dpudevices,dpunodes) printf '%s\n' "${FAKE_HARDWARE:-{\"items\":[]}}" ;;
      dpusets|dpudeployments)
        if [[ -n ${FAKE_RELEASED:-} && -f $FAKE_RELEASED ]]; then
          printf '{"items":[]}\n'
        elif [[ $2 == dpusets ]]; then printf '%s\n' "$FAKE_DPUSETS"
        else printf '%s\n' "$FAKE_DPUDEPLOYMENTS"; fi
        ;;
      deployment/nico-api)
        printf '{"spec":{"replicas":1,"selector":{"matchLabels":{"app":"nico-api"}},"template":{"spec":{"terminationGracePeriodSeconds":240}}}}\n'
        ;;
      pods)
        # A completed migration Job also has app=nico-api. The existence
        # selector must exclude it instead of waiting forever for its deletion.
        [[ "$*" == 'get pods -n nico-system -l app=nico-api,pod-template-hash -o json' ]]
        # A retained pod can have a longer grace than the current deployment
        # template. The stop budget must cover both, even after a shorter
        # delete request, because kubelet may already be stopping that pod.
        if [[ ! -f "$FAKE_OPERATIONS" ]] ||
           ! grep -Fxq stop-api-pods "$FAKE_OPERATIONS" ||
           [[ ${FAKE_POD_REMAINS:-false} == true ]]; then
          printf '{"items":[{"spec":{"terminationGracePeriodSeconds":360}}]}\n'
        else
          printf '{"items":[]}\n'
        fi
        ;;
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
      (.metadata.finalizers | not) and
      (.status | not)
    ' <<<"$replacement" >/dev/null
    if [[ ${FAKE_FAIL_REPLACE:-false} == true ]]; then
      echo 'simulated flavor replacement failure' >&2
      exit 1
    fi
    jq -n --argjson item "$replacement" \
      '{apiVersion:"v1", kind:"List", items:[$item]}' >"$FAKE_FLAVORS.next"
    mv "$FAKE_FLAVORS.next" "$FAKE_FLAVORS"
    printf 'replace\n' >>"$FAKE_OPERATIONS"
    ;;
  scale)
    [[ "$2" == deployment/nico-api && "$3" == -n && "$4" == nico-system ]]
    printf '%s\n' "$5" >>"$FAKE_OPERATIONS"
    ;;
  delete)
    case "$2" in
      pods)
        # A nonzero grace asks kubelet to stop containers before deleting the
        # record; --force would let a surviving API race flavor replacement.
        [[ "$*" == 'delete pods -n nico-system -l app=nico-api,pod-template-hash --grace-period=1 --wait=true --timeout=420s --ignore-not-found' ]]
        [[ $(tail -1 "$FAKE_OPERATIONS") == --replicas=0 ]]
        printf 'stop-api-pods\n' >>"$FAKE_OPERATIONS"
        if [[ ${FAKE_FAIL_STOP:-false} == true ]]; then
          echo 'simulated pod termination timeout' >&2
          exit 1
        fi
        ;;
      dpudeployment)
        [[ "$*" == 'delete dpudeployment nico-deployment-v2 -n dpf-operator-system --cascade=foreground --wait=true --timeout=5m' ]]
        [[ $(tail -1 "$FAKE_OPERATIONS") == stop-api-pods ]]
        printf 'delete-owner\n' >>"$FAKE_OPERATIONS"
        touch "$FAKE_RELEASED"
        ;;
      *) echo "unexpected delete: $2" >&2; exit 2 ;;
    esac
    ;;
  rollout)
    [[ "$*" == 'rollout status deployment/nico-api -n nico-system --timeout=15m' ]]
    printf 'rollout\n' >>"$FAKE_OPERATIONS"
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
  .items[0].spec.grub.kernelParameters == ["hugepagesz=2048kB", "hugepages=512"] and
  (.items[0].spec.ovs.rawConfigScript | contains("datapath_type=netdev") | not) and
  (.items[0].spec.ovs.rawConfigScript | contains("set bridge br-sfc datapath_type=system")) and
  (.items[0].spec.ovs.rawConfigScript | contains("set bridge br-hbn datapath_type=system")) and
  (.items[0].spec.ovs.rawConfigScript | contains("set Open_vSwitch . other_config:default-datapath-type=system")) and
  (.items[0].spec.ovs.rawConfigScript | contains("configure_physical_uplinks")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:hw-offload=false")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:doca-init=false")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:dpdk-init=false")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:hw-offload=true") | not)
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
python3 - "$example_dir" "$work_dir/flavors.json" "$work_dir/original-flavors.json" <<'PY'
import json
import pathlib
import subprocess
import sys
import yaml

example = pathlib.Path(sys.argv[1])
configured = json.loads(pathlib.Path(sys.argv[2]).read_text())["items"][0]["spec"]
original = json.loads(pathlib.Path(sys.argv[3]).read_text())["items"][0]["spec"]
generated_files = {entry["path"]: entry["raw"] for entry in configured["configFiles"]}
assert 'OVS_DOCA="no"' in generated_files["/etc/mellanox/mlnx-ovs.conf"]
for key in ("nvconfig", "dpuMode"):
    assert configured[key] == original[key], f"hardware contract changed: {key}"
for name in ("zero-trust", "trusted-host"):
    spec = yaml.safe_load((example / "flavors" / (name + ".yaml")).read_text())["spec"]
    script = spec["ovs"]["rawConfigScript"]
    subprocess.run(["bash", "-n"], input=script, text=True, check=True)
    assert spec["grub"]["kernelParameters"] == ["hugepagesz=2048kB", "hugepages=512"]
    assert "sysctl -w vm.nr_hugepages=512" in script
    assert "other_config:doca-init=false" in script
    assert "other_config:hw-offload=false" in script
    assert "type=system mtu_request=9216" in script
    assert "hw-offload=true" not in script
    assert '-- clear interface "$uplink" options' in script
    assert "LAG_RESOURCE_ALLOCATION=1" in spec["nvconfig"][0]["parameters"]
    files = {entry["path"]: entry["raw"] for entry in spec["configFiles"]}
    assert 'ENABLE_ESWITCH_MULTIPORT="yes"' in files["/etc/mellanox/mlnx-bf.conf"]
    assert 'OVS_DOCA="no"' in files["/etc/mellanox/mlnx-ovs.conf"]
    if name == "zero-trust":
        assert script.rstrip("\n") == configured["ovs"]["rawConfigScript"].rstrip("\n"), "reference and generated flavor diverged"
PY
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
  [[ ${calls[$((offset + 1))]} == "--timeout 15 set bridge $bridge datapath_type=system fail_mode=standalone" ]]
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

# A freshly prepared image already has a NICo deployment and its empty DPUSet.
# The image-only path must release that real ownership before replacement and
# let NICo recreate it on restart. No patch/finalizer shortcut is accepted by
# the fake boundary above.
export FAKE_DPUDEPLOYMENTS='{"items":[{"metadata":{"name":"nico-deployment-v2","annotations":{"svc.dpu.nvidia.com/dpudeployment-skip-chain-requestor":""}},"spec":{"dpus":{"flavor":"carbide-dpu-flavor-test"}}}]}'
export FAKE_DPUSETS='{"items":[{"metadata":{"ownerReferences":[{"kind":"DPUDeployment","name":"nico-deployment-v2"}]},"spec":{"dpuTemplate":{"spec":{"dpuFlavor":"carbide-dpu-flavor-test"}}}}]}'
export FAKE_RELEASED=$work_dir/released
export FAKE_OPERATIONS=$work_dir/image-operations
export FAKE_FLAVORS=$work_dir/image-flavors.json
jq '.items[0].metadata.finalizers = ["example.test/controller-owned"]' \
  "$work_dir/original-flavors.json" >"$FAKE_FLAVORS"
NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
  bash "$configure" --image-build >/dev/null
printf '%s\n' --replicas=0 stop-api-pods delete-owner replace --replicas=1 rollout >"$work_dir/expected-image-operations"
cmp "$work_dir/expected-image-operations" "$FAKE_OPERATIONS"

# Once configured, even --image-build must be a no-op.
NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
  bash "$configure" --image-build >/dev/null
cmp "$work_dir/expected-image-operations" "$FAKE_OPERATIONS"

# A failed stop request or a surviving pod must block all owner/flavor changes
# and restore replicas. The template's production grace is not patched.
rm "$FAKE_RELEASED"
for failure in FAKE_FAIL_STOP FAKE_POD_REMAINS; do
  cp "$work_dir/original-flavors.json" "$work_dir/$failure-flavors.json"
  if env "$failure=true" \
    FAKE_FLAVORS="$work_dir/$failure-flavors.json" FAKE_OPERATIONS="$work_dir/$failure-operations" \
    NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
    bash "$configure" --image-build >"$work_dir/$failure.log" 2>&1; then
    echo 'Image configuration accepted an API pod that did not stop' >&2; exit 1
  fi
  printf '%s\n' --replicas=0 stop-api-pods --replicas=1 >"$work_dir/expected-stuck-operations"
  cmp "$work_dir/expected-stuck-operations" "$work_dir/$failure-operations"
  cmp "$work_dir/original-flavors.json" "$work_dir/$failure-flavors.json"
  grep -Fxq 'NICo API did not stop before image flavor configuration' "$work_dir/$failure.log"
  [[ ! -e $FAKE_RELEASED ]]
done
grep -Fxq 'simulated pod termination timeout' "$work_dir/FAKE_FAIL_STOP.log"

# A failed replacement restores NICo's desired replica count and propagates the
# failure, rather than leaving a stopped owner hidden in the image.
cp "$work_dir/original-flavors.json" "$FAKE_FLAVORS"
if [[ -e $FAKE_RELEASED ]]; then rm "$FAKE_RELEASED"; fi
export FAKE_OPERATIONS=$work_dir/failed-image-operations
if FAKE_FAIL_REPLACE=true NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" \
  NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" bash "$configure" --image-build \
  >"$work_dir/failed-image.log" 2>&1; then
  echo 'Failed image flavor replacement was accepted' >&2; exit 1
fi
printf '%s\n' --replicas=0 stop-api-pods delete-owner --replicas=1 >"$work_dir/expected-failed-operations"
cmp "$work_dir/expected-failed-operations" "$FAKE_OPERATIONS"
grep -Fxq 'simulated flavor replacement failure' "$work_dir/failed-image.log"

# The opt-in is never permission to tear down discovered or enrolled hardware.
export FAKE_OPERATIONS=$work_dir/unsafe-image-operations
if FAKE_HARDWARE='{"items":[{"kind":"DPUDevice"}]}' \
  NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
  bash "$configure" --image-build >"$work_dir/unsafe-image.log" 2>&1; then
  echo 'Image configuration accepted enrolled hardware' >&2; exit 1
fi
test ! -e "$FAKE_OPERATIONS"
grep -Fxq 'Cannot configure image DPU flavors after hardware enrollment' "$work_dir/unsafe-image.log"
rm "$FAKE_RELEASED"
if FAKE_DPUDEPLOYMENTS='{"items":[{"metadata":{"name":"external","annotations":{}},"spec":{"dpus":{"flavor":"carbide-dpu-flavor-test"}}}]}' \
  NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
  bash "$configure" --image-build >"$work_dir/external-owner.log" 2>&1; then
  echo 'Image configuration accepted a non-NICo owner' >&2; exit 1
fi
test ! -e "$FAKE_OPERATIONS"
grep -Fxq 'Cannot release a DPU flavor owned by a non-NICo deployment' "$work_dir/external-owner.log"
if FAKE_DPUSETS='{"items":[{"spec":{"dpuTemplate":{"spec":{"dpuFlavor":"carbide-dpu-flavor-test"}}}}]}' \
  NICO_LOCAL_KUBECTL_BIN="$work_dir/kubectl" NICO_LOCAL_KUBECONFIG="$work_dir/kubeconfig" \
  bash "$configure" --image-build >"$work_dir/external-set.log" 2>&1; then
  echo 'Image configuration accepted an independent DPUSet' >&2; exit 1
fi
test ! -e "$FAKE_OPERATIONS"
grep -Fxq 'Cannot release a DPU flavor referenced by an independently owned DPUSet' "$work_dir/external-set.log"
grep -Fq '/tmp/nico-local-configure-static-dpf --image-build' "$repo_root/library/nico/lab/provision.sh"

echo 'Static DPF flavor configuration legally replaces the immutable object and is restart-idempotent.'
