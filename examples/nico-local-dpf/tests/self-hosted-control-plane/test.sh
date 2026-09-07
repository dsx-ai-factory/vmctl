#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
vm_binary=${VM_BIN:-vm}
deps_dir=$repo_root/library/nico/deps
images_dir=$repo_root/library/nico/images
nico_dir=$repo_root/library/nico/control-plane
pxe_dir=$repo_root/library/nico/pxe
lab_dir=$repo_root/library/nico/lab
deps_recipe=$deps_dir/build/Image.pkr.hcl
images_recipe=$images_dir/build/Image.pkr.hcl
nico_recipe=$nico_dir/build/Image.pkr.hcl
pxe_recipe=$pxe_dir/build/Image.pkr.hcl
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

grep -Eq '^[[:space:]]+cpus[[:space:]]+=[[:space:]]+16$' "$nico_recipe"
grep -Eq '^[[:space:]]+memory[[:space:]]+=[[:space:]]+24576$' "$nico_recipe"
grep -Eq '^[[:space:]]+vm_cpus[[:space:]]+=[[:space:]]+"16"$' "$nico_recipe"
grep -Eq '^[[:space:]]+vm_memory_mib[[:space:]]+=[[:space:]]+"24576"$' \
  "$nico_recipe"
grep -Fq 'variable "nico_build_cpus" {' "$lab_recipe"
grep -Fq 'default = 8' "$lab_recipe"
grep -Fq 'variable "nico_build_memory_mib" {' "$lab_recipe"
grep -Fq 'default = 16384' "$lab_recipe"
grep -Eq '^[[:space:]]+cpus[[:space:]]+=[[:space:]]+var\.nico_build_cpus$' \
  "$lab_recipe"
grep -Eq '^[[:space:]]+memory[[:space:]]+=[[:space:]]+var\.nico_build_memory_mib$' \
  "$lab_recipe"
grep -Fq 'vm_cpus       = "${var.nico_build_cpus}"' "$lab_recipe"
grep -Fq 'vm_memory_mib = "${var.nico_build_memory_mib}"' "$lab_recipe"
grep -Fq 'PKR_VAR_nico_build_cpus=16 PKR_VAR_nico_build_memory_mib=24576 \' \
  "$example_dir/prepare.sh"

grep -Fq 'name: nico-local-dpf' "$example_dir/vm.yaml"
if rg_matches -n 'USE_DPF' "$example_dir/vm.yaml" "$example_dir/nico-bootstrap.vm.yaml"; then
  printf 'USE_DPF must not be a stack runtime value\n' >&2
  exit 1
fi

dpu_os_images=$(awk '
  $1 == "image:" {
    if ($2 == "nico-local-dpf/dpu-os") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_os_images" -eq 3 ]] || {
  printf 'all three DPUs must boot the preinstalled DPF node image\n' >&2
  exit 1
}
dpu_control_modes=$(awk '
  $1 == "DPU_CONTROL_MODE:" {
    getline
    if ($1 == "value:" && $2 == "dpf") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_control_modes" -eq 3 ]] || {
  printf 'all three installed DPUs must use DPF control mode\n' >&2
  exit 1
}
dpu_registries=$(awk '
  $1 == "NICO_DPF_REGISTRY:" {
    getline
    if ($1 == "value:" && $2 == "192.168.50.250:32000") count++
  }
  END { print count + 0 }
' "$example_dir/vm.yaml")
[[ "$dpu_registries" -eq 3 ]] || {
  printf 'all three DPF nodes must use the guest-local control-plane registry\n' >&2
  exit 1
}
if rg_matches -n 'NICO_PXE_URL:|NICO_PXE_DNS_ADDRESS:|NICO_DPU_AGENT_IMAGE:|NICO_DHCP_SERVER_IMAGE:' \
    "$example_dir/vm.yaml"; then
  printf 'DPF-managed DPU VMs must not receive the legacy PXE or direct-service settings\n' >&2
  exit 1
fi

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
for variable in NICO_DPF_HELM_REPOSITORY NICO_DPF_SERVICE_REGISTRY; do
  runtime_value=$(awk -v variable="$variable" '
    $1 == variable ":" {
      getline
      if ($1 == "value:") print $2
    }
  ' "$example_dir/vm.yaml")
  bootstrap_value=$(awk -v variable="$variable" '
    $1 == variable ":" {
      getline
      if ($1 == "value:") print $2
    }
  ' "$example_dir/nico-bootstrap.vm.yaml")
  [[ -n "$runtime_value" && "$bootstrap_value" == "$runtime_value" ]] || {
    printf 'bootstrap and runtime stacks must use the same %s\n' "$variable" >&2
    exit 1
  }
done

for script in \
  guest-kubectl.sh \
  guest-dpu-kubectl.sh \
  prepare.sh \
  enroll.sh \
  run.sh \
  test.sh \
  get-token.sh \
  verify.sh \
  verify-firmware.sh \
  provision-dpf.sh \
  verify-dpf.sh \
  verify-power-control.sh \
  verify-control-plane-restart.sh \
  down.sh \
  host/first-boot.sh \
  host/interface-discovery.sh \
  host/restore-ready.sh \
  host/stage-pxe-boot.sh \
  dpu/configure-container-pull-policy.sh \
  dpu/build-dpf-agent.sh \
  dpu/install-kubernetes.sh \
  "$lab_dir/attach-nico.sh" \
  "$lab_dir/detach-nico.sh" \
  "$lab_dir/seed-credentials.sh" \
  "$lab_dir/configure-example.sh" \
  "$lab_dir/provision.sh" \
  "$lab_dir/build-pxe-artifacts.sh" \
  "$lab_dir/publish-dpu-image.sh" \
  "$lab_dir/publish-site-root.sh" \
  "$lab_dir/dpu-kubectl.sh" \
  "$lab_dir/enable-dpf-compatibility.sh" \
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
  "$images_dir/build-dpf-services.sh" \
  "$images_dir/provision.sh" \
  "$nico_dir/configure-runtime.sh" \
  "$nico_dir/configure-topology.sh" \
  "$nico_dir/enable-bootstrap-token-auth.sh" \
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
python3 - "$lab_dir/dpf-compatibility-proxy.py" <<'PY'
import ast
import importlib.util
import pathlib
import sys
import tempfile

proxy_path = pathlib.Path(sys.argv[1])
ast.parse(proxy_path.read_text())
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("dpf_compatibility_proxy", proxy_path)
proxy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proxy)
assert proxy.REDFISH_INSTANCES["1"][2:] == (
    "02:00:00:01:00:01", "02:00:00:01:00:02", "02:00:00:01:00:03"
)
assert proxy.REDFISH_INSTANCES["3"][2:] == (
    "02:00:00:03:00:01", "02:00:00:03:00:02", "02:00:00:03:00:03"
)
assert proxy.mac_link_local("02:00:00:01:00:03") == "fe80::ff:fe01:3"
connections = []
proxy.socket.if_nametoindex = lambda interface: (
    17 if interface == "nico-vm-admin" else None
)
proxy.http.client.HTTPConnection = lambda *args, **kwargs: connections.append(
    (args, kwargs)
)
proxy.dpu_receiver_connection("02:00:00:01:00:03")
assert connections == [
    (
        ("fe80::ff:fe01:3%nico-vm-admin", 4052),
        {
            "timeout": 5,
            "source_address": ("fe80::ff:fe00:1", 0, 0, 17),
        },
    )
]


class FakeResponse:
    status = 200

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False

    def read(self, _limit):
        return b"{}"


requests = []
handler = object.__new__(proxy.ProxyHandler)
handler.upstream_request = lambda path, data=None, method=None: (
    requests.append((path, data, method)) or FakeResponse()
)
handler.select_installed_dpu_os()
assert requests == [
    (
        "/redfish/v1/Systems/Bluefield",
        b'{"Boot":{"BootSourceOverrideEnabled":"Disabled","BootSourceOverrideMode":"UEFI","BootSourceOverrideTarget":"None"}}',
        "PATCH",
    )
]
cfg_url = proxy.bfcfg_url(
    "192.168.50.250:32662/bfb/??install.bfb,bfcfg/dpf-system_dpu_uid?/bfb-to-install",
    "HTTP",
)
assert cfg_url == "http://192.168.50.250:32662/bfb/bfcfg/dpf-system_dpu_uid"
request = b'''{
  "ImageURI":"192.168.50.250:32662/bfb/??install.bfb,bfcfg/dpf-system_dpu_uid?/bfb-to-install",
  "Targets":["redfish/v1/UpdateService/FirmwareInventory/DPU_OS"],
  "TransferProtocol":"HTTP"
}'''
assert proxy.simple_update_config_url(request) == cfg_url
for invalid_request in (
    b"not-json",
    b'{"ImageURI":"192.168.49.250/bfb/??install.bfb,bfcfg/x?/bfb-to-install"}',
    request.replace(b"DPU_OS", b"BMC_Firmware"),
):
    try:
        proxy.simple_update_config_url(invalid_request)
    except ValueError:
        pass
    else:
        raise AssertionError("invalid SimpleUpdate request was accepted")
bfcfg = b'''ignored=true
bfb_modify_os()
{
cat << \\EOF > /mnt/etc/cloud/cloud.cfg.d/dpf.cfg
network:
  config: disabled
EOF
cat << \\EOF > /mnt/var/lib/cloud/seed/nocloud-net/user-data
#cloud-config
runcmd: []
EOF
}
'''
assert proxy.extract_cloud_init_files(bfcfg) == {
    "dpf_cfg": "network:\n  config: disabled\n",
    "user_data": "#cloud-config\nruncmd: []\n",
}
with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8") as arp:
    arp.write("IP address HW type Flags HW address Mask Device\n")
    arp.write("192.168.50.73 0x1 0x2 02:00:00:02:00:01 * nico-vm-admin\n")
    arp.write("192.168.50.41 0x1 0x2 02:00:00:01:00:01 * nico-vm-admin\n")
    arp.write("192.168.50.99 0x1 0x2 02:00:00:03:00:01 * other-interface\n")
    arp.flush()
    assert proxy.neighbor_address(
        "02:00:00:01:00:01", "nico-vm-admin", arp.name
    ) == "192.168.50.41"
    assert proxy.neighbor_address(
        "02:00:00:02:00:01", "nico-vm-admin", arp.name
    ) == "192.168.50.73"
    try:
        proxy.neighbor_address("02:00:00:03:00:01", "nico-vm-admin", arp.name)
    except OSError:
        pass
    else:
        raise AssertionError("neighbor lookup must be scoped to the NICo admin interface")
PY

# Every example-owned shell entrypoint must remain syntactically valid, even
# when it is a manual recovery helper rather than part of the default run.
while IFS= read -r script; do
  bash -n "$script"
done < <(find "$example_dir" -type f -name '*.sh' -print | LC_ALL=C sort)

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
grep -Fq 'vm_from = "library/nico-deps-amd64:latest"' "$images_recipe"
grep -Fq 'vm_from = "library/nico-images-amd64:latest"' "$nico_recipe"
grep -Eq 'vm_from[[:space:]]+=[[:space:]]+"library/nico-images-amd64:latest"' "$pxe_recipe"
grep -Fq "NICO_PROVISIONING_MODE='dpf'" "$nico_recipe"
grep -Fq "NICO_PROVISIONING_MODE='pxe'" "$pxe_recipe"
if rg_matches -n 'variable "use_dpf"|USE_DPF' "$images_recipe" "$lab_recipe"; then
  printf 'shared NICo payload and lab recipes must not select a provisioning mode\n' >&2
  exit 1
fi

grep -Fq 'snap install microk8s' "$deps_dir/first-boot.sh"
grep -Fq 'dns hostpath-storage helm3 community multus registry' \
  "$deps_dir/first-boot.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$deps_dir/first-boot.sh"
grep -Fq 'curl --connect-timeout 2 --max-time 5' \
  "$deps_dir/wait-registry.sh"
grep -Fq 'docker-buildx docker.io git golang-go' "$deps_dir/provision.sh"
grep -Fq 'qemu-user-binfmt' "$deps_dir/provision.sh"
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
grep -Fq 'systemctl restart systemd-binfmt.service' "$images_dir/provision.sh"
grep -Fq '/proc/sys/fs/binfmt_misc/qemu-aarch64' "$images_dir/provision.sh"
grep -Fq 'ARM64 binfmt support is unavailable in the NICo image builder' \
  "$images_dir/provision.sh"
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
grep -Fq 'REST_IMAGES="$image"' "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-build-arm64 "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-build-dpf-services "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq 'helm push --plain-http' "$images_dir/build-dpf-services.sh"
grep -Fq 'nico-dpu-agent-dpf-host-flint.patch' \
  "$images_dir/build-dpf-services.sh"
grep -Fq 'source      = "../build-x86-pxe.sh"' "$images_recipe"
grep -Fq '/usr/local/libexec/nico-build-x86-pxe "$source_dir"' \
  "$images_dir/provision.sh"
grep -Fq 'build-boot-artifacts-x86-host-sa' \
  "$images_dir/build-x86-pxe.sh"
grep -Fq 'dev/docker/Dockerfile.pxe-build-container' \
  "$images_dir/build-x86-pxe.sh"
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
grep -Fq '/usr/share/nico/forge-scout' "$images_dir/provision.sh"
grep -Fq '/usr/share/nico/source-revision' "$images_dir/provision.sh"
if grep -Fq 'helm-prereqs/setup.sh' "$images_dir/provision.sh"; then
  printf 'library/nico-images must build and retain images without deploying NICo\n' >&2
  exit 1
fi

grep -Fq 'bash /tmp/vm-nico-install-prerequisites \' "$nico_dir/provision.sh"
grep -Fq '/snap/bin/microk8s kubectl label nodes --all \' \
  "$nico_dir/provision.sh"
grep -Fq 'node-role.kubernetes.io/control-plane= --overwrite' \
  "$nico_dir/provision.sh"
grep -Fq 'export NICO_INSTALL_DPF=true' "$nico_dir/provision.sh"
grep -Fq 'export NICO_SKIP_DPF=true' "$nico_dir/provision.sh"
grep -Fq 'printf '"'"'%s\n'"'"' "$NICO_PROVISIONING_MODE" >/usr/share/nico/provisioning-mode' \
  "$nico_dir/provision.sh"
grep -Fq '/usr/local/libexec/vm-nico-wait-registry' \
  "$nico_dir/provision.sh"
grep -Fq '/tmp/nico-metallb-rendered.yaml' "$nico_dir/provision.sh"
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
grep -Fq '/usr/share/nico/boot-artifacts/x86_64/$artifact' \
  "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/build.sh' "$lab_dir/provision.sh"
grep -Fq '/usr/local/libexec/nico-bmc-mock/image-reference.sh localhost:32000/nico' \
  "$lab_dir/provision.sh"
grep -Fq 'source      = "../../bmc/bmc-mock/image-reference.sh"' "$lab_recipe"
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
grep -Fq 'NICO_LOCAL_PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-static' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'cp -a /x86_64/.' \
  "$lab_dir/k8s/pxe-dpf-patch.json"
grep -Fq '/dpu-image' "$lab_dir/k8s/pxe-patch.json"
if grep -Fq '/dpu-image' "$lab_dir/k8s/pxe-dpf-patch.json"; then
  printf 'runtime PXE attachment still requires a published DPU disk\n' >&2
  exit 1
fi
jq -e '
  .spec.template.spec as $pod |
  ($pod.initContainers[] | select(.name == "nico-local-pxe-artifacts")) as $init |
  ($pod.containers[] | select(.name == "nico-local-tftp")) as $tftp |
  ($tftp.command == ["/usr/local/bin/nico-local-tftpd", "-root", "/tftp"]) and
  any($init.volumeMounts[]; .name == "nico-local-tftp-root" and .mountPath == "/tftp") and
  any($tftp.volumeMounts[]; .name == "nico-local-tftp-root" and .mountPath == "/tftp" and .readOnly == true) and
  any($tftp.volumeMounts[]; .name == "nico-local-tftp-no-service-account" and .mountPath == "/var/run/secrets/kubernetes.io/serviceaccount" and .readOnly == true) and
  any($pod.volumes[]; .name == "nico-local-tftp-root" and has("emptyDir")) and
  any($pod.volumes[]; .name == "nico-local-tftp-no-service-account" and has("emptyDir"))
' "$lab_dir/k8s/pxe-dpf-patch.json" >/dev/null
if grep -Fq '"-root",' "$lab_dir/k8s/pxe-dpf-patch.json" &&
    grep -Fq '"/"' "$lab_dir/k8s/pxe-dpf-patch.json"; then
  printf 'NICo-local TFTP still exposes its container filesystem.\n' >&2
  exit 1
fi
grep -Fq '"name": "nico-local-pxe-http-80"' \
  "$lab_dir/k8s/pxe-dpf-patch.json"
grep -Fq '"name": "PXE_BIND_PORT"' \
  "$lab_dir/k8s/pxe-dpf-patch.json"
grep -Fq -- '--arg pxe_image "$pxe_image"' \
  "$lab_dir/attach-nico.sh"
grep -Fq '| .env[]? | select(.name == "NICO_LOCAL_HOST_ARCH")' \
  "$lab_dir/attach-nico.sh"
for pxe_patch_file in pxe-patch.json pxe-dpf-patch.json; do
  rendered_pxe_patch=$(jq -c \
    --arg image localhost:32000/nico/nvmetal-carbide:test-artifacts \
    --arg pxe_image localhost:32000/nico/nvmetal-carbide:test-pxe \
    --arg host_arch aarch64 \
    '.spec.template.spec.initContainers[0].image = $image |
     (.spec.template.spec.initContainers[] | select(.name == "nico-local-pxe-artifacts") | .env[]? | select(.name == "NICO_LOCAL_HOST_ARCH") | .value) = $host_arch |
     (.spec.template.spec.containers[] | select(.name == "nico-local-tftp") | .image) = $image |
     (.spec.template.spec.containers[] | select(.name == "nico-local-pxe-http-80") | .image) = $pxe_image' \
    "$lab_dir/k8s/$pxe_patch_file")
  jq -e \
    '.spec.template.spec.initContainers[0].image == "localhost:32000/nico/nvmetal-carbide:test-artifacts" and
     (.spec.template.spec.containers[] | select(.name == "nico-local-tftp") | .image) == "localhost:32000/nico/nvmetal-carbide:test-artifacts" and
     (.spec.template.spec.containers[] | select(.name == "nico-local-pxe-http-80") | .image) == "localhost:32000/nico/nvmetal-carbide:test-pxe"' \
    <<<"$rendered_pxe_patch" >/dev/null
  if [[ "$pxe_patch_file" == pxe-dpf-patch.json ]]; then
    jq -e '
      .spec.template.spec.initContainers[0] as $init |
      any($init.env[]?; .name == "NICO_LOCAL_HOST_ARCH" and .value == "aarch64") and
      ($init.command[2] | contains("host_arch=${NICO_LOCAL_HOST_ARCH:?}")) and
      ($init.command[2] | contains("case \"$host_arch\" in aarch64) ;; x86_64)"))
    ' <<<"$rendered_pxe_patch" >/dev/null
  fi
done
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
grep -Fq 'source      = "first-boot.sh"' "$lab_recipe"
grep -Fq '/tmp/nico-local-first-boot' "$lab_dir/provision.sh"
grep -Fq 'nico-local-dpf-registry-proxy.service' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'nico-local-dpf-redfish-proxy@3.service' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'dpf_helm_tls_repository=$dpf_helm_host:32443/$dpf_helm_path' \
  "$lab_dir/provision-lab.sh"
grep -Fq 'patch dpuservicetemplate "$template"' \
  "$lab_dir/provision-lab.sh"
attach_line=$(grep -Fn '"$assets/attach-nico.sh"' \
  "$lab_dir/provision-lab.sh" | tail -n1 | cut -d: -f1)
site_root_line=$(grep -Fn '"$assets/publish-site-root.sh"' \
  "$lab_dir/provision-lab.sh" | head -n1 | cut -d: -f1)
vault_unseal_line=$(grep -Fn 'restart vm-nico-vault-unseal.service' \
  "$lab_dir/provision-lab.sh" | head -n1 | cut -d: -f1)
seed_credentials_line=$(grep -Fn '"$assets/seed-credentials.sh"' \
  "$lab_dir/provision-lab.sh" | head -n1 | cut -d: -f1)
if [[ "$vault_unseal_line" -le "$site_root_line" ||
      "$vault_unseal_line" -ge "$seed_credentials_line" ]]; then
  printf 'Vault must be unsealed after site publication and before credential seeding\n' >&2
  exit 1
fi
template_patch_line=$(grep -Fn 'patch dpuservicetemplate "$template"' \
  "$lab_dir/provision-lab.sh" | head -n1 | cut -d: -f1)
if [[ "$template_patch_line" -ge "$attach_line" ]]; then
  printf 'DPF service templates must be patched before discovery activation\n' >&2
  exit 1
fi
for registry_trust_contract in \
  'nico-local-dpf-bfb-registry' \
  'bfb_registry_address="http://192.168.50.250:$bfb_registry_node_port"' \
  'kubernetesAPIServerVIP:$api_vip' \
  'kubernetesAPIServerPort:$api_port' \
  '--dms-pod-envs=$dms_api_endpoint' \
  'patch dpucluster' \
  'NICO_DPF_DPU_CLUSTER_VIP is required for the DPF NICo image' \
  '.name == "VIRTUAL_IP" and .value == $vip' \
  'rollout status daemonset' \
  'loadBalancerAddress:$address' \
  '--bfb-registry-load-balancer-address=$bfb_registry_address' \
  'dpf-provisioning-controller-manager' \
  'nico-local-dpf-registry-ca' \
  'dpuservice-controller-manager' \
  'name: "SSL_CERT_FILE"' \
  'value: "/etc/nico-local/ca-certificates.crt"' \
  'nico-local.nvidia.com/registry-ca-sha256' \
  'rollout status deployment'; do
  grep -Fq -- "$registry_trust_contract" "$lab_dir/provision-lab.sh"
done
controller_patch_line=$(grep -Fn 'patch deployment' \
  "$lab_dir/provision-lab.sh" | head -n1 | cut -d: -f1)
if [[ "$template_patch_line" -le "$controller_patch_line" ]]; then
  printf 'DPF service templates must be patched after registry trust is installed\n' >&2
  exit 1
fi
grep -Fq 'ip address replace 192.168.50.250/24 dev "$admin_interface"' \
  "$lab_dir/enable-dpf-compatibility.sh"
awk '
  $1 == "NICO_DPF_K8S_API_VIP:" { in_api_vip = 1; next }
  in_api_vip && $1 == "value:" && $2 == "192.168.50.250" { found = 1; exit }
  in_api_vip && $1 != "value:" { exit }
  END { exit found ? 0 : 1 }
' "$example_dir/vm.yaml"
awk '
  $1 == "NICO_DPF_DPU_CLUSTER_VIP:" { in_cluster_vip = 1; next }
  in_cluster_vip && $1 == "value:" && $2 == "192.168.50.232" { found = 1; exit }
  in_cluster_vip && $1 != "value:" { exit }
  END { exit found ? 0 : 1 }
' "$example_dir/vm.yaml"
awk '
  $1 == "NICO_DPF_SERVICE_REGISTRY:" {
    getline
    if ($1 == "value:" && $2 == "192.168.50.250:32000/nico") count++
  }
  END { exit count == 1 ? 0 : 1 }
' "$example_dir/vm.yaml"
grep -Fq 'ip -6 address replace "$control_plane_link_local/64"' \
  "$lab_dir/enable-dpf-compatibility.sh"
grep -Fq 'ip -4 neigh show dev "$admin_interface"' \
  "$lab_dir/enable-dpf-compatibility.sh"
grep -Fq -- '-d "$address/32" -p tcp \' \
  "$lab_dir/enable-dpf-compatibility.sh"
grep -Fq '02:00:00:01:00:01:18443' \
  "$lab_dir/enable-dpf-compatibility.sh"
grep -Fq '02:00:00:03:00:01:18445' \
  "$lab_dir/enable-dpf-compatibility.sh"
if grep -Eq 'ensure_dnat 192\.168\.50\.(13|8|10)' \
    "$lab_dir/enable-dpf-compatibility.sh"; then
  printf 'DPF Redfish compatibility must not depend on DHCP allocation order\n' >&2
  exit 1
fi
grep -Fq 'Restart=always' "$lab_dir/nico-local-dpf-compatibility.service"
grep -Fq 'Restart=always' "$lab_dir/nico-local-dpf-registry-proxy.service"
grep -Fq 'Restart=always' "$lab_dir/nico-local-dpf-redfish-proxy@.service"
for compatibility_payload in \
  dpf-compatibility-proxy.py \
  enable-dpf-compatibility.sh \
  nico-local-dpf-compatibility.service \
  nico-local-dpf-registry-proxy.service \
  nico-local-dpf-redfish-proxy@.service; do
  grep -Fq "source      = \"$compatibility_payload\"" "$lab_recipe"
done
if grep -Eq 'expected-machine|wait-rest-api|rollout restart' \
    "$lab_dir/provision-lab.sh"; then
  printf 'guest enrollment must not register Expected Machines or own REST readiness\n' >&2
  exit 1
fi
grep -Fq '/tmp/nico-local-external-services.yaml' "$lab_dir/provision.sh"
grep -Fq '/tmp/nico-local-dpf-bfb-registry-service.yaml' \
  "$lab_dir/provision.sh"
grep -Fq 'source      = "k8s/dpf-bfb-registry-service.yaml"' "$lab_recipe"
grep -Fq 'name: nico-local-dpf-bfb-registry' \
  "$lab_dir/k8s/dpf-bfb-registry-service.yaml"
grep -Fq 'nodePort: 32662' "$lab_dir/k8s/dpf-bfb-registry-service.yaml"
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
for image_file in "$nico_recipe" "$lab_recipe"; do
  grep -Fq "ip -d link show dev nico-vm-admin | grep -q ' bridge '" \
    "$image_file"
  grep -Fq "ip -d link show dev nico-vm-fabric | grep -q ' bridge '" \
    "$image_file"
done

for image_file in "$deps_recipe" "$images_recipe" "$nico_recipe" "$lab_recipe"; do
  grep -Fq 'disk_discard         = "unmap"' "$image_file"
  grep -Fq 'disk_detect_zeroes   = "unmap"' "$image_file"
  grep -Fq 'cpu_model            = "host"' "$image_file"
done

grep -Fq 'image: nico-local-dpf/control-plane:latest' "$example_dir/vm.yaml"
grep -Fq 'image: library/nico-dpf-amd64:latest' \
  "$example_dir/nico-bootstrap.vm.yaml"
grep -Fq 'image: nico-local-dpf/dpu-os' "$example_dir/vm.yaml"
grep -Fq 'image: nico-local-dpf/bmc' "$example_dir/vm.yaml"
test "$(grep -Fc 'image: nico-local-dpf/host' "$example_dir/vm.yaml")" -eq 3
test "$(grep -Fc 'nic_model: virtio-net-pci' "$example_dir/vm.yaml")" -eq 6
test "$(grep -Fc 'depends_on: [nico-local-dpf-nico]' "$example_dir/vm.yaml")" -eq 6
for network in \
  nico-local-dpf-bmc-admin \
  nico-local-dpf-fabric \
  nico-local-dpf-host-link-1 \
  nico-local-dpf-host-link-2 \
  nico-local-dpf-host-link-3; do
  grep -Fq "  $network:" "$example_dir/vm.yaml"
done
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
grep -Fq 'memory               = 8192' \
  "$example_dir/host/Image.pkr.hcl"
grep -Fq 'vm_memory_mib = "8192"' \
  "$example_dir/host/Image.pkr.hcl"
if grep -Eq '^[[:space:]]*vm_boot_once[[:space:]]*=' \
    "$example_dir/host/Image.pkr.hcl"; then
  printf 'NICo-local host must stage its UEFI BootNext entry after OVMF discovers its NICs\n' >&2
  exit 1
fi
grep -Fq 'set-name: host0' "$example_dir/host/first-boot.sh"
grep -Fq 'addresses: [$ENDPOINT_ADDRESS]' "$example_dir/host/first-boot.sh"
grep -Fq 'interface_for_pci_slot "$admin_pci_slot"' \
  "$example_dir/host/first-boot.sh"
grep -Fq 'interface_for_pci_slot "$host_pci_slot"' \
  "$example_dir/host/first-boot.sh"
grep -Fq '/usr/local/libexec/vm-nico-stage-host-pxe "$admin_mac"' \
  "$example_dir/host/first-boot.sh"
grep -Fq 'UEFI HTTPv4 (MAC:${normalized_mac})' \
  "$example_dir/host/stage-pxe-boot.sh"
grep -Fq '"$efibootmgr_binary" --bootnext "$http_boot_options"' \
  "$example_dir/host/stage-pxe-boot.sh"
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
  printf 'NICo-local DPF startup still performs a rolling restart\n' >&2
  exit 1
fi
python3 - "$example_dir/enroll.sh" "$lab_dir/provision-lab.sh" <<'PY'
from pathlib import Path
import sys

enroll = Path(sys.argv[1]).read_text()
provision = Path(sys.argv[2]).read_text()
if enroll.index('configure-example.sh') > enroll.index(
    'exec /usr/share/nico-local/provision-lab.sh'
):
    raise SystemExit('DPF discovery activates before Expected Machines exist')
if enroll.index('provision-dpf.sh') > enroll.index(
    'exec /usr/share/nico-local/provision-lab.sh'
):
    raise SystemExit('DPF watcher starts after discovery activation')
if provision.rindex('"$assets/attach-nico.sh"') < provision.index(
    'kubernetesAPIServerVIP:$api_vip'
):
    raise SystemExit('DPF discovery activates before runtime endpoints reconcile')
PY
grep -Fq 'sudo cat /usr/share/nico/forge-scout' "$example_dir/prepare.sh"
grep -Fq '. /etc/vm/environment' "$example_dir/enroll.sh"
grep -Fq 'set -a' "$example_dir/enroll.sh"
grep -Fq 'set +a' "$example_dir/enroll.sh"
grep -Fq 'exec /usr/share/nico-local/provision-lab.sh' "$example_dir/enroll.sh"
grep -Fq 'library/nico-deps' "$example_dir/prepare.sh"
grep -Fq 'library/nico-images' "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_version="$nico_version" \' \
  "$example_dir/prepare.sh"
if rg_matches -n 'PKR_VAR_use_dpf|USE_DPF' "$example_dir/prepare.sh"; then
  printf 'DPF example still selects image behavior through USE_DPF\n' >&2
  exit 1
fi
grep -Fq 'default_nico_version=$BMC_MOCK_UPSTREAM_COMMIT' "$example_dir/prepare.sh"
grep -Fq 'library/nico' "$example_dir/prepare.sh"
grep -Fq 'if ! systemctl --user is-active --quiet vm-daemon.service ||' \
  "$example_dir/prepare.sh"
grep -Fq '! "$VM_BIN" ps -q >/dev/null 2>&1; then' \
  "$example_dir/prepare.sh"
if rg_matches -n '"\$VM_BIN"[[:space:]]+se[t]up' "$example_dir"; then
  printf 'NICo-local DPF must not install or replace the selected vm daemon\n' >&2
  exit 1
fi
grep -Fq '"$repo_root/library/bmc/build-inputs.sh"' "$example_dir/prepare.sh"
grep -Fq '"$repo_root/library/dpu/build-inputs.sh"' "$example_dir/prepare.sh"
if rg_matches -n 'image export --flatten|nico-local-publish-dpu-image' \
    "$example_dir/enroll.sh"; then
  printf 'DPF enrollment must boot the preinstalled DPU image directly\n' >&2
  exit 1
fi
grep -Fq '"$example_dir/provision-dpf.sh" &' "$example_dir/enroll.sh"
test "$(grep -Fc '"$VM_BIN" ps -q' \
  "$example_dir/start-power-controller.sh")" -eq 1
if grep -Fq '"$VM_BIN" list -q' \
    "$example_dir/start-power-controller.sh"; then
  printf 'NICo-local DPF power controller still uses the removed vm list command\n' >&2
  exit 1
fi
grep -Fq '"$repo_root/library/nico/lab/configure-example.sh"' \
  "$example_dir/enroll.sh"
grep -Fq -- '-t nico-local-dpf/control-plane:latest "$repo_root/library/nico/lab"' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_nico_control_plane_contract=dpf \' \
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
  "$example_dir/enroll.sh")" -eq 1
test "$(grep -Fc '"$repo_root/library/nico/lab/configure-example.sh"' \
  "$example_dir/prepare.sh")" -eq 0
grep -Fq 'api POST /expected-machine' "$lab_dir/configure-example.sh"
grep -Fq 'isDpfEnabled:true' "$lab_dir/configure-example.sh"
grep -Fq 'isDpfEnabled:false' "$lab_dir/configure-example.sh"
grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_DPF=true \' "$example_dir/enroll.sh"
grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \' \
  "$example_dir/enroll.sh"
grep -Fq 'for service_network in mybrsfc-dhcp mybrsfc-fmds; do' \
  "$example_dir/provision-dpf.sh"
grep -Fq -- '--type=merge -p '\''{"spec":{"resourceType":"veth"}}'\'' >/dev/null' \
  "$example_dir/provision-dpf.sh"
grep -Fq '.observedGeneration == $generation' \
  "$example_dir/provision-dpf.sh"
test "$(grep -Fc 'for number in 1 2 3; do' \
  "$example_dir/provision-dpf.sh")" -eq 2
behavioral_network_line=$(grep -Fn 'configure_behavioral_service_networks' \
  "$example_dir/provision-dpf.sh" | tail -1 | cut -d: -f1)
dpu_allocation_line=$(grep -Fn 'dpu=$(wait_for_object_name dpus' \
  "$example_dir/provision-dpf.sh" | cut -d: -f1)
node_wait_line=$(grep -Fn 'dpu_kube wait --for=condition=Ready' \
  "$example_dir/provision-dpf.sh" | cut -d: -f1)
test "$behavioral_network_line" -lt "$dpu_allocation_line"
test "$dpu_allocation_line" -lt "$node_wait_line"
if rg_matches -n \
    'skip-dpu-provisioning|host_kube patch dpu[[:space:]]|vm shell.*dpu|join-dpf-cluster|create-dpf-join-data|kubeadm join|ComputerSystem.Reset' \
    "$example_dir/provision-dpf.sh"; then
  printf 'DPF enrollment contains a host-driven DPU provisioning shortcut\n' >&2
  exit 1
fi
provision_lab_export_line=$(grep -Fn 'set -a' \
  "$example_dir/enroll.sh" | cut -d: -f1)
provision_lab_environment_line=$(grep -Fn '. /etc/vm/environment' \
  "$example_dir/enroll.sh" | cut -d: -f1)
provision_lab_unexport_line=$(grep -Fn 'set +a' \
  "$example_dir/enroll.sh" | cut -d: -f1)
provision_lab_line=$(grep -Fn 'exec /usr/share/nico-local/provision-lab.sh' \
  "$example_dir/enroll.sh" | cut -d: -f1)
expected_machine_line=$(grep -Fn '"$repo_root/library/nico/lab/configure-example.sh"' \
  "$example_dir/enroll.sh" | cut -d: -f1)
test "$provision_lab_export_line" -lt "$provision_lab_environment_line"
test "$provision_lab_environment_line" -lt "$provision_lab_unexport_line"
test "$provision_lab_unexport_line" -lt "$provision_lab_line"
test "$expected_machine_line" -lt "$provision_lab_export_line"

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
if grep -Fq 'NICO_DPU_AGENT_IMAGE:' "$example_dir/vm.yaml"; then
  printf 'the stack must let DPF inject the DPU agent image\n' >&2
  exit 1
fi
grep -Fq 'DPU_CONTROL_MODE:' "$example_dir/vm.yaml"
grep -Fq 'dpf)' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'NICO_DPF_REGISTRY:?NICO_DPF_REGISTRY is required in DPF mode' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq "config_path = '/etc/containerd/certs.d'" \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'NVUE_USERNAME "$NVUE_USERNAME"' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'NVUE_PASSWORD "$NVUE_PASSWORD"' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'systemctl is-active --quiet containerd.service' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'systemctl is-active --quiet nico-hardware-shim.service' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'systemctl is-active --quiet nico-local-dpf-provisioning-receiver.service' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'ip -4 -o address show dev oob_net0 scope global' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'source      = var.dpf_dpuagent_binary' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'source      = "nico-local-dpf-dpu-agent.conf"' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq -- '--skip-nvconfig' "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"
grep -Fq -- '--skip-kernel-cmd-line' \
  "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"
grep -Fq -- '--skip-reboot-method-discovery' \
  "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"
if grep -Fq -- '--skip-sysctl' "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"; then
  printf 'DPF DPU agent must own mandatory Kubernetes sysctl configuration\n' >&2
  exit 1
fi
if grep -Fq -- '--skip-kubelet' "$example_dir/dpu/nico-local-dpf-dpu-agent.conf"; then
  printf 'DPF DPU agent must own kubelet configuration and enrollment\n' >&2
  exit 1
fi
grep -Fq 'ensure_multus_crd' "$example_dir/provision-dpf.sh"
grep -Fq '"kind":"CustomResourceDefinition"' "$example_dir/provision-dpf.sh"
grep -Fq 'No tenant manifest is applied by the host.' \
  "$example_dir/provision-dpf.sh"
grep -Fq 'NICO_LOCAL_KUBERNETES_MINOR=v1.34' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'Metric=2048' "$example_dir/dpu/Image.pkr.hcl"
if grep -Fq 'command = ["test", "-f", "/run/vm-behavioral-dpu-ready"]' \
    "$example_dir/dpu/Image.pkr.hcl"; then
  printf 'DPU readiness must survive an ordinary restart that clears /run\n' >&2
  exit 1
fi
grep -Fq ': "$${NICO_DPU_AGENT_IMAGE:?NICO_DPU_AGENT_IMAGE is required in agent mode}"' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq '/api/v0/cloud-init/user-data' \
  "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'f /dev/mst/mt41692_pciconf0 0600 root root -' \
  "$repo_root/library/dpu/vm-nico-agent-filesystem.conf"
grep -Fq 'DPF_DPU_AGENT_UPSTREAM_TAG=v26.4.0' \
  "$example_dir/dpu/dpf-source.env"
grep -Fq 'sha256sum --check --status' \
  "$example_dir/dpu/build-dpf-agent.sh"
grep -Fq 'SkipNVConfig' "$example_dir/dpu/nico-local-qemu-dpuagent.patch"
grep -Fq '"$example_dir/dpu/build-dpf-agent.sh" "$dpf_dpuagent_binary"' \
  "$example_dir/prepare.sh"
grep -Fq 'PKR_VAR_dpf_dpuagent_binary=$dpf_dpuagent_binary' \
  "$example_dir/prepare.sh"
grep -Fq 'sudo /snap/bin/microk8s kubectl' "$example_dir/guest-kubectl.sh"
grep -Fq '/usr/local/libexec/nico-local-oci-append \' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/usr/local/bin/nico-local-tftpd"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/x86_64/$artifact"' \
  "$lab_dir/build-pxe-artifacts.sh"
grep -Fq '/forge-boot-artifacts/blobs/internal/x86_64/$artifact' \
  "$example_dir/verify.sh"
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
grep -Fq 'printf '\''%s\n'\'' "$dpu_sha" >"$dpu_dir/layer-sha256"' \
  "$lab_dir/publish-dpu-image.sh"
grep -Fq -- '--package=cloud-init' "$lab_dir/build-pxe-artifacts.sh"
grep -Fq 'environment_wait_seconds=120' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
grep -Fq 'if [ -f "$environment_file" ]; then' \
  "$lab_dir/boot-artifacts/disk-imaging.sh"
if rg_matches -n \
    'cloud-final.service|multi-user.target.wants/disk-imaging.service|system-preset' \
    "$lab_dir/build-pxe-artifacts.sh"; then
  printf 'NICo-local PXE build overrides NICo disk-imaging activation\n' >&2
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
grep -Fq '"$example_dir"/tests/*/test.sh' "$example_dir/test.sh"
grep -Fq 'bash "$focused_test"' "$example_dir/test.sh"
test "$(grep -Fc 'verify-dpf.sh"' "$example_dir/test.sh")" -eq 3
for retired_helper in \
  configure-vpc.sh \
  dpu-target/Image.pkr.hcl \
  pxe-boot-dpus.sh \
  refresh-bmcs.sh \
  refresh-dpu-shim.sh \
  verify-agents.sh \
  verify-vpc.sh; do
  if [ -e "$example_dir/$retired_helper" ]; then
    printf 'NICo-local retains an unused or obsolete helper %s\n' \
      "$retired_helper" >&2
    exit 1
  fi
done
grep -Fq 'Usable KVM is required for the default source-building workflow.' \
  "$example_dir/README.md"
grep -Fq 'the runtime uses KVM when available' "$example_dir/README.md"
for inventory in BMC_Firmware DPU_UEFI Bluefield_FW_ERoT DPU_NIC; do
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
  printf 'NICo-local DPF must delegate image reuse decisions to vm\n' >&2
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
test "$(cat "$values_test_dir/firmware-attempts")" = 25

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
NICO_PROVISIONING_MODE=pxe \
python3 "$nico_dir/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core-no-dpf.yaml" \
  registry.example.test/nico \
  test-tag \
  amd64
grep -Fq '#dpf# [dpf]' "$values_test_dir/nico-core-no-dpf.yaml"
if grep -Fq '      [dpf]' "$values_test_dir/nico-core-no-dpf.yaml"; then
  printf 'PXE provisioning mode unexpectedly enabled DPF in NICo Core values\n' >&2
  exit 1
fi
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
NICO_PROVISIONING_MODE=dpf \
python3 "$nico_dir/prepare-core-values.py" \
  "$test_dir/testdata/nico-core-blank.yaml" \
  "$values_test_dir/nico-core.yaml" \
  registry.example.test/nico \
  test-tag \
  amd64
for expected in \
  'imagePullSecrets: []' \
  'hostname: "nico-api.nico-local.test"' \
  'sitename = "nico-local-dns-lab"' \
  'allow_insecure_discovery = true' \
  'prefix = "172.20.49.0/24"' \
  'prefix = "172.20.50.0/24"' \
  'site_fabric_prefixes = ["172.20.120.0/24"]' \
  'metallb.universe.tf/loadBalancerIPs: "172.20.49.221"' \
  'metallb.universe.tf/loadBalancerIPs: "172.20.49.200"' \
  'nameservers: "172.20.49.206"' \
  'forward-addr: 9.9.9.9' \
  'repository: "registry.example.test/nico/nico-unbound"' \
  'tag: "test-tag"' \
  '[dpf]' \
  'dpu_agent_bootstrap_ca' \
  'source = "mounted"' \
  'object_kind = "secret"' \
  'name = "nico-local-site-root"' \
  '[dpf.services.dpu_agent]' \
  '[dpf.services.dhcp_server]' \
  '[dpf.services.fmds]' \
  '[dpf.services.otel]' \
  'helm_repo_url = "oci://192.168.49.250:32000/nico"' \
  'docker_repo_url = "192.168.49.250:32000/nico/forge-dpu-agent"' \
  'addresses: ["172.20.49.203", "172.20.49.204", "172.20.49.205"]'; do
  grep -Fq "$expected" "$values_test_dir/nico-core.yaml"
done
if grep -Fq '#dpf#' "$values_test_dir/nico-core.yaml"; then
  printf 'rendered NICo Core values retained disabled DPF markers\n' >&2
  exit 1
fi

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
VM_NICO_METALLB_TEMPLATE="$nico_dir/metallb-config.yaml" \
VM_NICO_MICROK8S_COMMAND="$topology_test_dir/microk8s" \
VM_NICO_SOURCE_DIR="$topology_test_dir/source" \
VM_NICO_TOPOLOGY_RUNTIME_DIR="$topology_test_dir/runtime" \
VM_NICO_IMAGE_REGISTRY_FILE="$topology_test_dir/image-registry" \
VM_NICO_IMAGE_TAG_FILE="$topology_test_dir/image-tag" \
VM_NICO_PROVISIONING_MODE_FILE="$topology_test_dir/provisioning-mode" \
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
grep -Fq \
  'kubectl get pod -n nico-system -l app.kubernetes.io/component=api,app.kubernetes.io/name=nico-api,pod-template-hash -o name' \
  "$topology_test_dir/microk8s.log"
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
