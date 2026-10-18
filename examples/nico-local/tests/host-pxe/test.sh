#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
host_recipe=$example_dir/host/build/Image.pkr.hcl
host_os_recipe=$example_dir/host-os/build/Image.pkr.hcl
host_datasource=$example_dir/host-os/build/91-nico-local-fmds.cfg
host_admin_network=$example_dir/host-os/build/05-nico-local-admin.network
dpu_target_recipe=$example_dir/dpu-target/build/Image.pkr.hcl
stack=$example_dir/vm.yaml

for recipe in "$host_recipe" "$dpu_target_recipe"; do
  grep -Fq 'source "file"' "$recipe"
  grep -Fq 'vm_boot_once  = "network"' "$recipe"
  if rg -n 'source "qemu"|vm_parent_url|provisioner "shell"|ssh_username[[:space:]]+=' "$recipe"; then
    echo "bare target recipe contains a preinstalled operating system path: $recipe" >&2
    exit 1
  fi
done

grep -Fq 'vm_from         = local.host_is_aarch64 ? "library/ubuntu-26.04-arm64:latest" : "library/ubuntu-26.04-amd64:latest"' "$host_os_recipe"
grep -Fq 'apt-get install -y --no-install-recommends curl frr netcat-openbsd' "$host_os_recipe"
grep -Fq 'cloud-init clean --logs' "$host_os_recipe"
grep -Fq 'source      = "91-nico-local-fmds.cfg"' "$host_os_recipe"
grep -Fq '/etc/cloud/cloud.cfg.d/91-nico-local-fmds.cfg' "$host_os_recipe"
grep -Fq 'source      = "05-nico-local-admin.network"' "$host_os_recipe"
grep -Fq '/etc/systemd/network/05-nico-local-admin.network' "$host_os_recipe"
grep -Fqx 'datasource_list: [ Ec2, None ]' "$host_datasource"
grep -Fq '      - http://169.254.169.254' "$host_datasource"
grep -Fq '    strict_id: false' "$host_datasource"
grep -Fqx 'MACAddress=02:00:00:01:00:02 02:00:00:02:00:02 02:00:00:03:00:02 02:00:00:04:00:02 02:00:00:05:00:02 02:00:00:06:00:02 02:00:00:07:00:02 02:00:00:08:00:02' \
  "$host_admin_network"
grep -Fqx 'RouteMetric=600' "$host_admin_network"
test "$(basename "$host_admin_network")" \< '10-netplan-runtime.network'
grep -Fq 'PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH"' "$example_dir/prepare.sh"
grep -Fq -- '-t nico-local-dpf/host-os "$example_dir/host-os/build"' "$example_dir/prepare.sh"
grep -Fq 'image export --flatten nico-local-dpf/host-os' "$example_dir/prepare.sh"
grep -Fq 'source      = "inputs/nico_local_host_image"' "$repo_root/library/nico/lab/build/Image.pkr.hcl"
grep -Fq 'source      = "inputs/nico_local_firmware_installer_binary"' "$repo_root/library/nico/lab/build/Image.pkr.hcl"
grep -Fq 'source      = "inputs/nico_local_installer_media_binary"' "$repo_root/library/nico/lab/build/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/nico-local-installer-media template' "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"
grep -Fq '"$asset_root/dpu-installer-template.img"' "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"
grep -Fq 'source      = "inputs/nico_local_host_firmware_installer_binary"' "$repo_root/library/nico/lab/build/Image.pkr.hcl"
grep -Fq '"$context_dir/aarch64/dpu-qcow-imager.efi"' \
  "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"
grep -Fq '"$context_dir/aarch64/qcow-imager.efi"' \
  "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"
grep -Fq 'exec /opt/forge/nico-local-host-firmware-installer' \
  "$repo_root/library/nico/lab/build/boot-artifacts/host-disk-imaging.sh"
grep -Fq 'selectionFromCommandLine(string(commandLine))' \
  "$example_dir/src/host-firmware-installer/main.go"
grep -Fq 'nicoHostDisk      = "/dev/sda"' \
  "$example_dir/src/host-firmware-installer/main.go"
grep -Fq '/usr/local/libexec/nico-local-configure-host-os' "$repo_root/library/nico/lab/build/finalize.sh"
grep -Fq '/usr/local/libexec/nico-local-configure-dpf-bfb' "$repo_root/library/nico/lab/build/finalize.sh"
grep -Fq 'rootFsLabel:"cloudimg-rootfs"' "$repo_root/library/nico/lab/build/configure-host-os.sh"
grep -Fq 'imageDisk:"/dev/sda"' "$repo_root/library/nico/lab/build/configure-host-os.sh"
grep -Fq 'image_disk=/dev/vda' "$repo_root/library/nico/lab/build/boot-artifacts/disk-imaging.sh"
grep -Fqx 'MACAddress=02:00:00:01:00:02 02:00:00:02:00:02 02:00:00:03:00:02 02:00:00:04:00:02 02:00:00:05:00:02 02:00:00:06:00:02 02:00:00:07:00:02 02:00:00:08:00:02 02:00:00:01:00:03 02:00:00:02:00:03 02:00:00:03:00:03 02:00:00:04:00:03 02:00:00:05:00:03 02:00:00:06:00:03 02:00:00:07:00:03 02:00:00:08:00:03' \
  "$repo_root/library/nico/lab/build/boot-artifacts/dhcp.network"
grep -Fq 'userData:$user_data' "$repo_root/library/nico/lab/build/configure-host-os.sh"
grep -Fq 'imageBasedOperatingSystem":true' "$repo_root/library/nico/lab/build/configure-host-os.sh"
grep -Fq 'host_destination=$artifact_root/host-image' "$repo_root/library/nico/lab/build/k8s/pxe-dpf-patch.json"
grep -Fq 'dpu_destination=$artifact_root/dpu-image' "$repo_root/library/nico/lab/build/k8s/pxe-dpf-patch.json"
grep -Fq 'dpu-qcow-imager.efi' "$repo_root/library/nico/lab/build/k8s/pxe-dpf-patch.json"

test "$(grep -Ec '^[[:space:]]+(image|tag): nico-local-dpf/host$' "$stack")" -eq 2
test "$(grep -Fc 'image: nico-local-dpf/dpu-target' "$stack")" -eq 2
test "$(grep -Fc 'image: nico-local-dpf/dpu-os' "$stack")" -eq 0
grep -Fq 'NICO_LOCAL_PXE_ADMIN_ORIGIN:' "$stack"
grep -Fq 'NICO_LOCAL_PXE_BMC_BOOT_URL:' "$stack"
grep -Fq 'aarch64/scout.efi' "$stack"
grep -Fq 'aarch64/ipxe.efi' "$example_dir/src/dhcp-relay/main.go"
if rg -n 'dpu-qcow-imager|scout\.efi|modeledDPUs|addDPUInstallerBoot|NICO_LOCAL_PXE_BMC_BOOT_URL' \
    "$example_dir/src/dhcp-relay/main.go" \
    "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"; then
  echo 'DPF relay retains local DPU installer or OS selection' >&2
  exit 1
fi
grep -A1 -Fq 'name: NICO_LOCAL_HOST_LEASES
              value: "@NICO_LOCAL_HOST_LEASES@"' \
  "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"
grep -A1 -Fq 'name: NICO_SITE_UNBOUND_VIP
              value: "@NICO_SITE_UNBOUND_VIP@"' \
  "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"
grep -Fq 'printf 1 >/proc/sys/net/ipv4/ip_forward' \
  "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"
if rg -n 'name: NICO_LOCAL_RELAY_(ADMIN_IP|BMC_IP|CLIENT_INTERFACES)' \
    "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"; then
  echo 'DPF relay duplicates addresses or interface names already supplied by its network attachments' >&2
  exit 1
fi
if rg -n 'firmwareFallbackDelay|host-qcow-imager|NICO_LOCAL_ARM_HOST_INSTALLER' \
    "$example_dir/src/dhcp-relay" \
    "$repo_root/library/nico/lab/build/k8s/dhcp-relay-dpf.yaml"; then
  echo 'DPF host DHCP retains the timed installer fallback' >&2
  exit 1
fi
grep -Fq 'EMBED=/work/ipxe/local/embed.ipxe' \
  "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"
grep -Fq "'/api/v0/pxe/boot?buildarch='" "$example_dir/verify-arm-ipxe.sh"
grep -Fq 'VM_BIN="$VM_BIN" "$example_dir/verify-arm-ipxe.sh"' \
  "$example_dir/verify-tenant.sh"

for stale in \
  first-boot.sh interface-discovery.sh restore-ready.sh stage-pxe-boot.sh \
  vm-nico-local-host-ready.service; do
  test ! -e "$example_dir/host/build/$stale"
done

grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_DPF=true' "$example_dir/enroll.sh"
if rg -n 'vm shell|provision-lab|attach-nico|kubectl' "$example_dir/enroll.sh"; then
  echo 'public enrollment helper contains a guest or private control path' >&2
  exit 1
fi

if rg -n 'vm shell|guest-kubectl|kubectl' "$example_dir/get-token.sh"; then
  echo 'token helper bypasses the published Keycloak endpoint' >&2
  exit 1
fi
grep -Fq 'http://127.0.0.1:18082' "$example_dir/get-token.sh"
grep -Fq '"$example_dir/configure-tenant.sh"' "$example_dir/run.sh"
grep -Fq 'operatingSystemId: $os' "$repo_root/library/nico/lab/build/configure-vpc.sh"
grep -Fq 'phoneHomeEnabled: true' "$repo_root/library/nico/lab/build/configure-vpc.sh"
if rg -n 'ipxeScript|rest DELETE|release_current_instance' \
    "$repo_root/library/nico/lab/build/configure-vpc.sh"; then
  echo 'initial tenant provisioning retains a fake or destructive lifecycle shortcut' >&2
  exit 1
fi
grep -Fq 'curl --fail --silent --show-error --retry 20' "$example_dir/verify-tenant.sh"
grep -Fq 'nc -N -l 18080' "$example_dir/verify-tenant.sh"

echo 'NICo-local DPF host and DPU targets begin empty and enter production provisioning flows.'
