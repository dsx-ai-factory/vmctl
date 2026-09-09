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
    cat "$FAKE_FLAVORS"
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
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  bash "$configure" >/dev/null

jq -e '
  .items[0].metadata.name == "carbide-dpu-flavor-test" and
  .items[0].spec.grub.kernelParameters == [] and
  (.items[0].spec.ovs.rawConfigScript | contains("datapath_type=system")) and
  (.items[0].spec.ovs.rawConfigScript | contains("other_config:hw-offload=false"))
' "$work_dir/flavors.json" >/dev/null
[[ $(wc -l <"$work_dir/operations") -eq 1 ]]

# NICo reuses the same immutable flavor on restart. Reconfiguration must be a
# no-op once its virtual-hardware script is already present.
NICO_LOCAL_KUBECTL_BIN=$work_dir/kubectl \
NICO_LOCAL_KUBECONFIG=$work_dir/kubeconfig \
  bash "$configure" >/dev/null
[[ $(wc -l <"$work_dir/operations") -eq 1 ]]

echo 'Static DPF flavor configuration legally replaces the immutable object and is restart-idempotent.'
