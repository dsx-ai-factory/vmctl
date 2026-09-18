#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
. "$repo_root/examples/test-support/error-reporting.sh"
enable_example_test_error_reporting
vm_binary=${VM_BIN:-vm}
deps_dir=$repo_root/library/nico/deps
images_dir=$repo_root/library/nico/images
nico_dir=$repo_root/library/nico/control-plane
pxe_dir=$repo_root/library/nico/pxe
lab_dir=$repo_root/library/nico/lab
deps_recipe=$deps_dir/build/Image.pkr.hcl
deps_arm64_recipe=$repo_root/library/nico/deps-arm64/build/Image.pkr.hcl
images_recipe=$images_dir/build/Image.pkr.hcl
images_arm64_recipe=$repo_root/library/nico/images-arm64/build/Image.pkr.hcl
nico_recipe=$nico_dir/build/Image.pkr.hcl
nico_dpf_arm64_recipe=$repo_root/library/nico/control-plane-dpf-arm64/build/Image.pkr.hcl
pxe_recipe=$pxe_dir/build/Image.pkr.hcl
nico_arm64_recipe=$repo_root/library/nico/control-plane-arm64/build/Image.pkr.hcl
lab_recipe=$lab_dir/Image.pkr.hcl
values_test_dir=$(mktemp -d)
trap 'rm -rf -- "$values_test_dir"' EXIT

rg_matches() {
  local status=0
  rg "$@" || status=$?
  case "$status" in
    0) return 0 ;;
    1) return 1 ;;
    *) exit "$status" ;;
  esac
}

if ! vm_binary=$(command -v "$vm_binary"); then
  printf 'vm command is unavailable\n' >&2
  printf '  command: %s\n' "${VM_BIN:-vm}" >&2
  printf '  hint: install vm in PATH or set VM_BIN to an executable\n' >&2
  exit 1
fi

VM_STATE_DIR="$values_test_dir/validation-state" "$vm_binary" stack validate \
  -f "$example_dir/nico-bootstrap.vm.yaml" >/dev/null
VM_STATE_DIR="$values_test_dir/validation-state" "$vm_binary" stack validate \
  -f "$example_dir/vm.yaml" >/dev/null

dpu_pxe_urls=$(awk '
  $1 == "NICO_PXE_URL:" {
    getline
    if ($1 == "value:" && $2 == "http://192.168.50.201:8080") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_pxe_urls" -eq 3 ]] || {
  printf 'all three installed DPUs must use the BMC-side PXE HTTP address\n' >&2
  exit 1
}
dpu_pxe_dns_addresses=$(awk '
  $1 == "NICO_PXE_DNS_ADDRESS:" {
    getline
    if ($1 == "value:" && $2 == "192.168.50.201") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_pxe_dns_addresses" -eq 3 ]] || {
  printf 'all three installed DPUs must resolve PXE on the BMC-side address\n' >&2
  exit 1
}
dpu_agent_images=$(awk '
  $1 == "NICO_DPU_AGENT_IMAGE:" {
    getline
    if ($1 == "value:" && $2 == "192.168.50.1:32000/nico/forge-dpu-agent:nico-local") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_agent_images" -eq 3 ]] || {
  printf 'all three installed DPUs must pull dpu-agent through the BMC-side registry proxy\n' >&2
  exit 1
}
dpu_dhcp_images=$(awk '
  $1 == "NICO_DHCP_SERVER_IMAGE:" {
    getline
    if ($1 == "value:" && $2 == "192.168.50.1:32000/nico/forge-dhcp-server:nico-local") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_dhcp_images" -eq 3 ]] || {
  printf 'all three installed DPUs must pull the DHCP server through the BMC-side registry proxy\n' >&2
  exit 1
}

for stack in vm.yaml nico-bootstrap.vm.yaml; do
  site_fabric_prefix=$(awk '
    $1 == "NICO_SITE_FABRIC_PREFIX:" {
      getline
      if ($1 == "value:") print $2
    }
  ' "$example_dir/$stack")
  [[ "$site_fabric_prefix" == 10.123.0.0/24 ]] || {
    printf '%s must use the private host-link range as NICo tenant fabric prefix\n' \
      "$stack" >&2
    exit 1
  }
done
grep -Fq 'SITE_IP_PREFIX=${NICO_LOCAL_SITE_IP_PREFIX:-10.123.0.0}' \
  "$example_dir/configure-vpc.sh"
grep -Fq 'SITE_IP_PREFIX_LENGTH=${NICO_LOCAL_SITE_IP_PREFIX_LENGTH:-24}' \
  "$example_dir/configure-vpc.sh"
grep -Fq 'TENANT_IP_PREFIX=${NICO_LOCAL_TENANT_IP_PREFIX:-10.123.0.0}' \
  "$example_dir/configure-vpc.sh"
grep -Fq 'wait_for_expected_hosts() {' "$example_dir/configure-vpc.sh"
grep -Fq 'waiting for all three NICo Expected Machines to bind to discovered hosts' \
  "$example_dir/configure-vpc.sh"
host_endpoint_addresses=$(awk '
  $1 == "ENDPOINT_ADDRESS:" {
    getline
    if ($1 == "value:") print $2
  }
' "$example_dir/vm.yaml")
[[ "$host_endpoint_addresses" == $'10.123.0.3/29\n10.123.0.4/29\n10.123.0.5/29' ]] || {
  printf 'tenant host endpoints must fit the first /29 allocated from the Site fabric block\n' >&2
  exit 1
}

for script in \
  guest-kubectl.sh \
  configure-vpc.sh \
  prepare.sh \
  host-platform.sh \
  enroll.sh \
  run.sh \
  test.sh \
  get-token.sh \
  verify.sh \
  verify-firmware.sh \
  verify-agents.sh \
  verify-vpc.sh \
  verify-power-control.sh \
  verify-control-plane-restart.sh \
  down.sh \
  host/first-boot.sh \
  host/interface-discovery.sh \
  host/restore-ready.sh \
  dpu/configure-container-pull-policy.sh \
  "$lab_dir/attach-nico.sh" \
  "$lab_dir/detach-nico.sh" \
  "$lab_dir/seed-credentials.sh" \
  "$lab_dir/configure-example.sh" \
  "$lab_dir/provision.sh" \
  "$lab_dir/build-pxe-artifacts.sh" \
  "$lab_dir/boot-artifacts/scout-loader-postinst.chroot" \
  "$lab_dir/boot-artifacts/scout-postinst.chroot" \
  "$lab_dir/boot-artifacts/scout-pre.sh" \
  "$lab_dir/publish-dpu-image.sh" \
  "$lab_dir/publish-site-root.sh" \
  "$lab_dir/provision-lab.sh" \
  "$lab_dir/first-boot.sh" \
  "$lab_dir/wait-rest-api.sh" \
  "$lab_dir/finalize.sh" \
  "$deps_dir/enable-addons.sh" \
  "$deps_dir/first-boot.sh" \
  "$deps_dir/provision.sh" \
  "$deps_dir/wait-registry.sh" \
  "$images_dir/build-arm64-nico.sh" \
  "$images_dir/build-x86-pxe.sh" \
  "$images_dir/build-dhcp-server.sh" \
  "$images_dir/build-dpu-agent.sh" \
  "$images_dir/provision.sh" \
  "$nico_dir/configure-runtime.sh" \
  "$nico_dir/configure-topology.sh" \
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

# Every example-owned shell entrypoint must remain syntactically valid, even
# when it is a manual recovery helper rather than part of the default run.
while IFS= read -r script; do
  bash -n "$script"
done < <(find "$example_dir" -type f -name '*.sh' -print | LC_ALL=C sort)

# A boot-time readiness probe can fail while MicroK8s is transitioning even
# though kubectl becomes usable immediately afterward. The Vault recovery path
# must continue to its own bounded status loop instead of leaving Vault sealed
# for the rest of the boot.
unseal_microk8s=$values_test_dir/unseal-microk8s
cat >"$unseal_microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
case "$*" in
  'status --wait-ready') exit 1 ;;
  'kubectl exec -n vault vault-0 -c vault -- vault status -tls-skip-verify -format=json')
    printf '%s\n' '{"initialized":true,"sealed":false}'
    ;;
  *)
    printf 'unexpected MicroK8s invocation: %s\n' "$*" >&2
    exit 2
    ;;
esac
SCRIPT
chmod +x "$unseal_microk8s"
VM_NICO_MICROK8S_COMMAND=$unseal_microk8s \
  sh "$nico_dir/unseal-vault.sh" >/dev/null

for script in \
  "$repo_root/library/bmc/bmc-mock/build.sh" \
  "$repo_root/library/bmc/bmc-mock/image-reference.sh" \
  "$repo_root/library/bmc/bmc-mock/test.sh" \
  "$repo_root/library/bmc/run-bmc-mock.sh"; do
  bash -n "$script"
done

for script in prepare.sh enroll.sh run.sh; do
  [[ -x "$example_dir/$script" ]] || {
    printf 'NICo-local entrypoint is not executable: %s\n' "$example_dir/$script" >&2
    exit 1
  }
done

# The reusable library owns the complete build and deployment pipeline.
grep -Fq 'vm_from = "library/ubuntu-26.04-amd64:latest"' "$deps_recipe"
grep -Fq 'vm_from = "library/ubuntu-26.04-arm64:latest"' "$deps_arm64_recipe"
grep -Fq 'vm_from = "library/nico-deps-amd64:latest"' "$images_recipe"
grep -Fq 'vm_from = "library/nico-deps-arm64:latest"' "$images_arm64_recipe"
grep -Fq 'vm_from = "library/nico-images-amd64:latest"' "$nico_recipe"
grep -Fq 'vm_from = "library/nico-images-arm64:latest"' "$nico_dpf_arm64_recipe"
grep -Fq 'vm_from = "library/nico-images-arm64:latest"' "$nico_arm64_recipe"
grep -Fq 'vm_from        = "library/nico-images-amd64:latest"' "$pxe_recipe"
grep -Fq "NICO_PROVISIONING_MODE='dpf'" "$nico_recipe"
grep -Fq "NICO_PROVISIONING_MODE='dpf'" "$nico_dpf_arm64_recipe"
grep -Fq "NICO_PROVISIONING_MODE='pxe'" "$pxe_recipe"
grep -Fq "NICO_PROVISIONING_MODE='pxe'" "$nico_arm64_recipe"
grep -Fq '"library/nico-${var.nico_control_plane_contract}-arm64:latest"' \
  "$lab_recipe"
grep -Fq '"library/nico-${var.nico_control_plane_contract}-amd64:latest"' \
  "$lab_recipe"
grep -Fq 'default = "pxe"' "$lab_recipe"
if rg_matches -n 'variable "use_dpf"|USE_DPF' "$images_recipe" "$lab_recipe"; then
  printf 'shared NICo payload and lab recipes must not select a provisioning mode\n' >&2
  exit 1
fi

grep -Fq 'snap install microk8s' "$deps_dir/first-boot.sh"
grep -Fq 'serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}' \
  "$deps_dir/first-boot.sh"
grep -Fq 'dns hostpath-storage helm3 community multus registry' \
  "$deps_dir/first-boot.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$deps_dir/first-boot.sh"
grep -Fq 'curl --connect-timeout 2 --max-time 5' \
  "$deps_dir/wait-registry.sh"
grep -Fq 'docker-buildx docker.io git golang-go' "$deps_dir/provision.sh"
grep -Fq 'helmfile_version=1.7.2' "$deps_dir/provision.sh"
grep -Fq 'sha256sum --check --strict' "$deps_dir/provision.sh"

grep -Fq 'variable "nico_version" {' "$images_recipe"
. "$repo_root/library/bmc/bmc-mock/source.env"
grep -Fq "default = \"$BMC_MOCK_UPSTREAM_COMMIT\"" "$images_recipe"
grep -Fq 'git -C "$source_dir" fetch --depth 1 --no-tags origin "$fetch_ref"' \
  "$images_dir/provision.sh"
grep -Fq '[[ "$source_kind" == commit && "$source_revision" != "$NICO_VERSION" ]]' \
  "$images_dir/provision.sh"
grep -Fq "printf '%s\\n' \"\$NICO_VERSION\" >/usr/share/nico/source-version" \
  "$images_dir/provision.sh"
grep -Fq 'make -C "$source_dir" images-core' "$images_dir/provision.sh"
grep -Fq 'for attempt in {1..3}; do' "$images_dir/provision.sh"
grep -Fq "'s|http://packages\\.fluentbit\\.io/|https://packages.fluentbit.io/|'" \
  "$images_dir/provision.sh"
grep -Fq 'CI_COMMIT_SHORT_SHA="nico-library-$attempt"' "$images_dir/provision.sh"
grep -Fq 'warning: NICo core image build attempt $attempt failed; retrying' \
  "$images_dir/provision.sh"
grep -Fq 'ERROR: failed to build NICo core images after 3 attempts' \
  "$images_dir/provision.sh"
grep -Fq 'NICO_ARCHES="$image_arch"' "$images_dir/provision.sh"
python3 - "$images_dir/provision.sh" <<'PY'
from pathlib import Path
import sys

script = Path(sys.argv[1]).read_text()
guarded_binfmt = '''if [[ "$image_arch" == amd64 ]]; then
  systemctl restart systemd-binfmt.service
  if [[ ! -r /proc/sys/fs/binfmt_misc/qemu-aarch64 ]] ||
     ! grep -Fqx enabled /proc/sys/fs/binfmt_misc/qemu-aarch64; then
'''
if guarded_binfmt not in script:
    raise SystemExit("ARM64-native NICo image builds still require qemu-aarch64 binfmt")
PY
grep -Fq 'make -C "$source_dir/rest-api" docker-build' "$images_dir/provision.sh"
grep -Fq 'DOCKER_ARCHES="$image_arch"' "$images_dir/provision.sh"
grep -Fq 'REST_IMAGES="$image"' "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-build-arm64 "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq 'source      = "../build-x86-pxe.sh"' "$images_recipe"
if grep -Fq 'build-x86-pxe.sh' "$images_arm64_recipe"; then
  printf 'ARM64 NICo payload image still includes the x86 PXE builder\n' >&2
  exit 1
fi
grep -Fq 'source      = "../../images/build-dpf-services.sh"' \
  "$images_arm64_recipe"
grep -Fq 'source      = "../../images/nico-dpu-agent-dpf-host-flint.patch"' \
  "$images_arm64_recipe"
grep -Fq '/usr/local/libexec/nico-build-x86-pxe "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq 'if [[ "$image_arch" == amd64 ]]; then' \
  "$images_dir/provision.sh"
grep -Fq 'test ! -e /usr/share/nico/boot-artifacts/x86_64' \
  "$images_dir/provision.sh"
grep -Fq 'build-boot-artifacts-x86-host-sa' \
  "$images_dir/build-x86-pxe.sh"
grep -Fq 'dev/docker/Dockerfile.pxe-build-container' \
  "$images_dir/build-x86-pxe.sh"
grep -Fq 'NICo x86 PXE artifacts require an amd64 build host' \
  "$images_dir/build-x86-pxe.sh"
if rg_matches -n 'dpkg --add-architecture amd64|libudev-dev:amd64|rustup target add x86_64' \
    "$images_dir/build-x86-pxe.sh"; then
  printf 'x86 PXE builder still contains the retired ARM cross-build shim\n' >&2
  exit 1
fi
grep -Fq 'output_root=/usr/share/nico/boot-artifacts/x86_64' \
  "$images_dir/build-x86-pxe.sh"
grep -Fq 'for artifact in ipxe.efi scout.efi scout.squashfs' \
  "$images_dir/build-x86-pxe.sh"
if rg_matches -n 'nico-bmc-mock|configurable-dpu-firmware|nico-flint|nico-hardware-shim|nico-local-pxe' \
    "$deps_dir" "$images_dir" "$nico_dir"; then
  printf 'NICo dependency, image, and control-plane layers contain lab-only code\n' >&2
  exit 1
fi
grep -Fq 'docker pull --platform "linux/$image_arch" quay.io/keycloak/keycloak:24.0' \
  "$images_dir/provision.sh"
grep -Fq 'docker buildx build --platform "$bmc_mock_platform" --push' \
  "$repo_root/library/bmc/bmc-mock/build.sh"
grep -Fq '/usr/share/nico/forge-scout' "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/source-revision' "$images_dir/provision.sh"
if grep -Fq 'helm-prereqs/setup.sh' "$images_dir/provision.sh"; then
  printf 'library/nico-images must build and retain images without deploying NICo\n' >&2
  exit 1
fi

grep -Fq 'bash /tmp/vm-nico-install-prerequisites \' "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$nico_dir/provision.sh"
grep -Fq '/tmp/nico-metallb-rendered.yaml' \
  "$nico_dir/provision.sh"
grep -Fq -- '--core-values "$core_values"' \
  "$nico_dir/install-prerequisites.sh"
grep -Fq 'systemctl enable vm-nico-vault-unseal.service' "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-configure-topology' \
  "$nico_dir/provision.sh"
if rg_matches -n 'git clone|images-core|REST_IMAGES=|docker buildx build' \
    "$nico_dir/provision.sh"; then
  printf 'library/nico must deploy the retained payload without rebuilding it\n' >&2
  exit 1
fi

# Routable example topology belongs in the stack environment (or the explicit
# build seed), never in reusable image behavior.
if rg_matches -n --pcre2 \
    '(?<![0-9])(?:10\.|192\.168\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)(?:[0-9]{1,3}\.){1,2}[0-9]{1,3}(?![0-9])' \
    "$example_dir/bmc/Image.pkr.hcl" \
    "$example_dir/bmc/first-boot.sh" \
    "$example_dir/dpu/Image.pkr.hcl" \
    "$example_dir/host/Image.pkr.hcl" \
    "$example_dir/host/first-boot.sh" \
    "$nico_dir/prepare-core-values.py" \
    "$nico_dir/configure-topology.sh" \
    "$nico_dir/metallb-config.yaml" \
    "$lab_dir/attach-nico.sh" \
    "$lab_dir/detach-nico.sh" \
    "$lab_dir/build-pxe-artifacts.sh" \
    "$lab_dir/publish-dpu-image.sh" \
    "$lab_dir/boot-artifacts/disk-imaging.sh" \
    "$lab_dir/k8s/dhcp-relay.yaml"; then
  printf 'NICo image behavior contains a baked private topology address\n' >&2
  exit 1
fi

# The fourth NICo derivation owns the static control-plane lab fixtures, but
# cannot own the site DPU payload, upstream source build, or deployment.
grep -Fq 'test -s /usr/share/nico/forge-scout' \
  "$lab_dir/provision.sh"
grep -Fq 'cp -a "$source_dir/pxe" /usr/share/nico-local/source/pxe' \
  "$lab_dir/provision.sh"
grep -Fq 'if [[ "$include_x86_pxe" == true ]]; then' \
  "$lab_dir/provision.sh"
grep -Fq 'test ! -e /usr/share/nico/boot-artifacts/x86_64' \
  "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/build.sh' "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/image-reference.sh localhost:32000/nico' \
  "$lab_dir/provision.sh"
grep -Fq 'source      = "../../bmc/bmc-mock/image-reference.sh"' "$lab_recipe"
grep -Fq 'source      = "../../bmc/bmc-mock/configurable-dpu-firmware.patch"' \
  "$lab_recipe"
grep -Fq 'source      = "../../bmc/bmc-mock/persistent-libvirt-boot-order.patch"' \
  "$lab_recipe"
grep -Fq 'source      = "first-boot.sh"' "$lab_recipe"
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
grep -Fq 'artifact_image=${NICO_LOCAL_PXE_STATIC_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static}' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'artifact_base_image=${NICO_LOCAL_PXE_STATIC_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static}' \
  "$lab_dir/publish-dpu-image.sh"
grep -Fq 'artifact_image=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}' \
  "$lab_dir/publish-dpu-image.sh"
grep -Fq 'PXE_ARTIFACT_IMAGE=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts}' \
  "$lab_dir/attach-nico.sh"
grep -Fq 'host_arch=${NICO_LOCAL_HOST_ARCH:?}' \
  "$lab_dir/k8s/pxe-patch.json"
jq -e '
  .spec.template.spec as $pod |
  ($pod.initContainers[] | select(.name == "nico-local-pxe-artifacts")) as $init |
  ($pod.containers[] | select(.name == "nico-local-tftp")) as $tftp |
  ($tftp.command == ["/usr/local/bin/nico-local-tftpd", "-root", "/tftp"]) and
  any($init.volumeMounts[]; .name == "nico-local-tftp-root" and .mountPath == "/tftp") and
  any($init.env[]; .name == "NICO_LOCAL_HOST_ARCH") and
  any($tftp.volumeMounts[]; .name == "nico-local-tftp-root" and .mountPath == "/tftp" and .readOnly == true) and
  any($tftp.volumeMounts[]; .name == "nico-local-tftp-no-service-account" and .mountPath == "/var/run/secrets/kubernetes.io/serviceaccount" and .readOnly == true) and
  any($pod.volumes[]; .name == "nico-local-tftp-root" and has("emptyDir")) and
  any($pod.volumes[]; .name == "nico-local-tftp-no-service-account" and has("emptyDir"))
' "$lab_dir/k8s/pxe-patch.json" >/dev/null
if grep -Fq '"-root",' "$lab_dir/k8s/pxe-patch.json" &&
    grep -Fq '"/"' "$lab_dir/k8s/pxe-patch.json"; then
  printf 'NICo-local TFTP still exposes its container filesystem.\n' >&2
  exit 1
fi
grep -Fq '"name": "nico-local-pxe-http-80"' \
  "$lab_dir/k8s/pxe-patch.json"
grep -Fq '"name": "PXE_BIND_PORT"' \
  "$lab_dir/k8s/pxe-patch.json"
grep -Fq -- '--arg pxe_image "$pxe_image"' \
  "$lab_dir/attach-nico.sh"
if grep -Fq 'builder_base_image=${NICO_LOCAL_PXE_BUILDER_BASE_IMAGE:-localhost:32000/nico/nvmetal-carbide' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE tooling must not pull NICo Core as its builder image\n' >&2
  exit 1
fi
if rg_matches -n 'git clone|images-core|REST_IMAGES=|helm-prereqs/setup.sh|build-arm64-nico' \
    "$lab_dir"; then
  printf 'library/nico/lab must not build or deploy upstream NICo\n' >&2
  exit 1
fi
grep -Fq 'NICO_CONFIGURE_RUNTIME=false' \
  "$lab_recipe"
grep -Fq 'NICO_LOCAL_HOST_ARCH=${var.nico_control_plane_arch}' \
  "$lab_recipe"
if grep -Fq 'nico_dpu_image' "$lab_recipe"; then
  printf 'NICo-local control-plane image still accepts a site DPU payload\n' >&2
  exit 1
fi
grep -Fqx '/usr/local/libexec/nico-local-build-pxe-artifacts' \
  "$lab_dir/finalize.sh"
grep -Fq '/usr/local/libexec/nico-local-publish-dpu-image' \
  "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$lab_dir/finalize.sh"
grep -Fq '/usr/local/libexec/vm-nico-prepare-certificate-refresh' \
  "$lab_dir/finalize.sh"
grep -Fq '"$assets/attach-nico.sh"' "$lab_dir/provision-lab.sh"
grep -Fq '"$assets/publish-site-root.sh"' "$lab_dir/provision-lab.sh"
grep -Fq '"$assets/seed-credentials.sh"' "$lab_dir/provision-lab.sh"
grep -Fq '/tmp/nico-local-first-boot' "$lab_dir/provision.sh"
if grep -Eq 'expected-machine|wait-rest-api|rollout restart' \
    "$lab_dir/provision-lab.sh"; then
  printf 'guest enrollment must not register Expected Machines or own REST readiness\n' >&2
  exit 1
fi
grep -Fq '/tmp/nico-local-external-services.yaml' "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-local-check-published-services' \
  "$lab_dir/finalize.sh"
grep -Fq 'nodePort: 30443' "$lab_dir/k8s/external-services.yaml"
grep -Fq 'nodePort: 30082' "$lab_dir/k8s/external-services.yaml"
grep -Fq 'check_node_ports nico-system 30443' \
  "$lab_dir/check-published-services.sh"
grep -Fq 'check_node_ports nico-rest 30388 30082' \
  "$lab_dir/check-published-services.sh"
grep -Fq 'check_node_ports temporal 30233' \
  "$lab_dir/check-published-services.sh"
if grep -Eq 'nico-rest-api-nodeport|temporal-web' \
    "$lab_dir/check-published-services.sh"; then
  printf 'published service readiness is coupled to upstream service names\n' >&2
  exit 1
fi

published_service_test_dir=$(mktemp -d)
cleanup_published_service_test() {
  rm -rf -- "$published_service_test_dir"
}
trap cleanup_published_service_test EXIT
cat >"$published_service_test_dir/kubectl" <<'EOF'
#!/bin/sh
set -eu
test "$1" = --kubeconfig
shift 2
if [ "$1" = rollout ]; then
  test "$2" = status
  test "$3" = deployment/keycloak
  exit 0
fi
test "$1" = get
test "$2" = services
test "$3" = -n
case "$4" in
  nico-system) printf '30443\n' ;;
  nico-rest) printf '30388\n30082\n' ;;
  temporal) printf '30233\n' ;;
  *) exit 2 ;;
esac
EOF
cat >"$published_service_test_dir/curl" <<'EOF'
#!/bin/sh
set -eu
for argument in "$@"; do
  url=$argument
done
case "$url" in
  https://127.0.0.1:30443/admin/) printf 401 ;;
  http://127.0.0.1:30388/*) printf 401 ;;
  http://127.0.0.1:30082/*) printf 200 ;;
  http://127.0.0.1:30233/) printf 200 ;;
  *) exit 2 ;;
esac
EOF
chmod +x "$published_service_test_dir/kubectl" \
  "$published_service_test_dir/curl"
published_service_output=$(
  KUBECTL_BIN="$published_service_test_dir/kubectl" \
  KUBECONFIG="$published_service_test_dir/kubeconfig" \
  CURL_BIN="$published_service_test_dir/curl" \
    "$lab_dir/check-published-services.sh"
)
[[ "$published_service_output" == 'NICo-local published services are ready' ]]
cleanup_published_service_test
trap - EXIT

readiness_test_dir=$(mktemp -d)
cleanup_readiness_test() {
  rm -rf -- "$readiness_test_dir"
}
trap cleanup_readiness_test EXIT
cat >"$readiness_test_dir/curl" <<'EOF'
#!/bin/sh
set -eu

args=$*
case "$args" in
  *nico-local-test-token*)
    echo "NICo REST token was exposed in curl arguments" >&2
    exit 97
    ;;
esac
config=$(cat)
case "$config" in
  *'Authorization: Bearer nico-local-test-token'*) ;;
  *) echo "curl did not receive the bearer token through stdin" >&2; exit 98 ;;
esac

response=
while [ "$#" -gt 0 ]; do
  if [ "$1" = --output ]; then
    response=$2
    break
  fi
  shift
done
[ -n "$response" ] || exit 99

count=0
[ ! -f "$CURL_COUNT_FILE" ] || count=$(cat "$CURL_COUNT_FILE")
count=$(( count + 1 ))
printf '%s\n' "$count" >"$CURL_COUNT_FILE"
case "$count" in
  1) exit 7 ;;
  2) printf '{"message":"temporarily unavailable"}\n' >"$response"; printf 503 ;;
  *) printf '[]\n' >"$response"; printf 200 ;;
esac
EOF
chmod +x "$readiness_test_dir/curl"
readiness_output=$(
  printf %s nico-local-test-token |
    CURL_BIN="$readiness_test_dir/curl" \
    CURL_COUNT_FILE="$readiness_test_dir/count" \
    NICO_REST_TOKEN_FILE=- \
    NICO_REST_URL=http://nico-rest.test/v2/org/ncx/nico \
    NICO_REST_READY_TIMEOUT=10 \
    NICO_REST_READY_INTERVAL=0 \
      "$lab_dir/wait-rest-api.sh"
)
[[ "$readiness_output" == 'NICo REST service is ready' ]]
[[ "$(cat "$readiness_test_dir/count")" == 5 ]]
rm -f "$readiness_test_dir/count"
cat >"$readiness_test_dir/curl" <<'EOF'
#!/bin/sh
set -eu
cat >/dev/null
response=
while [ "$#" -gt 0 ]; do
  if [ "$1" = --output ]; then
    response=$2
    break
  fi
  shift
done
printf '{"message":"unauthorized"}\n' >"$response"
printf 401
EOF
chmod +x "$readiness_test_dir/curl"
if permanent_output=$(
  printf %s nico-local-test-token |
    CURL_BIN="$readiness_test_dir/curl" \
    NICO_REST_TOKEN_FILE=- \
    NICO_REST_URL=http://nico-rest.test/v2/org/ncx/nico \
    NICO_REST_READY_TIMEOUT=10 \
    NICO_REST_READY_INTERVAL=0 \
      "$lab_dir/wait-rest-api.sh" 2>&1
); then
  echo "NICo REST readiness accepted a permanent HTTP error" >&2
  exit 1
fi
[[ "$permanent_output" == $'NICo REST readiness probe returned HTTP 401\n{"message":"unauthorized"}' ]]
cleanup_readiness_test
trap - EXIT

for assignment in \
  'NICO_ADMIN_MAC:' \
  'NICO_FABRIC_MAC:' \
  'NICO_ADMIN_ADDRESS:' \
  'NICO_NETWORK_MTU:' \
  'NICO_CONFIGURE_TOPOLOGY:' \
  'NICO_SITE_ADMIN_PREFIX:' \
  'NICO_SITE_PXE_VIP:' \
  'NICO_LOCAL_PXE_BMC_BOOT_URL:'; do
  grep -Fq "$assignment" "$example_dir/vm.yaml"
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
grep -Fq '"$configure_topology"' "$nico_dir/first-boot.sh"
grep -Fq 'serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}' \
  "$nico_dir/first-boot.sh"
for image_file in "$nico_recipe" "$lab_recipe"; do
  grep -Fq "ip -d link show dev nico-vm-admin | grep -q ' bridge '" \
    "$image_file"
  grep -Fq "ip -d link show dev nico-vm-fabric | grep -q ' bridge '" \
    "$image_file"
done

for image_file in \
  "$deps_recipe" "$deps_arm64_recipe" \
  "$images_recipe" "$images_arm64_recipe" \
  "$nico_recipe" "$pxe_recipe" "$nico_arm64_recipe" "$lab_recipe"; do
  grep -Fq 'disk_discard         = "unmap"' "$image_file"
  grep -Fq 'disk_detect_zeroes   = "unmap"' "$image_file"
done
for image_file in "$deps_recipe" "$images_recipe" "$nico_recipe" "$lab_recipe"; do
  grep -Fq 'cpu_model            = "host"' "$image_file"
done
for image_file in "$deps_arm64_recipe" "$images_arm64_recipe" "$nico_arm64_recipe"; do
  grep -Fq 'cpu_model            = var.vm_cpu_model' "$image_file"
  grep -Fq 'qemu_binary          = "qemu-system-aarch64"' "$image_file"
done

grep -Fq 'image: nico-local/control-plane:latest' "$example_dir/vm.yaml"
grep -Fq 'image: library/nico-pxe-amd64:latest' \
  "$example_dir/nico-bootstrap.vm.yaml"
grep -Fq 'image: nico-local/dpu' "$example_dir/vm.yaml"
grep -Fq 'image: nico-local/bmc' "$example_dir/vm.yaml"
test "$(grep -Fc 'image: nico-local/host' "$example_dir/vm.yaml")" -eq 3
test "$(grep -Fc 'nic_model: virtio-net-pci' "$example_dir/vm.yaml")" -eq 6
test "$(grep -Fc 'depends_on: [nico-local-nico]' "$example_dir/vm.yaml")" -eq 6
test ! -e "$example_dir/control-plane.vm.yaml"
for publication in \
  'host_port: 18443' \
  'guest_port: 30443' \
  'host_port: 18388' \
  'guest_port: 30388' \
  'host_port: 18082' \
  'guest_port: 30082' \
  'host_port: 18088' \
  'guest_port: 30233'; do
  grep -Fq "$publication" "$example_dir/vm.yaml"
done
if grep -Fq 'romfile=' "$example_dir/vm.yaml"; then
  printf 'NICo-local overrides the native OVMF virtio network boot ROM\n' >&2
  exit 1
fi
grep -Fq 'library/ubuntu-26.04-amd64:latest' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'library/ubuntu-26.04-arm64:latest' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'vm_arch       = var.nico_host_arch' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'memory               = 8192' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'vm_memory_mib = "8192"' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'file:/tmp/vm-nico-local-dpu-serial.log' \
  "$example_dir/dpu/Image.pkr.hcl"
if grep -Fq 'file:output/dpu/serial.log' \
    "$example_dir/dpu/Image.pkr.hcl"; then
  printf 'NICo-local DPU serial log must not become a Packer artifact\n' >&2
  exit 1
fi
if rg -n 'efibootmgr|BootNext|vm-nico-stage-host-pxe|pxe-boot-staged' \
    "$example_dir/host"; then
  printf 'NICo-local host image must leave one-shot network boot to its Redfish BMC\n' >&2
  exit 1
fi
grep -Fq 'set-name: host0' "$example_dir/host/first-boot.sh"
grep -Fq 'addresses: [$ENDPOINT_ADDRESS]' "$example_dir/host/first-boot.sh"
grep -Fq 'admin_pci_slot=01:00.0' "$example_dir/host/first-boot.sh"
grep -Fq 'host_pci_slot=02:00.0' "$example_dir/host/first-boot.sh"
grep -Fq 'admin_pci_slot=00:03.0' "$example_dir/host/first-boot.sh"
grep -Fq 'host_pci_slot=00:04.0' "$example_dir/host/first-boot.sh"
if rg -n -g '!**/tests/**' 'nico-host-discovery' "$example_dir"; then
  printf 'NICo-local still depends on the retired external host adapter\n' >&2
  exit 1
fi
grep -Fq 'expected 13' "$example_dir/verify.sh"
grep -Fq '.network.name == $network and .network.namespace_pid > 0' \
  "$example_dir/verify.sh"
grep -Fq -- '--arg fabric "$NICO_LOCAL_API_FABRIC_ADDRESS"' \
  "$lab_dir/attach-nico.sh"
grep -Fq -- '--ignore-not-found --grace-period=0 --force --wait=true' \
  "$lab_dir/attach-nico.sh"
if rg_matches -n 'rollout restart' \
    "$lab_dir/attach-nico.sh" "$example_dir/prepare.sh"; then
  printf 'NICo-local startup still performs a rolling restart\n' >&2
  exit 1
fi
grep -Fq 'sudo cat /usr/share/nico/forge-scout' "$example_dir/prepare.sh"
grep -Fq 'sudo -n test -x /opt/forge/forge-scout' \
  "$example_dir/verify-agents.sh"
grep -Fq 'inet 192.168.50.' "$example_dir/verify-agents.sh"
if grep -Fq 'inet 192.168.49.' "$example_dir/verify-agents.sh"; then
  printf 'installed DPU readiness must check the relay-selected BMC subnet\n' >&2
  exit 1
fi
grep -Fq 'sudo -n test -x /opt/forge/forge-scout' \
  "$example_dir/refresh-dpu-shim.sh"
grep -Fq 'sudo /usr/share/nico-local/provision-lab.sh' "$example_dir/enroll.sh"
grep -Fq 'library/nico-deps' "$example_dir/prepare.sh"
grep -Fq 'library/nico-images' "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_version="$nico_version" \' "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_bmc_arch="$NICO_LOCAL_HOST_ARCH" \' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_control_plane_arch="$NICO_LOCAL_HOST_ARCH" \' \
  "$example_dir/prepare.sh"
grep -Fq 'default_nico_version=$BMC_MOCK_UPSTREAM_COMMIT' "$example_dir/prepare.sh"
grep -Fq 'library/nico' "$example_dir/prepare.sh"
grep -Fq '"$VM_BIN" setup' "$example_dir/prepare.sh"
if grep -Fq 'vm daemon did not become ready after setup' "$example_dir/prepare.sh"; then
  printf 'NICo-local must rely on the vm setup daemon-readiness contract\n' >&2
  exit 1
fi
grep -Fq '"$repo_root/library/bmc/build-inputs.sh"' "$example_dir/prepare.sh"
grep -Fq '"$repo_root/library/dpu/build-inputs.sh"' "$example_dir/prepare.sh"
grep -Fq 'image export --flatten \' "$example_dir/enroll.sh"
grep -Fq 'nico-local/dpu-os --output - |' "$example_dir/enroll.sh"
grep -Fq 'sudo /usr/local/libexec/nico-local-publish-dpu-image -' \
  "$example_dir/enroll.sh"
grep -Fq -- '-t nico-local/control-plane:latest "$repo_root/library/nico/lab"' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_control_plane_contract=pxe \' \
  "$example_dir/prepare.sh"
grep -Fq -- '-t "library/nico-pxe-${NICO_LOCAL_IMAGE_ARCH}:latest" \' \
  "$example_dir/prepare.sh"
if rg_matches -n 'dpu_export|PKR_VAR_nico_dpu_image' \
    "$example_dir/prepare.sh" "$example_dir/enroll.sh"; then
  printf 'NICo-local still stages the DPU payload through a host temporary file\n' >&2
  exit 1
fi
grep -Fq '"$example_dir/prepare.sh" "$@"' "$example_dir/run.sh"
grep -Fq '"$example_dir/enroll.sh"' "$example_dir/run.sh"
grep -Fq 'stack up -f "$example_dir/vm.yaml"' "$example_dir/prepare.sh"
grep -Fq 'NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico' \
  "$example_dir/prepare.sh"
test "$(grep -Fc '"$repo_root/library/nico/lab/configure-example.sh"' \
  "$example_dir/prepare.sh")" -eq 1
grep -Fq 'api POST /expected-machine' "$lab_dir/configure-example.sh"
stack_up_line=$(grep -Fn 'stack up -f "$example_dir/vm.yaml"' \
  "$example_dir/prepare.sh" | cut -d: -f1)
expected_machine_line=$(grep -Fn '"$repo_root/library/nico/lab/configure-example.sh"' \
  "$example_dir/prepare.sh" | cut -d: -f1)
test "$stack_up_line" -lt "$expected_machine_line"

if rg -n 'bmc-mock:nico-local(["[:space:]]|$)' \
    "$example_dir" "$lab_dir"; then
  printf 'NICo-local uses an unversioned bmc-mock image tag\n' >&2
  exit 1
fi
expected_bmc_image=$(
  "$repo_root/library/bmc/bmc-mock/image-reference.sh" \
    192.168.50.1:32000/nico
)
test "$(grep -Fc "value: $expected_bmc_image" "$example_dir/vm.yaml")" -eq 6
if rg -n '"vm\.boot_once"[[:space:]]*=[[:space:]]*"network"' \
    "$example_dir/dpu-target/Image.pkr.hcl"; then
  printf 'NICo-local DPU targets must wait for the BMC network-boot override\n' >&2
  exit 1
fi
grep -Fq 'NICO_DPU_AGENT_IMAGE:' "$example_dir/vm.yaml"
grep -Fq ': "$${NICO_DPU_AGENT_IMAGE:?NICO_DPU_AGENT_IMAGE is required in agent mode}"' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq '/api/v0/cloud-init/user-data' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'f /dev/mst/mt41692_pciconf0 0600 root root -' \
  "$repo_root/library/dpu/vm-nico-agent-filesystem.conf"
grep -Fq 'sudo /snap/bin/microk8s kubectl' "$example_dir/guest-kubectl.sh"
grep -Fq '/usr/local/libexec/nico-local-oci-append \' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin/nico-local-tftpd"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/x86_64/$artifact"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'if [ "$NICO_LOCAL_HOST_ARCH" = x86_64 ]; then' \
  "$example_dir/verify.sh"
grep -Fq 'test ! -e /forge-boot-artifacts/blobs/internal/x86_64' \
  "$example_dir/verify.sh"
grep -Fq -- '--architecture "$image_arch"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--tools-tree=' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'kmod' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'openssl' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'systemd-ukify' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--profile scout-oss-aarch64' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--profile scout-loader-aarch64' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$work_dir/scout-output/loader.efi"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$work_dir/scout-output/scout.squashfs"' \
  "$lab_dir/build-pxe-artifacts.sh"
if grep -Fq '"$work_dir/qcow-output/qcow-imager.efi" \' \
    "$lab_dir/build-pxe-artifacts.sh" &&
   grep -A1 -F '"$work_dir/qcow-output/qcow-imager.efi" \' \
     "$lab_dir/build-pxe-artifacts.sh" |
     grep -Fq '"$context_dir/aarch64/scout.efi"'; then
  printf 'NICo-local ARM Scout must not alias the qcow imager\n' >&2
  exit 1
fi
grep -Fq 'for artifact in ipxe.efi qcow-imager.efi scout.efi scout.squashfs' \
  "$lab_dir/k8s/pxe-patch.json"
grep -Fq 'PXE_TFTP_ARM_BOOT_FILE = b"aarch64/ipxe.efi"' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'PXE_TFTP_DPU_BOOT_FILE = b"aarch64/qcow-imager.efi"' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'aarch64/ipxe.efi}' "$lab_dir/attach-nico.sh"
grep -Fq 'value: http://192.168.50.201:8080/public/blobs/internal/aarch64/qcow-imager.efi' \
  "$example_dir/vm.yaml"
if grep -Fq '"$context_dir/nico-local-tftpd"' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local TFTP binary is not installed at its pod command path\n' >&2
  exit 1
fi
grep -Fq 'convert_attempts=3' "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'for attempt in $(seq 1 "$convert_attempts")' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'Image conversion failed after $convert_attempts attempts' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq ': "${NICO_LOCAL_PXE_DPU_ORIGIN:?NICO_LOCAL_PXE_DPU_ORIGIN is required}"' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'metadata_path=public/blobs/internal/dpu-image' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'image_path=$metadata_path/layers/$image_digest/disk.qcow2' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq '"$layer_dir/dpu-image/layer-sha256" "$dpu_dir/layer-sha256"' \
  "$lab_dir/publish-dpu-image.sh"
grep -Fq -- '--package=cloud-init' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq -- '--package=parted' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'environment_wait_seconds=120' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'if [ -f "$environment_file" ]; then' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'After=network-online.target cloud-final.service' \
  "$lab_dir/boot-artifacts/nico-local-disk-imaging.service"
grep -Fq 'ExecStart=/opt/forge/disk_imaging.sh' \
  "$lab_dir/boot-artifacts/nico-local-disk-imaging.service"
grep -Fq 'cloud-final.service.wants/nico-local-disk-imaging.service' \
  "$lab_dir/build-pxe-artifacts.sh"
if grep -Fq 'multi-user.target.wants/nico-local-disk-imaging.service' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE disk imaging creates a cloud-final ordering cycle\n' >&2
  exit 1
fi
if grep -Fq 'docker buildx build --platform linux/amd64 --push' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE artifacts must reuse registry layers without pulling NICo Core\n' >&2
  exit 1
fi
if rg_matches -n 'nico-local-pxe-Dockerfile|boot-artifacts/Dockerfile' \
    "$lab_recipe" "$lab_dir/provision.sh"; then
  printf 'NICo-local lab image still references the retired PXE Dockerfile\n' >&2
  exit 1
fi
grep -Fq 'if output=\$("\$cli" "\$@" 2>&1); then' \
  "$lab_dir/seed-credentials.sh"
grep -Fq 'REGISTRY_LISTEN = (os.environ["NICO_LOCAL_REGISTRY_LISTEN_IP"], 32000)' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'REGISTRY_UPSTREAM = (os.environ["NICO_LOCAL_REGISTRY_UPSTREAM_IP"], 32000)' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'ADMIN_PXE_SERVER = ipaddress.IPv4Address(os.environ["NICO_LOCAL_PXE_ADMIN_TFTP_IP"]).packed' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'BMC_PXE_SERVER = ipaddress.IPv4Address(os.environ["NICO_LOCAL_PXE_BMC_TFTP_IP"]).packed' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq 'PXE_HTTP_BOOT_URL = os.environ["NICO_LOCAL_PXE_BMC_BOOT_URL"].encode()' \
  "$lab_dir/k8s/dhcp-relay.yaml"
grep -Fq -- '--arg bmc_tftp "$NICO_LOCAL_PXE_BMC_TFTP_ADDRESS"' \
  "$lab_dir/attach-nico.sh"
grep -Fq 'check_attachment nico-pxe bmcadmin 192.168.50.231' \
  "$example_dir/verify.sh"
grep -Fq 'add: [NET_BIND_SERVICE, NET_RAW]' \
  "$lab_dir/k8s/dhcp-relay.yaml"
admin_clients=$(sed -n '/ADMIN_CLIENT_MACS = {/,/^    }/p' \
  "$lab_dir/k8s/dhcp-relay.yaml")
blank_dpu_clients=$(sed -n '/BLANK_DPU_CLIENT_MACS = {/,/^    }/p' \
  "$lab_dir/k8s/dhcp-relay.yaml")
for number in 01 02 03; do
  printf '%s\n' "$admin_clients" | grep -Fq "020000${number}0002"
  if printf '%s\n' "$admin_clients" | grep -Fq "020000${number}0003"; then
    printf 'DPU %s PXE MAC is incorrectly classified on the admin segment\n' \
      "$number" >&2
    exit 1
  fi
  printf '%s\n' "$blank_dpu_clients" | grep -Fq "020000${number}0003"
done
python3 - "$lab_dir/k8s/dhcp-relay.yaml" <<'PY'
import ast
import os
import pathlib
import sys

manifest = pathlib.Path(sys.argv[1]).read_text()
embedded = manifest.split("  relay.py: |\n", 1)[1].split("\n---\n", 1)[0]
source = "\n".join(line[4:] if line.startswith("    ") else line for line in embedded.splitlines())
tree = ast.parse(source)
wanted_assignments = {
    "ADMIN_CLIENT_MACS",
    "BLANK_DPU_CLIENT_MACS",
    "PXE_TFTP_X86_BOOT_FILE",
    "PXE_TFTP_ARM_BOOT_FILE",
    "PXE_TFTP_DPU_BOOT_FILE",
    "UEFI_HTTP_CLIENT_CLASS",
    "UEFI_HTTP_ARCHITECTURE",
    "HOST_ARCH",
}
wanted_functions = {
    "host_http_identity",
    "option_end",
    "option_bounds",
    "option_value",
    "replace_option",
    "remove_option",
    "append_option",
    "synthesize_uefi_http_identity",
    "add_missing_bootstrap",
}
nodes = []
for node in tree.body:
    if isinstance(node, (ast.Import, ast.ImportFrom)):
        nodes.append(node)
    elif isinstance(node, ast.Assign) and any(
        isinstance(target, ast.Name) and target.id in wanted_assignments
        for target in node.targets
    ):
        nodes.append(node)
    elif isinstance(node, ast.FunctionDef) and node.name in wanted_functions:
        nodes.append(node)
namespace = {}
os.environ["NICO_LOCAL_HOST_ARCH"] = "x86_64"
exec(compile(ast.Module(body=nodes, type_ignores=[]), str(sys.argv[1]), "exec"), namespace)
namespace.update({
    "ADMIN_PXE_SERVER": bytes((192, 168, 49, 231)),
    "ADMIN_PXE_TFTP_SERVER_NAME": b"192.168.49.231",
    "BMC_PXE_SERVER": bytes((192, 168, 50, 231)),
    "BMC_PXE_TFTP_SERVER_NAME": b"192.168.50.231",
    "PXE_HTTP_BOOT_URL": b"http://192.168.50.201:8080/public/scout.efi",
})

host_http_identity = namespace["host_http_identity"]
client_class, client_architecture = host_http_identity("x86_64")
assert client_class == b"HTTPClient:Arch:00016:UNDI:003000"
assert client_architecture == b"\x00\x10"
client_class, client_architecture = host_http_identity("aarch64")
assert client_class == b"HTTPClient:Arch:00019:UNDI:003000"
assert client_architecture == b"\x00\x13"
try:
    host_http_identity("riscv64")
except ValueError:
    pass
else:
    raise AssertionError("unsupported host architecture was accepted")

def discover(parameter_request_list, *, hostname=None, vendor_class=None):
    message = bytearray(240)
    message[236:240] = b"\x63\x82\x53\x63"
    options = bytearray((53, 1, 1, 55, len(parameter_request_list)))
    options.extend(parameter_request_list)
    if hostname is not None:
        options.extend((12, len(hostname)))
        options.extend(hostname)
    if vendor_class is not None:
        options.extend((60, len(vendor_class)))
        options.extend(vendor_class)
    options.append(255)
    return message + options

synthesize = namespace["synthesize_uefi_http_identity"]
option_value = namespace["option_value"]
host_mac = bytes.fromhex("020000010002")
firmware = discover(bytes((1, 3, 6, 15, 17, 80)))
result, changed = synthesize(firmware, host_mac)
assert changed
assert option_value(result, 60) == b"HTTPClient:Arch:00016:UNDI:003000"
assert option_value(result, 93) == b"\x00\x10"

unchanged, changed = synthesize(result, host_mac)
assert not changed and unchanged == result
unchanged, changed = synthesize(firmware, bytes.fromhex("020000010003"))
assert not changed and unchanged == firmware
installed_os = discover(bytes((1, 3, 6, 15, 26, 119)), hostname=b"nico-local-host")
unchanged, changed = synthesize(installed_os, host_mac)
assert not changed and unchanged == installed_os
identified = discover(bytes((1, 3, 6, 15, 17, 80)), vendor_class=b"PXEClient")
unchanged, changed = synthesize(identified, host_mac)
assert not changed and unchanged == identified

def reply():
    message = bytearray(240)
    message[236:240] = b"\x63\x82\x53\x63"
    message.extend((53, 1, 2, 255))
    return message

add_bootstrap = namespace["add_missing_bootstrap"]
host_reply, boot_file = add_bootstrap(reply(), host_mac, b"PXEClient:Arch:00007")
assert boot_file == b"x86_64/ipxe.efi"
assert bytes(host_reply[20:24]) == bytes((192, 168, 49, 231))
assert option_value(host_reply, 66) == b"192.168.49.231"
assert option_value(host_reply, 67) == b"x86_64/ipxe.efi"

arm_host_reply, boot_file = add_bootstrap(
    reply(), host_mac, b"PXEClient:Arch:00011", b"\x00\x0b"
)
assert boot_file == b"aarch64/ipxe.efi"
assert bytes(arm_host_reply[20:24]) == bytes((192, 168, 49, 231))
assert option_value(arm_host_reply, 67) == b"aarch64/ipxe.efi"

unchanged = reply()
actual, boot_file = add_bootstrap(unchanged, host_mac, b"HTTPClient")
assert actual == unchanged and boot_file is None

dpu_reply, boot_file = add_bootstrap(
    reply(), bytes.fromhex("020000010003"), b"PXEClient:Arch:00011"
)
assert boot_file == b"aarch64/qcow-imager.efi"
assert bytes(dpu_reply[20:24]) == bytes((192, 168, 50, 231))
assert option_value(dpu_reply, 66) == b"192.168.50.231"
assert option_value(dpu_reply, 67) == b"aarch64/qcow-imager.efi"
PY
grep -Fq 'verify-power-control.sh" 1 dpu' "$example_dir/test.sh"
grep -Fq 'verify-firmware.sh"' "$example_dir/test.sh"
grep -Fq 'configure-vpc.sh"' "$example_dir/test.sh"
grep -Fq '"$example_dir"/tests/*/test.sh' "$example_dir/test.sh"
grep -Fq 'bash "$focused_test"' "$example_dir/test.sh"
test "$(grep -Fc 'verify-vpc.sh"' "$example_dir/test.sh")" -eq 3
for retired_helper in pxe-boot-dpus.sh refresh-bmcs.sh; do
  if [ -e "$example_dir/$retired_helper" ]; then
    printf 'NICo-local retains obsolete partial-stack helper %s\n' \
      "$retired_helper" >&2
    exit 1
  fi
done
grep -Fq 'Usable KVM is required for the default source-building workflow.' \
  "$example_dir/README.md"
grep -Fq 'the runtime uses KVM when available' "$example_dir/README.md"
grep -Fq 'shell "$control_plane" -- \' "$example_dir/configure-vpc.sh"
grep -Fq 'service nico-rest-api' "$example_dir/configure-vpc.sh"
if grep -Fq '127.0.0.1:30388' "$example_dir/configure-vpc.sh"; then
  printf 'NICo VPC configuration still expects an unpublished host port\n' >&2
  exit 1
fi
for inventory in BMC_Firmware DPU_UEFI DPU_BSP Bluefield_FW_ERoT DPU_NIC; do
  grep -Fq "$inventory" "$example_dir/verify-firmware.sh"
done
grep -Fq '/usr/share/nico-local/detach-nico.sh' "$example_dir/down.sh"
grep -Fq '"mountPath":"/forge-boot-artifacts","$patch":"delete"' \
  "$lab_dir/detach-nico.sh"
grep -Fq '{"name":"nico-local-pxe-http-80","$patch":"delete"}' \
  "$lab_dir/detach-nico.sh"
if grep -Fq 'control-plane.vm.yaml' "$example_dir/down.sh"; then
  printf 'NICo-local teardown still references the retired split runtime stack\n' >&2
  exit 1
fi
grep -Fq 'stack down --force --remove-orphans -f "$example_dir/vm.yaml"' \
  "$example_dir/down.sh"
grep -Fq 'nico-bootstrap.vm.yaml' "$example_dir/down.sh"
grep -Fq 'shell "$machine" -- \' "$example_dir/get-token.sh"
grep -Fq -- '--resolve "$keycloak_hostname:8082:$keycloak_ip"' \
  "$example_dir/get-token.sh"
grep -Fq 'http://$keycloak_hostname:8082/realms/nico/protocol/openid-connect/token' \
  "$example_dir/get-token.sh"
grep -Fq "jq -er '.access_token'" "$example_dir/get-token.sh"
if grep -Fq 'shell "$machine" -- jq' "$example_dir/get-token.sh"; then
  printf 'NICo-local token parsing still sends host input through vm shell\n' >&2
  exit 1
fi

if grep -Eq '(^|[[:space:]])helm([[:space:]]|$)|/snap/microk8s/current/kubectl' \
    "$example_dir/prepare.sh" "$example_dir/enroll.sh"; then
  printf 'NICo-local orchestration must not invoke host Helm or kubectl\n' >&2
  exit 1
fi
if grep -Fq '/path/to/infra-controller' "$example_dir/prepare.sh"; then
  printf 'NICo-local orchestration must not accept host NICo source\n' >&2
  exit 1
fi

if invalid_version_output=$("$example_dir/prepare.sh" invalid/version 2>&1); then
  printf 'NICo-local accepted an invalid NICo version\n' >&2
  exit 1
fi
[[ "$invalid_version_output" == \
  'NICo version must be a tag name or full lowercase commit SHA' ]]
if rg_matches -n 'NICO_LOCAL_REUSE_IMAGES|reuse_images' \
    "$example_dir/prepare.sh" "$example_dir/README.md"; then
  printf 'NICo-local must delegate image reuse decisions to vm\n' >&2
  exit 1
fi
if grep -Fq 'docker ' "$example_dir/prepare.sh"; then
  printf 'NICo-local orchestration must not invoke host Docker\n' >&2
  exit 1
fi

grep -Fq 'vm-nico-refresh-certificates' "$nico_dir/first-boot.sh"
grep -Fq 'systemctl_command" restart \' "$nico_dir/first-boot.sh"
grep -Fq 'install -d -m 0755 /var/lib/vm' \
  "$nico_dir/prepare-certificate-refresh.sh"
grep -Fq 'vm-nico-vault-unseal.service' \
  "$example_dir/verify-control-plane-restart.sh"

cat >"$values_test_dir/firmware-vm" <<'SCRIPT'
#!/bin/sh
set -eu
test -n "$VM_STATE_DIR"
test "$1" = shell
test "$3" = --
count=0
test ! -f "$VM_NICO_FIRMWARE_TEST_COUNT" ||
  count=$(cat "$VM_NICO_FIRMWARE_TEST_COUNT")
count=$((count + 1))
printf '%s\n' "$count" >"$VM_NICO_FIRMWARE_TEST_COUNT"
if [ "$count" -eq 1 ]; then
  exit 7
fi
for argument in "$@"; do
  url=$argument
done
case "$url" in
  */BMC_Firmware) version=BF-25.10-20 ;;
  */DPU_UEFI) version=4.13.2-12-g943a91640d ;;
  */DPU_BSP) version=4.13.2 ;;
  */Bluefield_FW_ERoT) version=00.02.0195.0000_n02 ;;
  */DPU_NIC) version=32.47.2682 ;;
  *) exit 2 ;;
esac
printf '{"Version":"%s"}\n' "$version"
SCRIPT
chmod +x "$values_test_dir/firmware-vm"
VM_BIN="$values_test_dir/firmware-vm" \
VM_STATE_DIR="$values_test_dir/state" \
VM_NICO_FIRMWARE_TEST_COUNT="$values_test_dir/firmware-attempts" \
NICO_LOCAL_BMC_WAIT_SECONDS=1 \
NICO_LOCAL_BMC_RETRY_DELAY_SECONDS=0 \
  "$example_dir/verify-firmware.sh" >/dev/null
test "$(cat "$values_test_dir/firmware-attempts")" = 31

printf '%s\n' enabled >"$values_test_dir/qemu-aarch64"
if bash "$lab_dir/build-pxe-artifacts.sh" unexpected \
    2>"$values_test_dir/pxe-usage"; then
  printf 'PXE builder accepted an unexpected input\n' >&2
  exit 1
fi
grep -Fq 'usage: nico-local-build-pxe-artifacts' \
  "$values_test_dir/pxe-usage"

publisher_test_dir=$values_test_dir/publisher
publisher_digest=$(printf '%064d' 0 | tr 0 b)
publisher_source=$publisher_test_dir/source
publisher_layer=$publisher_source/layers/$publisher_digest/disk.qcow2
mkdir -p "$(dirname -- "$publisher_layer")"
printf '{"topHash":"sha256:%s"}\n' "$publisher_digest" \
  >"$publisher_source/manifest.json"
printf 'site-specific-dpu-image' >"$publisher_layer"
publisher_sha=$(sha256sum "$publisher_layer" | awk '{print $1}')
tar -czf "$publisher_test_dir/dpu.vmi" -C "$publisher_source" .
cat >"$publisher_test_dir/oci-append" <<'SCRIPT'
#!/bin/sh
set -eu
base_image=
target_image=
layer_dir=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --base-image) base_image=$2; shift 2 ;;
    --target-image) target_image=$2; shift 2 ;;
    --layer-dir) layer_dir=$2; shift 2 ;;
    --label) shift 2 ;;
    *) echo "unexpected publisher argument: $1" >&2; exit 2 ;;
  esac
done
test "$base_image" = localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static
test "$target_image" = localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
test -d "$layer_dir/dpu-image"
cp "$layer_dir/dpu-image/top-hash" "$PUBLISHER_TEST_STATE/top-hash"
cp "$layer_dir/dpu-image/layer-sha256" "$PUBLISHER_TEST_STATE/layer-sha256"
test -s "$layer_dir/dpu-image/layers/$PUBLISHER_TEST_DIGEST/disk.qcow2"
SCRIPT
chmod +x "$publisher_test_dir/oci-append"
cat "$publisher_test_dir/dpu.vmi" |
  NICO_LOCAL_OCI_APPEND="$publisher_test_dir/oci-append" \
  PUBLISHER_TEST_STATE="$publisher_test_dir" \
  PUBLISHER_TEST_DIGEST="$publisher_digest" \
    "$lab_dir/publish-dpu-image.sh" - >/dev/null
test "$(cat "$publisher_test_dir/top-hash")" = "sha256:$publisher_digest"
test "$(cat "$publisher_test_dir/layer-sha256")" = "$publisher_sha"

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

set -a
. "$nico_dir/topology.env"
set +a
NICO_SITE_ADMIN_PREFIX=172.20.49.0/24 \
NICO_SITE_ADMIN_GATEWAY=172.20.49.1 \
NICO_SITE_BMC_PREFIX=172.20.50.0/24 \
NICO_SITE_BMC_GATEWAY=172.20.50.1 \
NICO_SITE_FABRIC_PREFIX=172.20.120.0/24 \
NICO_SITE_LOOPBACK_START=172.20.120.240 \
NICO_SITE_LOOPBACK_END=172.20.120.249 \
NICO_SITE_DHCP_VIP=172.20.49.200 \
NICO_SITE_API_VIP=172.20.49.221 \
NICO_SITE_DNS_VIPS=172.20.49.222,172.20.49.223 \
NICO_SITE_PXE_VIP=172.20.49.201 \
NICO_SITE_SSH_VIP=172.20.49.202 \
NICO_SITE_NTP_VIPS=172.20.49.203,172.20.49.204,172.20.49.205 \
NICO_SITE_UNBOUND_VIP=172.20.49.206 \
NICO_SITE_UPSTREAM_DNS=9.9.9.9 \
NICO_PROVISIONING_MODE=pxe \
python3 "$nico_dir/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core.yaml" \
  registry.example.test/nico \
  test-tag \
  arm64
for expected in \
  'imagePullSecrets: []' \
  'hostname: "nico-api.nico-local.test"' \
  'sitename = "nico-local-dns-lab"' \
  'allow_insecure_discovery = true' \
  'prefix = "172.20.49.0/24"' \
  'prefix = "172.20.50.0/24"' \
  'site_fabric_prefixes = ["172.20.120.0/24"]' \
  'use_vpc_vrf_loopback = true' \
  'metallb.universe.tf/loadBalancerIPs: "172.20.49.221"' \
  'metallb.universe.tf/loadBalancerIPs: "172.20.49.200"' \
  'nameservers: "172.20.49.206"' \
  'forward-addr: 9.9.9.9' \
  'repository: "registry.example.test/nico/nico-unbound"' \
  'tag: "test-tag"' \
  'hookLibraryPath: "/usr/lib/aarch64-linux-gnu/kea/hooks/libdhcp.so"' \
  'addresses: ["172.20.49.203", "172.20.49.204", "172.20.49.205"]'; do
  grep -Fq "$expected" "$values_test_dir/nico-core.yaml"
done

printf '%s\n' \
  'address: "@NICO_LOCAL_RELAY_BMC_IP@"' \
  'image: "@NICO_DHCP_IMAGE@"' >"$values_test_dir/template.yaml"
NICO_LOCAL_RELAY_BMC_IP=172.31.50.1 \
NICO_DHCP_IMAGE=registry.example.test/nico/dhcp:test \
  python3 "$lab_dir/render-template.py" \
    "$values_test_dir/template.yaml" >"$values_test_dir/rendered.yaml"
grep -Fq 'address: "172.31.50.1"' "$values_test_dir/rendered.yaml"
grep -Fq 'image: "registry.example.test/nico/dhcp:test"' \
  "$values_test_dir/rendered.yaml"

topology_test_dir=$values_test_dir/topology-runtime
mkdir -p \
  "$topology_test_dir/source/helm-prereqs/values" \
  "$topology_test_dir/source/helm" \
  "$topology_test_dir/runtime"
cp "$test_dir/testdata/nico-core-blank.yaml" \
  "$topology_test_dir/source/helm-prereqs/values/nico-core.yaml"
cp "$nico_dir/topology.env" "$topology_test_dir/environment"
printf '%s\n' \
  'NICO_CONFIGURE_TOPOLOGY=true' \
  'NICO_SITE_ADMIN_PREFIX=172.30.49.0/24' \
  'NICO_SITE_ADMIN_GATEWAY=172.30.49.1' \
  >>"$topology_test_dir/environment"
printf '%s\n' registry.example.test/nico \
  >"$topology_test_dir/image-registry"
printf '%s\n' test-tag >"$topology_test_dir/image-tag"
printf '%s\n' pxe >"$topology_test_dir/provisioning-mode"

prerequisite_test_dir=$values_test_dir/prerequisite-retry
mkdir -p "$prerequisite_test_dir"
touch \
  "$prerequisite_test_dir/nico-core-values.yaml" \
  "$prerequisite_test_dir/metallb-config.yaml"
cat >"$prerequisite_test_dir/setup.sh" <<'SCRIPT'
#!/bin/sh
set -eu
attempt=0
if [ -f "$VM_NICO_PREREQUISITE_TEST_ATTEMPT_FILE" ]; then
  read -r attempt <"$VM_NICO_PREREQUISITE_TEST_ATTEMPT_FILE"
fi
attempt=$((attempt + 1))
printf '%s\n' "$attempt" >"$VM_NICO_PREREQUISITE_TEST_ATTEMPT_FILE"
printf '%s\n' "$*" >>"$VM_NICO_PREREQUISITE_TEST_LOG"
[ "$attempt" -ge "$VM_NICO_PREREQUISITE_TEST_SUCCEED_ON_ATTEMPT" ]
SCRIPT
chmod +x "$prerequisite_test_dir/setup.sh"
VM_NICO_PREREQUISITE_TEST_ATTEMPT_FILE="$prerequisite_test_dir/attempt" \
VM_NICO_PREREQUISITE_TEST_LOG="$prerequisite_test_dir/setup.log" \
VM_NICO_PREREQUISITE_TEST_SUCCEED_ON_ATTEMPT=2 \
VM_NICO_PREREQUISITE_SETUP_ATTEMPTS=3 \
VM_NICO_PREREQUISITE_SETUP_RETRY_SECONDS=0 \
  bash "$nico_dir/install-prerequisites.sh" \
  "$prerequisite_test_dir/setup.sh" \
  "$prerequisite_test_dir/nico-core-values.yaml" \
  "$prerequisite_test_dir/metallb-config.yaml" pxe \
  2>"$prerequisite_test_dir/install.stderr"
test "$(cat "$prerequisite_test_dir/attempt")" = 2
[[ $(wc -l <"$prerequisite_test_dir/setup.log") -eq 2 ]]
grep -Fq -- \
  '-y --skip-dpf --core-values' \
  "$prerequisite_test_dir/setup.log"
grep -Fq -- \
  '--metallb-config' \
  "$prerequisite_test_dir/setup.log"
grep -Fq \
  'warning: NICo prerequisite setup failed (attempt 1/3); retrying in 0s' \
  "$prerequisite_test_dir/install.stderr"

rm -f \
  "$prerequisite_test_dir/attempt" \
  "$prerequisite_test_dir/setup.log" \
  "$prerequisite_test_dir/install.stderr"
VM_NICO_PREREQUISITE_TEST_ATTEMPT_FILE="$prerequisite_test_dir/attempt" \
VM_NICO_PREREQUISITE_TEST_LOG="$prerequisite_test_dir/setup.log" \
VM_NICO_PREREQUISITE_TEST_SUCCEED_ON_ATTEMPT=1 \
VM_NICO_PREREQUISITE_SETUP_ATTEMPTS=1 \
VM_NICO_PREREQUISITE_SETUP_RETRY_SECONDS=0 \
  bash "$nico_dir/install-prerequisites.sh" \
  "$prerequisite_test_dir/setup.sh" \
  "$prerequisite_test_dir/nico-core-values.yaml" \
  "$prerequisite_test_dir/metallb-config.yaml" dpf \
  2>"$prerequisite_test_dir/install.stderr"
grep -Fq -- '-y --core-values' "$prerequisite_test_dir/setup.log"
if grep -Fq -- '--skip-dpf' "$prerequisite_test_dir/setup.log"; then
  printf 'DPF prerequisite setup unexpectedly disabled DPF\n' >&2
  exit 1
fi

cat >"$topology_test_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VM_NICO_TOPOLOGY_TEST_LOG"
case "$*" in
  *"helm3 upgrade nico ./helm"*)
    attempt=0
    if [ -f "$VM_NICO_TOPOLOGY_HELM_ATTEMPT_FILE" ]; then
      read -r attempt <"$VM_NICO_TOPOLOGY_HELM_ATTEMPT_FILE"
    fi
    attempt=$((attempt + 1))
    printf '%s\n' "$attempt" >"$VM_NICO_TOPOLOGY_HELM_ATTEMPT_FILE"
    if [ "$attempt" -lt "$VM_NICO_TOPOLOGY_HELM_SUCCEED_ON_ATTEMPT" ]; then
      exit 1
    fi
    ;;
  *"kubectl get deployment/nico-api -n nico-system -o jsonpath="*)
    printf '1'
    ;;
  *"kubectl get pod -n nico-system -l app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash -o name"*)
    attempt=0
    if [ -f "$VM_NICO_TOPOLOGY_API_DELETE_ATTEMPT_FILE" ]; then
      read -r attempt <"$VM_NICO_TOPOLOGY_API_DELETE_ATTEMPT_FILE"
    fi
    attempt=$((attempt + 1))
    printf '%s\n' "$attempt" >"$VM_NICO_TOPOLOGY_API_DELETE_ATTEMPT_FILE"
    if [ "$attempt" -eq 1 ]; then
      exit 1
    fi
    ;;
esac
SCRIPT
chmod +x "$topology_test_dir/microk8s"
VM_NICO_ENVIRONMENT_FILE="$topology_test_dir/environment" \
VM_NICO_PREPARE_CORE_VALUES_COMMAND="$nico_dir/prepare-core-values.py" \
VM_NICO_CONFIGURE_API_ROLLOUT_COMMAND="$nico_dir/configure-api-rollout.sh" \
VM_NICO_METALLB_TEMPLATE="$nico_dir/metallb-config.yaml" \
VM_NICO_MICROK8S_COMMAND="$topology_test_dir/microk8s" \
VM_NICO_SOURCE_DIR="$topology_test_dir/source" \
VM_NICO_TOPOLOGY_RUNTIME_DIR="$topology_test_dir/runtime" \
VM_NICO_IMAGE_REGISTRY_FILE="$topology_test_dir/image-registry" \
VM_NICO_IMAGE_TAG_FILE="$topology_test_dir/image-tag" \
VM_NICO_PROVISIONING_MODE_FILE="$topology_test_dir/provisioning-mode" \
VM_NICO_CONTROL_PLANE_ARCHITECTURE=arm64 \
VM_NICO_TOPOLOGY_TEST_LOG="$topology_test_dir/microk8s.log" \
VM_NICO_TOPOLOGY_HELM_ATTEMPT_FILE="$topology_test_dir/helm-attempt" \
VM_NICO_TOPOLOGY_API_DELETE_ATTEMPT_FILE="$topology_test_dir/api-delete-attempt" \
VM_NICO_TOPOLOGY_HELM_SUCCEED_ON_ATTEMPT=2 \
VM_NICO_HELM_UPGRADE_ATTEMPTS=3 \
VM_NICO_HELM_UPGRADE_RETRY_SECONDS=0 \
VM_NICO_API_DELETE_ATTEMPTS=3 \
VM_NICO_API_DELETE_RETRY_SECONDS=0 \
  "$nico_dir/configure-topology.sh" \
  2>"$topology_test_dir/configure.stderr"
grep -Fq 'prefix = "172.30.49.0/24"' \
  "$topology_test_dir/runtime/nico-core-values.yaml"
grep -Fq 'gateway = "172.30.49.1"' \
  "$topology_test_dir/runtime/nico-core-values.yaml"
grep -Fq 'hookLibraryPath: "/usr/lib/aarch64-linux-gnu/kea/hooks/libdhcp.so"' \
  "$topology_test_dir/runtime/nico-core-values.yaml"
grep -Fq '192.168.49.200-192.168.49.220' \
  "$topology_test_dir/runtime/metallb-config.yaml"
grep -Fq 'helm3 upgrade nico ./helm --namespace nico-system' \
  "$topology_test_dir/microk8s.log"
[[ $(grep -Fc 'helm3 upgrade nico ./helm --namespace nico-system' \
  "$topology_test_dir/microk8s.log") -eq 2 ]]
grep -Fq \
  'warning: NICo topology Helm upgrade failed (attempt 1/3); retrying in 0s' \
  "$topology_test_dir/configure.stderr"
grep -Fq 'kubectl scale deployment/nico-api -n nico-system --replicas=0' \
  "$topology_test_dir/microk8s.log"
grep -Fq \
  'kubectl delete pod -n nico-system -l app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash --grace-period=30 --wait=false' \
  "$topology_test_dir/microk8s.log"
grep -Fq \
  'warning: nico-api pod deletion status is unavailable (attempt 1/3); retrying in 0s' \
  "$topology_test_dir/configure.stderr"
[[ $(grep -Fc \
  'kubectl get pod -n nico-system -l app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash -o name' \
  "$topology_test_dir/microk8s.log") -eq 2 ]]
if grep -Fq 'kubectl wait --for=delete pod' \
    "$topology_test_dir/microk8s.log"; then
  printf 'topology configuration must poll through MicroK8s API restarts\n' >&2
  exit 1
fi
grep -Fq 'kubectl scale deployment/nico-api -n nico-system --replicas=1' \
  "$topology_test_dir/microk8s.log"
grep -Fq \
  'kubectl rollout status deployment/nico-api -n nico-system --timeout=10m' \
  "$topology_test_dir/microk8s.log"
if grep -Fq 'kubectl rollout restart deployment/nico-api' \
    "$topology_test_dir/microk8s.log"; then
  printf 'topology configuration must not surge-restart the memory-heavy NICo API\n' >&2
  exit 1
fi

: >"$topology_test_dir/microk8s.log"
rm -f "$topology_test_dir/helm-attempt"
VM_NICO_ENVIRONMENT_FILE="$topology_test_dir/environment" \
VM_NICO_PREPARE_CORE_VALUES_COMMAND="$nico_dir/prepare-core-values.py" \
VM_NICO_CONFIGURE_API_ROLLOUT_COMMAND="$nico_dir/configure-api-rollout.sh" \
VM_NICO_METALLB_TEMPLATE="$nico_dir/metallb-config.yaml" \
VM_NICO_MICROK8S_COMMAND="$topology_test_dir/microk8s" \
VM_NICO_SOURCE_DIR="$topology_test_dir/source" \
VM_NICO_TOPOLOGY_RUNTIME_DIR="$topology_test_dir/runtime" \
VM_NICO_IMAGE_REGISTRY_FILE="$topology_test_dir/image-registry" \
VM_NICO_IMAGE_TAG_FILE="$topology_test_dir/image-tag" \
VM_NICO_PROVISIONING_MODE_FILE="$topology_test_dir/provisioning-mode" \
VM_NICO_CONTROL_PLANE_ARCHITECTURE=arm64 \
VM_NICO_TOPOLOGY_TEST_LOG="$topology_test_dir/microk8s.log" \
VM_NICO_TOPOLOGY_HELM_ATTEMPT_FILE="$topology_test_dir/helm-attempt" \
VM_NICO_TOPOLOGY_HELM_SUCCEED_ON_ATTEMPT=1 \
VM_NICO_DEFER_APPLICATION_START=true \
  "$nico_dir/configure-topology.sh"
for setting in \
  'nico-api.replicas=0' \
  'nico-bmc-proxy.replicas=0' \
  'nico-dhcp.replicas=0' \
  'nico-pxe.replicas=0'; do
  grep -Fq -- "--set $setting" "$topology_test_dir/microk8s.log"
done
if grep -Eq 'kubectl (get|scale|delete)|kubectl rollout status' \
    "$topology_test_dir/microk8s.log"; then
  printf 'deferred topology configuration started or replaced an application pod\n' >&2
  exit 1
fi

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
cp "$test_dir/testdata/postgres-operator-production.yaml" \
  "$values_test_dir/postgres-operator.yaml"
cp "$test_dir/testdata/unseal-production.sh" "$values_test_dir/unseal-vault.sh"
cp "$test_dir/testdata/preflight-production.sh" "$values_test_dir/preflight.sh"
python3 "$nico_dir/prepare-prereqs-values.py" \
  "$values_test_dir/vault.yaml" "$values_test_dir/prereqs.yaml" \
  "$values_test_dir/unseal-vault.sh" "$values_test_dir/preflight.sh" \
  "$values_test_dir/postgres-operator.yaml"
grep -Fq 'replicas: 1' "$values_test_dir/vault.yaml"
grep -Fq 'min_quorum                    = 1' "$values_test_dir/vault.yaml"
grep -Fq 'instances: 1' "$values_test_dir/prereqs.yaml"
grep -Fq 'synchronousMode: false' "$values_test_dir/prereqs.yaml"
grep -Fq 'registry: ghcr.io' "$values_test_dir/postgres-operator.yaml"
grep -Fq 'repository: zalando/postgres-operator' \
  "$values_test_dir/postgres-operator.yaml"
grep -Fq 'tag: v1.11.0' "$values_test_dir/postgres-operator.yaml"
grep -Fq 'for POD in vault-0; do' "$values_test_dir/unseal-vault.sh"
grep -Fq 'for ATTEMPT in $(seq 1 "${VAULT_POD_IP_ATTEMPTS:-36}"); do' \
  "$values_test_dir/unseal-vault.sh"
grep -Fq 'sleep "${VAULT_POD_IP_RETRY_DELAY_SECONDS:-5}"' \
  "$values_test_dir/unseal-vault.sh"
grep -Fq 'ERROR: vault-0 has no pod IP after ${VAULT_POD_IP_ATTEMPTS:-36} attempts' \
  "$values_test_dir/unseal-vault.sh"
grep -Fq '"${_schedulable}" -lt 1' "$values_test_dir/preflight.sh"

printf 'NICo library layering and NICo-local composition are valid.\n'
