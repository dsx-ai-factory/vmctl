#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(cd -- "$test_dir/../.." && pwd)
work_dir=$(mktemp -d)
trap 'rm -rf -- "$work_dir"' EXIT

mkdir -p "$work_dir/source/helm-prereqs/operators/dpf" "$work_dir/state"
printf '%s\n' \
  'kind: DPFOperatorConfig' \
  'vip: ${NICO_DPF_K8S_API_VIP}' \
  'port: ${NICO_DPF_K8S_API_PORT}' \
  >"$work_dir/source/helm-prereqs/operators/dpf/dpfoperatorconfig.yaml.tmpl"
printf '%s\n' \
  'kind: DPUCluster' \
  'interface: ${NICO_DPF_DPU_INTERFACE}' \
  'vip: ${NICO_DPF_DPU_CLUSTER_VIP}' \
  'label: ${NICO_DPF_CP_LABEL_VALUE}' \
  >"$work_dir/source/helm-prereqs/operators/dpf/dpucluster.yaml.tmpl"
printf '%s\n' dpf >"$work_dir/provisioning-mode"
printf '%s\n' \
  'NICO_DPF_K8S_API_VIP=192.168.50.250' \
  'NICO_DPF_K8S_API_PORT=16443' \
  'NICO_DPF_DPU_INTERFACE=nico-vm-admin' \
  'NICO_DPF_DPU_CLUSTER_VIP=192.168.50.232' \
  >"$work_dir/environment"

cat >"$work_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
test "$1" = kubectl
shift
printf '%s\n' "$*" >>"$VM_NICO_DPF_ACTIVATION_LOG"

case "$1 $2" in
  'get dpfoperatorconfig')
    if [ ! -f "$VM_NICO_DPF_ACTIVATION_STATE/operator" ]; then
      exit 0
    fi
    case "$*" in
      *jsonpath*) cat "$VM_NICO_DPF_ACTIVATION_STATE/operator" ;;
      *'-o name'*) printf 'dpfoperatorconfig.operator.dpu.nvidia.com/dpfoperatorconfig\n' ;;
    esac
    ;;
  'get dpucluster')
    if [ ! -f "$VM_NICO_DPF_ACTIVATION_STATE/cluster" ]; then
      exit 0
    fi
    case "$*" in
      *jsonpath*) cat "$VM_NICO_DPF_ACTIVATION_STATE/cluster" ;;
      *'-o name'*) printf 'dpucluster.provisioning.dpu.nvidia.com/carbide-dpf-cluster\n' ;;
    esac
    ;;
  'create -f')
    manifest=$(cat)
    case "$manifest" in
      *'kind: DPFOperatorConfig'*)
        printf '%s:%s' "$NICO_DPF_K8S_API_VIP" "$NICO_DPF_K8S_API_PORT" \
          >"$VM_NICO_DPF_ACTIVATION_STATE/operator"
        ;;
      *'kind: DPUCluster'*)
        printf '%s:%s' "$NICO_DPF_DPU_INTERFACE" "$NICO_DPF_DPU_CLUSTER_VIP" \
          >"$VM_NICO_DPF_ACTIVATION_STATE/cluster"
        ;;
      *) exit 1 ;;
    esac
    ;;
  *) exit 1 ;;
esac
SCRIPT
chmod +x "$work_dir/microk8s"

activate() {
  VM_NICO_ENVIRONMENT_FILE="$work_dir/environment" \
  VM_NICO_MICROK8S_COMMAND="$work_dir/microk8s" \
  VM_NICO_SOURCE_DIR="$work_dir/source" \
  VM_NICO_PROVISIONING_MODE_FILE="$work_dir/provisioning-mode" \
  VM_NICO_DPF_ACTIVATION_LOG="$work_dir/kubectl.log" \
  VM_NICO_DPF_ACTIVATION_STATE="$work_dir/state" \
    "$nico_dir/activate-dpf-site.sh"
}

activate >/dev/null
activate >/dev/null
test "$(cat "$work_dir/state/operator")" = '192.168.50.250:16443'
test "$(cat "$work_dir/state/cluster")" = 'nico-vm-admin:192.168.50.232'
test "$(grep -Fc 'create -f -' "$work_dir/kubectl.log")" -eq 2
if grep -Eq 'patch|apply' "$work_dir/kubectl.log"; then
  echo 'DPF site activation rewrote an existing generated resource' >&2
  exit 1
fi

printf '%s\n' 'NICO_DPF_DPU_CLUSTER_VIP=192.168.50.233' \
  >>"$work_dir/environment"
if output=$(activate 2>&1); then
  echo 'DPF site activation accepted a changed runtime topology' >&2
  exit 1
fi
printf '%s\n' "$output" | grep -Fq \
  'existing DPU cluster endpoint does not match the runtime topology'
printf '%s\n' "$output" | grep -Fq \
  'hint: build a fresh control-plane machine instead of patching generated DPF state'

printf '%s\n' pxe >"$work_dir/provisioning-mode"
: >"$work_dir/environment"
activate >/dev/null

printf 'DPF site activation is runtime-owned and immutable after creation.\n'
