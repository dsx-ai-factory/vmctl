#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
lab_dir=$repo_root/library/nico/lab
control_plane=$repo_root/library/nico/control-plane
stack=$example_dir/vm.yaml

python3 "$test_dir/test-site-config.py"
bash "$example_dir/tests/published-service-readiness/test.sh"
bash "$example_dir/tests/dpu-image/test.sh"

section() {
  name=$1
  awk -v header="  $name:" '
    $0 == header {inside=1; print; next}
    inside && /^  [^ ]/ {exit}
    inside {print}
  ' "$stack"
}

assert_has_networks() {
  vm=$1
  shift
  body=$(section "$vm")
  for network in "$@"; do
    grep -Fq -- "- network: $network" <<<"$body"
  done
  count=$(grep -Fc -- '- network:' <<<"$body")
  test "$count" -eq "$#"
}

grep -Fqx 'name: nico-local-dpf' "$stack"
for network in \
  nico-local-dpf-admin nico-local-dpf-oob-underlay nico-local-dpf-fabric \
  nico-local-dpf-host-link-1 nico-local-dpf-host-link-2; do
  grep -Fq "  $network:" "$stack"
done
if grep -Fq 'nico-local-dpf-bmc-admin' "$stack"; then
  echo 'DPF stack still collapses admin and OOB underlay' >&2
  exit 1
fi

assert_has_networks nico-local-dpf-nico \
  nico-local-dpf-admin nico-local-dpf-oob-underlay nico-local-dpf-fabric
for number in 1 2; do
  # Hosts provision through the modeled mlx5 function, without virtio NICs.
  host_body=$(section "nico-local-dpf-host-$number")
  grep -Fq '    nics: []' <<<"$host_body"
  if grep -Fq -- '- network:' <<<"$host_body"; then
    echo "tenant host $number has an unexpected network attachment" >&2
    exit 1
  fi
  grep -Fq "source: mlx5nic-$number" <<<"$host_body"
  grep -Fq 'port: host' <<<"$host_body"
  assert_has_networks "nico-local-dpf-dpu-$number" \
    nico-local-dpf-oob-underlay "nico-local-dpf-boot-isolated-$number" \
    "nico-local-dpf-host-link-$number" "nico-local-dpf-boot-isolated-${number}b"
  assert_has_networks "nico-local-dpf-host-bmc-$number" nico-local-dpf-oob-underlay
  assert_has_networks "nico-local-dpf-dpu-bmc-$number" nico-local-dpf-oob-underlay
done
tor_networks=(nico-local-dpf-fabric)
for number in {1..16}; do
  tor_networks+=("nico-local-dpf-uplink-$number" "nico-local-dpf-uplink-${number}b")
done
assert_has_networks nico-local-dpf-tor "${tor_networks[@]}"
test "$(grep -Fc 'image: nico-local-dpf/dpu-target' "$stack")" -eq 2
test "$(grep -Ec '^[[:space:]]+(image|tag): nico-local-dpf/host$' "$stack")" -eq 2
test ! -e "$example_dir/nico-bootstrap.vm.yaml"

grep -Fq 'NICO_OOB_MAC:' "$stack"
grep -Fq 'value: nico-vm-oob' "$stack"
grep -Fq 'nico-vm-oob' "$control_plane/configure-runtime.sh"
grep -Fq '05-vm-nico-$role-port.network' "$control_plane/configure-runtime.sh"
grep -Fq 'KeepConfiguration=yes' "$control_plane/configure-runtime.sh"
grep -Fq 'NICO_DPF_DPU_INTERFACE=nico-vm-oob' "$control_plane/topology.env"
grep -Fq 'name: vm-admin' "$lab_dir/k8s/networks.yaml"
grep -Fq 'name: vm-oob' "$lab_dir/k8s/networks.yaml"
grep -Fq 'interface:"admin"' "$lab_dir/attach-nico.sh"
grep -Fq 'interface:"oob"' "$lab_dir/attach-nico.sh"

if rg -n -- '--skip-[a-z-]+' \
    "$example_dir/prepare.sh" "$example_dir/provision-dpf.sh" \
    "$example_dir/dpu" "$example_dir/src" "$lab_dir"; then
  echo 'NICo-local DPF contains a forbidden skip flag' >&2
  exit 1
fi
if rg -n 'defer-dpf-site-activation|nico-dpu-agent-dpf-host-flint|nico-local-qemu-dpuagent' \
    "$repo_root/library/nico" -g '!**/tests/**' ||
  rg -n 'defer-dpf-site-activation|nico-dpu-agent-dpf-host-flint|nico-local-qemu-dpuagent' \
    "$example_dir" -g '!**/tests/**'; then
  echo 'NICo-local DPF contains a forbidden upstream source patch' >&2
  exit 1
fi
test ! -e "$example_dir/dpu/build-dpf-agent.sh"
test ! -e "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"
test ! -e "$example_dir/dpu/nico-local-qemu-dpuagent.patch"
test ! -e "$control_plane/defer-dpf-site-activation.patch"

grep -Fq 'dpu-config-media.patch' "$repo_root/library/bmc/bmc-mock/build.sh"
if grep -Fq 'BMC_MOCK_IMAGE:' "$stack"; then
  echo 'NICo BMCs must inherit the library application instead of pulling from the controller' >&2
  exit 1
fi
grep -Fq '. /etc/vm/bmc-defaults' "$example_dir/bmc/first-boot.sh"
if find "$repo_root/library/nico" "$example_dir" -type f -name '*.patch' \
    ! -path '*/bmc-mock/*' \
    -print -quit | grep -q .; then
  echo 'an unapproved source patch remains in the NICo DPF path' >&2
  exit 1
fi

shim_names=(
  bmc-proxy dhcp-relay firmware-installer firmware-media hardware-init
  registry-proxy installer-media
)
for shim in "${shim_names[@]}"; do
  test -f "$example_dir/src/$shim/main.go"
  grep -Fq 'package main' "$example_dir/src/$shim/main.go"
done
(cd "$repo_root" && go test ./examples/nico-local/src/...)

# VMaaS hosts use 32 GiB; native MFT and DPF services need 12 GiB per DPU.
test "$(grep -c 'memory_mib: 32768' "$example_dir/vm.yaml")" -eq 2
test "$(grep -c 'memory_mib: 12288' "$example_dir/vm.yaml")" -eq 2
# DPF API rollouts need room for the old and replacement API pods. Keep the
# library builder, its runtime defaults and the example's final image aligned.
for dpf_image in control-plane control-plane-dpf-arm64; do
  grep -Eq '^  memory + = 32768$' "$repo_root/library/nico/$dpf_image/build/Image.pkr.hcl"
  grep -Fq 'vm_memory_mib = "32768"' "$repo_root/library/nico/$dpf_image/build/Image.pkr.hcl"
done
grep -Fq 'PKR_VAR_nico_build_memory_mib=32768' "$example_dir/prepare.sh"
grep -Fq 'value: oci://192.168.49.250:32443/nico' "$example_dir/vm.yaml"
grep -Fq 'NICO_DPF_HELM_REPOSITORY=oci://192.168.49.250:32443/nico' \
  "$control_plane/topology.env"

grep -Fq 'source      = var.nico_local_firmware_media_binary' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'source      = var.nico_local_hardware_init_binary' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'source      = var.nico_local_dhcp_relay_binary' "$lab_dir/Image.pkr.hcl"
grep -Fq 'source      = var.nico_local_firmware_installer_binary' "$lab_dir/Image.pkr.hcl"
grep -Fq 'source      = var.nico_local_host_firmware_installer_binary' "$lab_dir/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/nico-local-configure-dpf-bfb' "$lab_dir/finalize.sh"
grep -Fq '[dpf.deployments.bf3]' "$lab_dir/configure-dpf-bfb.sh"
grep -Fq '/Actions/Oem/VM.BootOnce' "$example_dir/src/bmc-proxy/main.go"
grep -Fq 'Oem.VM.MediaId' "$example_dir/src/bmc-proxy/main.go"
if rg -n 'systemResetPath|BootSourceOverride|BFB-URL:' "$example_dir/src/bmc-proxy/main.go"; then
  echo 'BMC proxy retained the legacy PXE/reset installation trigger' >&2
  exit 1
fi
grep -Fq 'mediaAddress:' "$example_dir/src/bmc-proxy/main.go"
grep -Fq 'dhcp_relay_manifest=/tmp/nico-local-dhcp-relay-dpf.yaml' \
  "$lab_dir/provision.sh"
grep -Fq 'command: [/nico-local-dhcp-relay]' \
  "$lab_dir/k8s/dhcp-relay-dpf.yaml"
if rg -n 'python|relay.py|ConfigMap|NICO_LOCAL_REGISTRY' \
    "$lab_dir/k8s/dhcp-relay-dpf.yaml"; then
  echo 'DPF image still carries retired DHCP-relay behavior' >&2
  exit 1
fi

# Explanatory comments may name the independent firmware consumer; only
# executable source is relevant to this private-boundary check.
if sed '/^[[:space:]]*\/\//d' "$example_dir/src/bmc-proxy/main.go" |
    rg -n 'firmware-media|mlxprivhost|nico-hardware-shim|/run/nico|localhost'; then
  echo 'BMC proxy calls an example-private firmware boundary' >&2
  exit 1
fi
grep -Fq 'VirtualMedia/ConfigCd/Actions/VirtualMedia.InsertMedia' \
  "$example_dir/src/bmc-proxy/main.go"
grep -Fq 'UpdateService/Actions/UpdateService.SimpleUpdate' \
  "$example_dir/src/bmc-proxy/main.go"
grep -Fq 'redfishInterface      = "nico-vm-oob"' \
  "$example_dir/src/bmc-proxy/main.go"

grep -Fq 'openssl req -x509 -newkey rsa:2048 -nodes -days 30' \
  "$lab_dir/enable-dpf-compatibility.sh"
if grep -Fq 'test -s "$certificate"' "$lab_dir/enable-dpf-compatibility.sh"; then
  echo 'launch-time proxy certificate rotation can be bypassed' >&2
  exit 1
fi

grep -Fq '"$prepare_control_plane" --prepare-control-plane' "$lab_dir/first-boot.sh"
grep -Fq '"$provision_lab"' "$lab_dir/first-boot.sh"
grep -Fq '. "$environment_file"' "$lab_dir/first-boot.sh"
grep -Fq 'test -f /run/vm-nico-control-plane-ready' "$lab_dir/Image.pkr.hcl"
grep -Fq 'NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts' \
  "$lab_dir/provision-lab.sh"
if rg -n 'nico-local-pxe-static' "$lab_dir/first-boot.sh" "$lab_dir/provision-lab.sh"; then
  echo 'runtime discovery selected the incomplete static PXE base image' >&2
  exit 1
fi
grep -Fq '"$assets/attach-nico.sh"' "$lab_dir/provision-lab.sh"
grep -Fq 'daemon_tree_runs_client()' "$example_dir/prepare.sh"
grep -Fq '/proc/$current/task/$current/children' "$example_dir/prepare.sh"
grep -Fq 'NICO_LOCAL_CARGO_HOME' "$example_dir/prepare.sh"
if rg -n 'vm shell|provision-lab|attach-nico|kubectl' "$example_dir/enroll.sh"; then
  echo 'enroll.sh bypasses the public owner interface' >&2
  exit 1
fi

grep -Fq 'get dpuflavors' "$lab_dir/configure-static-dpf.sh"
grep -Fq 'rawConfigScript' "$lab_dir/configure-static-dpf.sh"
grep -Fq 'native_spec=' "$lab_dir/configure-static-dpf.sh"
grep -Fq 'datapath_type=netdev' "$example_dir/dpu/native-ovs.sh"
if rg -n 'resourceType[=:].*veth|DPUServiceNAD.*veth' \
    "$example_dir/provision-dpf.sh" "$lab_dir"; then
  echo 'example rewrites a DPF service resource type' >&2
  exit 1
fi

bash -n \
  "$example_dir/prepare.sh" "$example_dir/enroll.sh" "$example_dir/configure-tenant.sh" \
  "$example_dir/get-token.sh" "$example_dir/provision-dpf.sh" \
  "$example_dir/verify-tenant.sh" "$example_dir/check-native-stack.sh" \
  "$lab_dir/attach-nico.sh" "$lab_dir/first-boot.sh" \
  "$lab_dir/configure-dpf-bfb.sh" "$lab_dir/configure-host-os.sh" \
  "$lab_dir/provision-lab.sh" \
  "$control_plane/configure-runtime.sh"
sh -n "$lab_dir/configure-vpc.sh" "$example_dir/hbn-observations.sh" \
  "$example_dir/fabric/first-boot.sh" "$example_dir/dpu/configure-hbn-apparmor.sh"

keycloak_hostname_line=$(grep -n 'KC_HOSTNAME_URL=http://keycloak.nico-rest:8082' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
keycloak_ready_line=$(grep -n 'deployment/keycloak -n nico-rest --timeout=15m' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
rest_replacement_line=$(grep -n "app=nico-rest-api,app.kubernetes.io/name=nico-rest-api,app.kubernetes.io/component=api" \
  "$lab_dir/finalize.sh" | cut -d: -f1)
host_os_line=$(grep -n '/usr/local/libexec/nico-local-configure-host-os' \
  "$lab_dir/finalize.sh" | cut -d: -f1)
if [[ -z "$keycloak_hostname_line" || -z "$keycloak_ready_line" ||
      -z "$rest_replacement_line" || -z "$host_os_line" ]] ||
  (( keycloak_hostname_line >= keycloak_ready_line ||
     keycloak_ready_line >= rest_replacement_line ||
     rest_replacement_line >= host_os_line )); then
  echo 'static NICo REST work can race Keycloak issuer registration' >&2
  exit 1
fi

echo 'NICo-local DPF architecture ownership, bare targets, split networks, and public enrollment are enforced.'
