#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
vm_binary=${VM_BIN:-$repo_root/build/bin/vm}
deps_dir=$repo_root/library/nico/deps
images_dir=$repo_root/library/nico/images
nico_dir=$repo_root/library/nico/control-plane
lab_dir=$repo_root/library/nico/lab

[[ -x "$vm_binary" ]] || {
  printf 'repository-built vm is missing: %s\n' "$vm_binary" >&2
  exit 1
}

"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$example_dir/control-plane.vm.yaml" >/dev/null
"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$lab_dir/bootstrap.vm.yaml" >/dev/null
"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$example_dir/vm.yaml" >/dev/null

for script in \
  guest-kubectl.sh \
  pxe-boot-dpus.sh \
  refresh-bmcs.sh \
  render-selected-stack.sh \
  run.sh \
  select-instances.sh \
  test.sh \
  get-token.sh \
  verify.sh \
  verify-agents.sh \
  verify-power-control.sh \
  verify-control-plane-restart.sh \
  down.sh \
  "$lab_dir/attach-nico.sh" \
  "$lab_dir/detach-nico.sh" \
  "$lab_dir/seed-credentials.sh" \
  "$lab_dir/configure-example.sh" \
  "$lab_dir/provision.sh" \
  "$lab_dir/build-inputs.sh" \
  "$lab_dir/cleanup-build-inputs.sh" \
  "$lab_dir/build-pxe-artifacts.sh" \
  "$lab_dir/provision-lab.sh" \
  "$lab_dir/wait-rest-api.sh" \
  "$lab_dir/finalize.sh" \
  "$deps_dir/enable-addons.sh" \
  "$deps_dir/first-boot.sh" \
  "$deps_dir/provision.sh" \
  "$deps_dir/wait-registry.sh" \
  "$images_dir/build-arm64-nico.sh" \
  "$images_dir/build-dhcp-server.sh" \
  "$images_dir/build-dpu-agent.sh" \
  "$images_dir/provision.sh" \
  "$nico_dir/configure-runtime.sh" \
  "$nico_dir/first-boot.sh" \
  "$nico_dir/prepare-certificate-refresh.sh" \
  "$nico_dir/refresh-certificates.sh" \
  "$nico_dir/provision.sh" \
  "$nico_dir/unseal-vault.sh"; do
  case "$script" in
    /*) bash -n "$script" ;;
    *) bash -n "$example_dir/$script" ;;
  esac
done

for script in run.sh; do
  [[ -x "$example_dir/$script" ]] || {
    printf 'NICo-local entrypoint is not executable: %s\n' "$example_dir/$script" >&2
    exit 1
  }
done

# The reusable library owns the complete build and deployment pipeline.
grep -Fq 'vm_from = "library/ubuntu-26.04-amd64"' "$deps_dir/build/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico-deps"' "$images_dir/build/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico-images"' "$nico_dir/build/Image.pkr.hcl"
grep -Fq 'vm_from = "library/nico"' "$lab_dir/build/Image.pkr.hcl"

grep -Fq 'snap install microk8s' "$deps_dir/first-boot.sh"
grep -Fq 'dns hostpath-storage helm3 community multus registry' \
  "$deps_dir/first-boot.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$deps_dir/first-boot.sh"
grep -Fq 'curl --connect-timeout 2 --max-time 5' \
  "$deps_dir/wait-registry.sh"
grep -Fq 'docker-buildx docker.io git golang-go' "$deps_dir/provision.sh"
grep -Fq 'helmfile_version=1.7.2' "$deps_dir/provision.sh"
grep -Fq 'sha256sum --check --strict' "$deps_dir/provision.sh"

grep -Fq 'git clone --depth 1 --branch "$NICO_BRANCH" --recurse-submodules' \
  "$images_dir/provision.sh"
grep -Fq 'make -C "$source_dir" images-core' "$images_dir/provision.sh"
grep -Fq 'make -C "$source_dir/rest-api" docker-build' "$images_dir/provision.sh"
grep -Fq 'REST_IMAGES="$image"' "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-build-arm64 "$source_dir"' \
  "$images_dir/provision.sh"
if rg -n 'nico-bmc-mock|configurable-dpu-firmware|nico-flint|nico-hardware-shim|nico-local-pxe' \
    "$deps_dir" "$images_dir" "$nico_dir"; then
  printf 'NICo dependency, image, and control-plane layers contain lab-only code\n' >&2
  exit 1
fi
grep -Fq 'docker pull --platform linux/amd64 quay.io/keycloak/keycloak:24.0' \
  "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/forge-scout' "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/source-revision' "$images_dir/provision.sh"
if grep -Fq 'helm-prereqs/setup.sh' "$images_dir/provision.sh"; then
  printf 'library/nico-images must build and retain images without deploying NICo\n' >&2
  exit 1
fi

grep -Fq '"$source_dir/helm-prereqs/setup.sh" -y --skip-dpf \' \
  "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$nico_dir/provision.sh"
grep -Fq -- '--metallb-config /tmp/nico-metallb-config </dev/null' \
  "$nico_dir/provision.sh"
grep -Fq -- '--core-values /tmp/nico-core-values.yaml' "$nico_dir/provision.sh"
grep -Fq 'systemctl enable vm-nico-vault-unseal.service' "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$nico_dir/provision.sh"
if rg -n 'git clone|images-core|REST_IMAGES=|docker buildx build' \
    "$nico_dir/provision.sh"; then
  printf 'library/nico must deploy the retained payload without rebuilding it\n' >&2
  exit 1
fi

# The fourth library layer owns all behavioral lab fixtures, but cannot own
# the upstream NICo source build or control-plane deployment.
grep -Fq 'test -s /usr/share/nico/forge-scout' \
  "$lab_dir/provision.sh"
grep -Fq 'cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe' \
  "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/build.sh' "$lab_dir/provision.sh"
grep -Fq 'qemu-user-binfmt' "$lab_dir/provision.sh"
grep -Fq '/proc/sys/fs/binfmt_misc/qemu-aarch64' \
  "$lab_dir/provision.sh"
grep -Fq 'ARM64 binfmt support is unavailable in the control-plane VM' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-ubuntu:26.04}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'builder_image=${NICO_LOCAL_PXE_BUILDER_IMAGE:-nico-local-pxe-builder:nico-local}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'artifact_base_image=${NICO_LOCAL_PXE_ARTIFACT_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'artifact_image=${NICO_LOCAL_PXE_ARTIFACT_BUILD_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'PXE_ARTIFACT_IMAGE=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}' \
  "$lab_dir/attach-nico.sh"
if grep -Fq 'builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE tooling must not pull NICo Core as its builder image\n' >&2
  exit 1
fi
if rg -n 'git clone|images-core|REST_IMAGES=|helm-prereqs/setup.sh|build-arm64-nico' \
    "$lab_dir"; then
  printf 'library/nico/lab must not build or deploy upstream NICo\n' >&2
  exit 1
fi
grep -Fq 'NICO_CONFIGURE_RUNTIME=false' \
  "$lab_dir/build/Image.pkr.hcl"
grep -Fq 'source      = var.nico_dpu_image' \
  "$lab_dir/build/Image.pkr.hcl"
grep -Fq 'default = "../output/dpu-image.vmi"' \
  "$lab_dir/build/Image.pkr.hcl"
provision_line=$(rg -n 'script[[:space:]]+=[[:space:]]+"../provision.sh"' \
  "$lab_dir/build/Image.pkr.hcl" | cut -d: -f1)
dpu_upload_line=$(rg -n 'source[[:space:]]+=[[:space:]]+var.nico_dpu_image' \
  "$lab_dir/build/Image.pkr.hcl" | cut -d: -f1)
finalize_line=$(rg -n 'script[[:space:]]+=[[:space:]]+"../finalize.sh"' \
  "$lab_dir/build/Image.pkr.hcl" | cut -d: -f1)
if (( provision_line >= dpu_upload_line || dpu_upload_line >= finalize_line )); then
  printf 'NICo-local must stage its DPU VMI after heavy provisioning and before finalization\n' >&2
  exit 1
fi
grep -Fq '/usr/local/libexec/nico-local-build-pxe-artifacts \' \
  "$lab_dir/finalize.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$lab_dir/finalize.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$lab_dir/finalize.sh"
grep -Fq 'rollout restart \' "$lab_dir/provision-lab.sh"
grep -Fq 'deployment/nico-rest-api -n nico-rest >/dev/null' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'deployment/nico-rest-api -n nico-rest --timeout=15m' \
  "$lab_dir/provision-lab.sh"
grep -Fq '"$assets/wait-rest-api.sh"' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'source      = "../wait-rest-api.sh"' \
  "$lab_dir/build/Image.pkr.hcl"
grep -Fq '/usr/share/nico-local/wait-rest-api.sh' \
  "$lab_dir/provision.sh"
grep -Fq 'source      = "../boot-artifacts/unwrap-vendor-uki.py"' \
  "$lab_dir/build/Image.pkr.hcl"
grep -Fq '/usr/share/nico-local/boot-artifacts/unwrap-vendor-uki.py' \
  "$lab_dir/provision.sh"
grep -Fq -- '--postinst-script=/work/nico-local-unwrap-vendor-uki.postinst.chroot' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'NICO_LOCAL_DPU_NUMBERS="${NICO_LOCAL_DPU_NUMBERS:-1}"' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'dpu_numbers=${NICO_LOCAL_DPU_NUMBERS:-1}' \
  "$lab_dir/configure-example.sh"
grep -Fq 'for number in $selected_numbers' \
  "$lab_dir/configure-example.sh"

for assignment in \
  'NICO_ADMIN_MAC:' \
  'NICO_FABRIC_MAC:' \
  'NICO_ADMIN_ADDRESS:' \
  'NICO_NETWORK_MTU:'; do
  grep -Fq "$assignment" "$example_dir/control-plane.vm.yaml"
done
grep -Fq ': "${NICO_ADMIN_MAC:?NICO_ADMIN_MAC is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq ': "${NICO_FABRIC_MAC:?NICO_FABRIC_MAC is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq ': "${NICO_ADMIN_ADDRESS:?NICO_ADMIN_ADDRESS is required}"' \
  "$nico_dir/configure-runtime.sh"
grep -Fq 'mtu=${NICO_NETWORK_MTU:-1500}' "$nico_dir/configure-runtime.sh"
grep -Fq 'After=cloud-init-network.service' \
  "$nico_dir/configure-runtime.service"
grep -Fq 'Before=snap.microk8s.daemon-kubelite.service' \
  "$nico_dir/configure-runtime.service"
grep -Fq 'ExecStart=/usr/local/libexec/vm-nico-configure-runtime' \
  "$nico_dir/configure-runtime.service"
grep -Fq 'systemctl enable vm-nico-configure-runtime.service' \
  "$nico_dir/provision.sh"
for image_file in "$nico_dir/build/Image.pkr.hcl" "$lab_dir/build/Image.pkr.hcl"; do
  grep -Fq "ip -d link show dev nico-vm-admin | grep -q ' bridge '" \
    "$image_file"
  grep -Fq "ip -d link show dev nico-vm-fabric | grep -q ' bridge '" \
    "$image_file"
done

for image_file in \
    "$deps_dir/build/Image.pkr.hcl" \
    "$images_dir/build/Image.pkr.hcl" \
    "$nico_dir/build/Image.pkr.hcl" \
    "$lab_dir/build/Image.pkr.hcl"; do
  grep -Fq 'disk_discard         = "unmap"' "$image_file"
  grep -Fq 'disk_detect_zeroes   = "unmap"' "$image_file"
  grep -Fq 'cpu_model            = "max"' "$image_file"
done

grep -Fq 'image: library/nico-lab' "$example_dir/control-plane.vm.yaml"
grep -Fq 'image: library/nico' "$lab_dir/bootstrap.vm.yaml"
grep -Fq 'image: nico-local/dpu' "$example_dir/vm.yaml"
grep -Fq 'image: nico-local/bmc' "$example_dir/vm.yaml"
grep -Fq 'expected_count=$((1 + (4 * NICO_LOCAL_DPU_COUNT)))' \
  "$example_dir/verify.sh"
grep -Fq 'sudo -n test -x /opt/forge/forge-scout' \
  "$example_dir/verify-agents.sh"
grep -Fq 'machine=${NICO_LOCAL_CONTROL_PLANE_MACHINE:-nico-local-nico}' \
  "$example_dir/verify-control-plane-restart.sh"
grep -Fq '.network.name == $network and .network.namespace_pid > 0' \
  "$example_dir/verify.sh"
grep -Fq '10.120.0.176/24' "$lab_dir/attach-nico.sh"
grep -Fq -- '--field-selector=status.phase=Failed' \
  "$lab_dir/attach-nico.sh"
grep -Fq 'sudo cat /usr/share/nico/forge-scout' "$lab_dir/build-inputs.sh"
grep -Fq 'sudo env NICO_LOCAL_DPU_NUMBERS="$NICO_LOCAL_DPU_NUMBERS"' \
  "$example_dir/run.sh"
grep -Fq '"$example_dir/render-selected-stack.sh" >"$selected_stack"' \
  "$example_dir/run.sh"
grep -Fq 'nico-deps \' "$example_dir/run.sh"
grep -Fq 'nico-images \' "$example_dir/run.sh"
grep -Fq 'nico-lab;' "$example_dir/run.sh"
grep -Fq '"$VM_BIN" setup' "$example_dir/run.sh"
grep -Fq '"$VM_BIN" --state-dir "$STATE_DIR" list -q' "$example_dir/run.sh"
grep -Fq 'vm daemon did not become ready after setup' "$example_dir/run.sh"
grep -Fq 'bash "$repo_root/scripts/build-local-library.sh"' "$example_dir/run.sh"
grep -Fq 'VM_LIBRARY_BUILD_DPU_REFERENCE' "$lab_dir/build-inputs.sh"
grep -Fq 'vm image pull --tag library/dpu "$DPU_REFERENCE"' \
  "$lab_dir/build-inputs.sh"
grep -Fq 'vm image build -t nico-lab/dpu-input "$DPU_INPUT_DIR"' \
  "$lab_dir/build-inputs.sh"
grep -Fq 'vm image export nico-lab/dpu-input --output "$DPU_VMI"' \
  "$lab_dir/build-inputs.sh"
if grep -Fq 'nico-local-build-pxe-artifacts -' "$example_dir/run.sh"; then
  printf 'NICo-local must bake PXE artifacts into the control-plane image\n' >&2
  exit 1
fi

grep -Fq '192.168.50.1:32000/nico/bmc-mock:nico-local' \
  "$example_dir/bmc/Image.pkr.hcl"
grep -Fq '192.168.49.250:32000/nico/forge-dpu-agent:nico-local' \
  "$lab_dir/dpu-input/Image.pkr.hcl"
grep -Fq '/api/v0/cloud-init/dpu/user-data' \
  "$lab_dir/dpu-input/Image.pkr.hcl"
grep -Fq 'f /dev/mst/mt41692_pciconf0 0600 root root -' \
  "$repo_root/library/dpu/vm-nico-agent-filesystem.conf"
grep -Fq 'sudo /snap/bin/microk8s kubectl' "$example_dir/guest-kubectl.sh"
grep -Fq '/usr/local/libexec/nico-local-oci-append \' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin/nico-local-tftpd"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'pxe_release=${NICO_LOCAL_PXE_RELEASE:-noble}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'e2fsprogs qemu-user-binfmt qemu-utils' "$lab_dir/provision.sh"
grep -Fq 'qemu-img convert -p -f qcow2 -O qcow2 "$dpu_layer" "$flattened_dpu"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'qemu-img compare -p -f qcow2 -F qcow2 "$dpu_layer" "$flattened_dpu"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'qemu-nbd --connect="$nbd_device" --format=qcow2 "$flattened_dpu"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'e2fsck -f -y "$dpu_root_partition"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'e2fsck -f -n "$dpu_root_partition"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$payload_fsck_dir/ld-linux-aarch64.so.1"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'libext2fs.so.2' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'chain_dir=$(mktemp -d /dev/shm/nico-local-dpu-chain.XXXXXX)' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'tar -xzf "$1" -C "$chain_dir"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'NICO_LOCAL_PXE_CONSUME_INPUT=1' "$lab_dir/finalize.sh"
if grep -Fq 'install -m 0600 -- "$1" "$work_dir/dpu-image.vmi"' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE build still duplicates its staged VMI on disk\n' >&2
  exit 1
fi
grep -Fq '(has("backing-filename") | not)' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'public/blobs/internal/dpu-image/disk.qcow2' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/dpu-image/disk.qcow2"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'test -s \"$dpu_destination/disk.qcow2\"' \
  "$lab_dir/k8s/pxe-patch.json"
if rg -n 'top-hash|layers/.+disk\.qcow2' "$lab_dir/k8s/pxe-patch.json"; then
  printf 'NICo-local PXE init still validates the retired dependent QCOW chain\n' >&2
  exit 1
fi
grep -Fq 'test -s "$dpu_root/disk.qcow2"' "$example_dir/verify.sh"
if rg -n 'top-hash|layers/.+disk\.qcow2' "$example_dir/verify.sh"; then
  printf 'NICo-local verification still validates the retired dependent QCOW chain\n' >&2
  exit 1
fi
if grep -Fq 'mv "$work_dir/dpu-image" "$context_dir/dpu-image"' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE artifacts still publish the dependent QCOW chain\n' >&2
  exit 1
fi
grep -Fq -- '--env NICO_LOCAL_PXE_RELEASE="$pxe_release"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--release="$NICO_LOCAL_PXE_RELEASE"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--kernel-command-line-extra=console=ttyAMA0,115200' \
  "$lab_dir/build-pxe-artifacts.sh"
if grep -Fq '"$context_dir/nico-local-tftpd"' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local TFTP binary is not installed at its pod command path\n' >&2
  exit 1
fi
grep -Fq 'convert_attempts=3' "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'for attempt in $(seq 1 "$convert_attempts")' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'qemu-img compare -p -f qcow2 -F raw' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'NICO_LOCAL_PAYLOAD_FSCK_ROOT:-/opt/forge/payload-fsck' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'run_payload_fsck -f -y "${image_disk}1"' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'run_payload_fsck -f -n "${image_disk}1"' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
if grep -Eq '(^|[[:space:]])e2fsck([[:space:]]|$)' \
    "$lab_dir/boot-artifacts/disk-imaging.sh"; then
  printf 'NICo-local PXE imaging invokes its older e2fsck directly\n' >&2
  exit 1
fi
grep -Fq 'Image conversion or verification failed after $convert_attempts attempts' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
if grep -Fq 'docker buildx build --platform linux/amd64 --push' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE artifacts must reuse registry layers without pulling NICo Core\n' >&2
  exit 1
fi
if rg -n 'nico-local-pxe-Dockerfile|boot-artifacts/Dockerfile' \
    "$lab_dir/build/Image.pkr.hcl" "$lab_dir/provision.sh"; then
  printf 'NICo-local lab image still references the retired PXE Dockerfile\n' >&2
  exit 1
fi
grep -Fq 'if output=\$("\$cli" "\$@" 2>&1); then' \
  "$lab_dir/seed-credentials.sh"
grep -Fq 'REGISTRY_LISTEN = ("192.168.50.1", 32000)' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'REGISTRY_UPSTREAM = ("192.168.49.250", 32000)' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'add: [NET_BIND_SERVICE, NET_RAW]' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq '"$NICO_LOCAL_FIRST_DPU_NUMBER" dpu' "$example_dir/test.sh"
grep -Fq '/usr/share/nico-local/detach-nico.sh' "$example_dir/down.sh"
grep -Fq '"mountPath":"/forge-boot-artifacts","$patch":"delete"' \
  "$lab_dir/detach-nico.sh"
grep -Fq 'control-plane.vm.yaml' "$example_dir/down.sh"
grep -Fq 'shell "$machine" -- \' "$example_dir/get-token.sh"
for script in "$lab_dir/provision-lab.sh" "$example_dir/get-token.sh"; do
  grep -Fq -- '--resolve "$keycloak_hostname:8082:$keycloak_ip"' \
    "$script"
  grep -Fq 'http://$keycloak_hostname:8082/realms/nico/protocol/openid-connect/token' \
    "$script"
done

if grep -Eq '(^|[[:space:]])helm([[:space:]]|$)|/snap/microk8s/current/kubectl' \
    "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Helm or kubectl\n' >&2
  exit 1
fi
if grep -Fq '/path/to/infra-controller' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not accept host NICo source\n' >&2
  exit 1
fi
if grep -Fq 'docker ' "$example_dir/run.sh"; then
  printf 'NICo-local orchestration must not invoke host Docker\n' >&2
  exit 1
fi

grep -Fq 'vm-nico-refresh-certificates' "$nico_dir/first-boot.sh"
grep -Fq 'systemctl_command" restart \' "$nico_dir/first-boot.sh"
grep -Fq 'install -d -m 0755 /var/lib/vm' \
  "$nico_dir/prepare-certificate-refresh.sh"
grep -Fq 'vm-nico-vault-unseal.service' \
  "$example_dir/verify-control-plane-restart.sh"

values_test_dir=$(mktemp -d)
trap 'rm -rf -- "$values_test_dir"' EXIT

single_stack="$values_test_dir/single-stack.yaml"
NICO_LOCAL_DPU_NUMBERS=2 \
  "$example_dir/render-selected-stack.sh" >"$single_stack"
"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$single_stack" >/dev/null
for expected in \
    'host-link-2:' \
    'nico-local-host-2:' \
    'nico-local-dpu-2:' \
    'nico-local-host-bmc-2:' \
    'nico-local-dpu-bmc-2:'; do
  grep -Fq "$expected" "$single_stack"
done
if grep -Eq 'host-link-[13]:|nico-local-(host|dpu|host-bmc|dpu-bmc)-[13]:' \
    "$single_stack"; then
  printf 'single-instance NICo-local stack contains an unselected system\n' >&2
  exit 1
fi

multi_stack="$values_test_dir/multi-stack.yaml"
NICO_LOCAL_DPU_NUMBERS='1 3' \
  "$example_dir/render-selected-stack.sh" >"$multi_stack"
"$vm_binary" --state-dir "$repo_root/.state" stack validate \
  -f "$multi_stack" >/dev/null
grep -Fq 'nico-local-dpu-1:' "$multi_stack"
grep -Fq 'nico-local-dpu-3:' "$multi_stack"
if grep -Fq 'nico-local-dpu-2:' "$multi_stack"; then
  printf 'multi-instance NICo-local stack contains unselected DPU 2\n' >&2
  exit 1
fi

if NICO_LOCAL_DPU_NUMBERS='1 1' \
    "$example_dir/render-selected-stack.sh" \
    >"$values_test_dir/invalid-stack.yaml" \
    2>"$values_test_dir/invalid-selection"; then
  printf 'NICo-local instance selection accepted a duplicate number\n' >&2
  exit 1
fi
grep -Fq 'must not contain duplicate DPU number 1' \
  "$values_test_dir/invalid-selection"

printf '%s\n' enabled >"$values_test_dir/qemu-aarch64"
if NICO_LOCAL_QEMU_AARCH64_BINFMT="$values_test_dir/qemu-aarch64" \
  bash "$lab_dir/build-pxe-artifacts.sh" \
    "$values_test_dir/missing.vmi" 2>"$values_test_dir/pxe-usage"; then
  printf 'PXE builder accepted a missing DPU image input\n' >&2
  exit 1
fi
grep -Fq 'usage: nico-local-build-pxe-artifacts {-|DPU_IMAGE.vmi}' \
  "$values_test_dir/pxe-usage"

cat >"$values_test_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
test "$1" = enable
count=0
test ! -f "$VM_NICO_ADDON_TEST_COUNT" || count=$(cat "$VM_NICO_ADDON_TEST_COUNT")
count=$((count + 1))
printf '%s\n' "$count" >"$VM_NICO_ADDON_TEST_COUNT"
test "$count" -gt 1
SCRIPT
chmod +x "$values_test_dir/microk8s"
VM_NICO_ADDON_RETRY_DELAY_SECONDS=0 \
VM_NICO_ADDON_TEST_COUNT="$values_test_dir/addon-attempts" \
  "$deps_dir/enable-addons.sh" "$values_test_dir/microk8s" multus
test "$(cat "$values_test_dir/addon-attempts")" = 2

cat >"$values_test_dir/curl" <<'SCRIPT'
#!/bin/sh
set -eu
count=0
test ! -f "$VM_NICO_REGISTRY_TEST_COUNT" || count=$(cat "$VM_NICO_REGISTRY_TEST_COUNT")
count=$((count + 1))
printf '%s\n' "$count" >"$VM_NICO_REGISTRY_TEST_COUNT"
test "$count" -gt 1
SCRIPT
chmod +x "$values_test_dir/curl"
PATH="$values_test_dir:$PATH" \
VM_NICO_REGISTRY_WAIT_ATTEMPTS=2 \
VM_NICO_REGISTRY_RETRY_DELAY_SECONDS=0 \
VM_NICO_REGISTRY_TEST_COUNT="$values_test_dir/registry-attempts" \
  "$deps_dir/wait-registry.sh"
test "$(cat "$values_test_dir/registry-attempts")" = 2

python3 "$nico_dir/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core.yaml" \
  registry.example.test/nico \
  test-tag
for expected in \
  'imagePullSecrets: []' \
  'hostname: "nico-api.nico-local.test"' \
  'sitename = "nico-local-dns-lab"' \
  'allow_insecure_discovery = true' \
  'prefix = "192.168.49.0/24"' \
  'prefix = "192.168.50.0/24"' \
  'metallb.universe.tf/loadBalancerIPs: "192.168.49.221"' \
  'metallb.universe.tf/loadBalancerIPs: "192.168.49.200"' \
  'nameservers: "192.168.49.206"' \
  'repository: "registry.example.test/nico/nico-unbound"' \
  'tag: "test-tag"' \
  'addresses: ["192.168.49.203", "192.168.49.204", "192.168.49.205"]'; do
  grep -Fq "$expected" "$values_test_dir/nico-core.yaml"
done

cp "$test_dir/testdata/keycloak-production.yaml" "$values_test_dir/keycloak.yaml"
cp "$test_dir/testdata/keycloak-setup-production.sh" "$values_test_dir/keycloak-setup.sh"
python3 "$nico_dir/prepare-keycloak.py" \
  "$values_test_dir/keycloak.yaml" "$values_test_dir/keycloak-setup.sh"
grep -Fq 'image: localhost:32000/nico/keycloak:24.0' \
  "$values_test_dir/keycloak.yaml"
if grep -Fq 'imagePullSecrets:' "$values_test_dir/keycloak.yaml"; then
  printf 'NICo Keycloak must not require an image pull secret\n' >&2
  exit 1
fi

cp "$test_dir/testdata/vault-production.yaml" "$values_test_dir/vault.yaml"
cp "$test_dir/testdata/prereqs-production.yaml" "$values_test_dir/prereqs.yaml"
cp "$test_dir/testdata/unseal-production.sh" "$values_test_dir/unseal-vault.sh"
cp "$test_dir/testdata/preflight-production.sh" "$values_test_dir/preflight.sh"
python3 "$nico_dir/prepare-prereqs-values.py" \
  "$values_test_dir/vault.yaml" "$values_test_dir/prereqs.yaml" \
  "$values_test_dir/unseal-vault.sh" "$values_test_dir/preflight.sh"
grep -Fq 'replicas: 1' "$values_test_dir/vault.yaml"
grep -Fq 'min_quorum                    = 1' "$values_test_dir/vault.yaml"
grep -Fq 'instances: 1' "$values_test_dir/prereqs.yaml"
grep -Fq 'synchronousMode: false' "$values_test_dir/prereqs.yaml"
grep -Fq 'for POD in vault-0; do' "$values_test_dir/unseal-vault.sh"
grep -Fq '"${_schedulable}" -lt 1' "$values_test_dir/preflight.sh"

printf 'NICo library layering and NICo-local composition are valid.\n'
