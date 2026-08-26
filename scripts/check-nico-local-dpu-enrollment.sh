#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly EXAMPLE_DIR="$REPOSITORY_DIR/examples/nico-local"
readonly IMAGE="$EXAMPLE_DIR/dpu/Image.pkr.hcl"
readonly DPU_LIBRARY_DIR="$REPOSITORY_DIR/library/dpu"
readonly DPU_LIBRARY_IMAGE="$DPU_LIBRARY_DIR/Image.pkr.hcl"
readonly AGENT_SERVICE="$DPU_LIBRARY_DIR/vm-nico-dpu-agent.service"
readonly RUNNER="$EXAMPLE_DIR/run.sh"
readonly BUILDER="$EXAMPLE_DIR/build-arm64-nico.sh"
readonly PXE_ARTIFACT_BUILDER="$EXAMPLE_DIR/build-pxe-artifacts.sh"
readonly PXE_ARTIFACT_IMAGE="$EXAMPLE_DIR/boot-artifacts/Dockerfile"
readonly REFRESH="$EXAMPLE_DIR/refresh-dpu-shim.sh"
readonly VERIFY="$EXAMPLE_DIR/verify-agents.sh"
readonly PXE_BOOT="$EXAMPLE_DIR/pxe-boot-dpus.sh"
readonly POWER_CONTROLLER="$EXAMPLE_DIR/start-power-controller.sh"
readonly ATTACH="$EXAMPLE_DIR/attach-nico.sh"
readonly DETACH="$EXAMPLE_DIR/detach-nico.sh"
readonly ENVIRONMENT_VERIFY="$EXAMPLE_DIR/verify.sh"
readonly DHCP_RELAY="$EXAMPLE_DIR/k8s/dhcp-relay.yaml"
readonly IMAGER_NETWORK="$EXAMPLE_DIR/boot-artifacts/dhcp.network"
readonly INTERFACE_DISCOVERY="$EXAMPLE_DIR/dpu/interface-discovery.sh"
readonly MACHINE_INTERFACE_ID="$EXAMPLE_DIR/dpu/machine-interface-id.sh"
readonly DPU_SHIM_DIR="$REPOSITORY_DIR/library/dpu/shims"
readonly DPU_SHIM_BUILD="$DPU_SHIM_DIR/build-arm64.sh"
readonly NVUE_SHIM_MAIN="$DPU_SHIM_DIR/nvue/cmd/nico-hardware-shim/main.go"
readonly NVUE_SHIM_SERVICE="$DPU_SHIM_DIR/nvue/nico-hardware-shim.service"
readonly FLINT_SHIM_MAIN="$DPU_SHIM_DIR/flint/cmd/nico-flint/main.go"

require_text() {
  local file=$1
  local expected=$2
  if ! grep -F -- "$expected" "$file" >/dev/null; then
    printf 'NICo local DPU workflow is missing %s in %s.\n' "$expected" "$file" >&2
    return 1
  fi
}

reject_text() {
  local file=$1
  local retired=$2
  if grep -F -- "$retired" "$file" >/dev/null; then
    printf 'NICo local DPU workflow still references retired component %s in %s.\n' \
      "$retired" "$file" >&2
    return 1
  fi
}

for expected in \
  'init-container' \
  '--bootstrap-ca-source=mounted' \
  '/opt/forge/forge_root.pem:/var/run/secrets/nico-bootstrap-ca/ca.pem:ro' \
  '/data:/data:Z' \
  '/sys:/sys' \
  '/dev:/dev' \
  '/usr/local/bin/flint:/usr/local/bin/flint:ro'; do
  require_text "$AGENT_SERVICE" "$expected"
done

for expected in \
  'variable "nico_forge_root_ca"' \
  'cat >/opt/forge/config.toml' \
  'is-fake-dpu = false' \
  'source      = var.nico_forge_root_ca' \
  'sudo install -m 0644 /tmp/forge_root.pem /opt/forge/forge_root.pem'; do
  require_text "$IMAGE" "$expected"
done

for expected in \
  '-n cert-manager get secret site-root' \
  'go-template={{index .data "tls.crt" | base64decode}}' \
  'openssl x509 -in "$site_root_tmp" -checkend 0 -noout' \
  'image build -t library/ubuntu-26.04-arm64' \
  'image build -t library/dpu' \
  'export PKR_VAR_nico_forge_root_ca="$site_root"'; do
  require_text "$RUNNER" "$expected"
done
reject_text "$RUNNER" 'NICO_HARDWARE_SHIM_SOURCE'

for file in "$DPU_SHIM_BUILD" "$NVUE_SHIM_MAIN" "$NVUE_SHIM_SERVICE" "$FLINT_SHIM_MAIN"; do
  if [[ ! -f "$file" ]]; then
    printf 'NICo local DPU workflow is missing in-tree shim component %s.\n' "$file" >&2
    exit 1
  fi
done
require_text "$DPU_SHIM_BUILD" 'shims/nvue/cmd/nico-hardware-shim'
require_text "$DPU_SHIM_BUILD" 'shims/flint/cmd/nico-flint'
require_text "$REFRESH" 'shim_source=$repo_root/library/dpu/shims'
require_text "$REFRESH" 'agent_service_source=$repo_root/library/dpu'
reject_text "$REFRESH" 'NICO_HARDWARE_SHIM_SOURCE'
require_text "$IMAGE" 'vm_from = "library/dpu"'
require_text "$IMAGE" 'iso_url              = var.vm_parent_url'
require_text "$DPU_LIBRARY_IMAGE" 'source      = "output/shims/nico-hardware-shim"'
require_text "$DPU_LIBRARY_IMAGE" 'source      = "output/shims/nico-flint"'
require_text "$DPU_LIBRARY_IMAGE" 'source      = "vm-nico-dpu-agent.service"'
require_text "$DPU_LIBRARY_IMAGE" 'source      = "vm-nico-dhcp-server.service"'
reject_text "$IMAGE" 'nico_hardware_shim_binary'
reject_text "$IMAGE" 'nico_flint_binary'

for file in "$IMAGE" "$AGENT_SERVICE" "$RUNNER" "$BUILDER"; do
  for retired in \
    nico-dpu-bootstrap \
    nico_dpu_bootstrap \
    forge-scout \
    vm-nico-scout \
    nico_scout_binary; do
    reject_text "$file" "$retired"
  done
done

if [[ -e "$EXAMPLE_DIR/dpu/vm-nico-scout.service" ]]; then
  printf 'NICo local still packages the retired standalone Scout service.\n' >&2
  exit 1
fi

for guard in nico-dpu-bootstrap forge-scout vm-nico-scout.service; do
  require_text "$REFRESH" "$guard"
  require_text "$VERIFY" "$guard"
done

require_text "$DHCP_RELAY" \
  'socket.gethostbyname("nico-dhcp.nico-system.svc.cluster.local.")'
reject_text "$DHCP_RELAY" \
  'socket.gethostbyname("nico-dhcp.nico-system.svc.cluster.local")'

require_text "$ATTACH" '"192.168.49.231/24","192.168.49.201/32"'
require_text "$ATTACH" '-p '\''{"spec":{"type":"ClusterIP"}}'\'''
require_text "$ATTACH" 'apply --server-side --field-manager=nico-local --force-conflicts'
require_text "$ATTACH" '"mountPath":"/aarch64/autoexec.ipxe","$patch":"delete"'
require_text "$ATTACH" 'configmap/nico-local-pxe-autoexec'
reject_text "$ATTACH" '--from-file="autoexec.ipxe='
require_text "$DETACH" '-p '\''{"spec":{"type":"LoadBalancer"}}'\'''
require_text "$ENVIRONMENT_VERIFY" 'nico-pxe bmcadmin 192.168.49.201'
require_text "$DHCP_RELAY" 'PXE_TFTP_BOOT_FILE = b"scout.efi"'
reject_text "$DHCP_RELAY" 'PXE_TFTP_BOOT_FILE = b"ipxe.efi"'
reject_text "$BUILDER" 'bin-arm64-efi/ipxe.efi'
reject_text "$BUILDER" 'boot-artifacts/arm64.ipxe'
reject_text "$BUILDER" 'nico-local-disk-imaging.service'
require_text "$PXE_ARTIFACT_BUILDER" 'image export'
require_text "$PXE_ARTIFACT_BUILDER" 'NICO_LOCAL_DPU_OS_IMAGE'
require_text "$PXE_ARTIFACT_BUILDER" 'dpu-image/layers/$dpu_digest/disk.qcow2'
reject_text "$PXE_ARTIFACT_BUILDER" 'NICO_LOCAL_DPU_OS_PATH'
require_text "$PXE_ARTIFACT_IMAGE" 'COPY dpu-image /dpu-image'
require_text "$EXAMPLE_DIR/k8s/pxe-patch.json" 'cp -a /dpu-image/.'
require_text "$ENVIRONMENT_VERIFY" 'dpu_root=/forge-boot-artifacts/blobs/internal/dpu-image'
require_text "$IMAGER_NETWORK" \
  'MACAddress=02:00:00:01:00:03 02:00:00:02:00:03 02:00:00:03:00:03'
require_text "$PXE_BOOT" 'wanted["nico-local-dpu-bmc-" number] = 1'
require_text "$PXE_BOOT" 'nico-local-dpu-bmc-%s:'
require_text "$POWER_CONTROLLER" \
  '"$VM_BIN" --state-dir "$STATE_DIR" list -q >/dev/null 2>&1'

require_text "$IMAGE" '. /usr/local/libexec/vm-interface-discovery'
require_text "$IMAGE" \
  'sudo install -m 0644 /tmp/vm-interface-discovery /usr/local/libexec/vm-interface-discovery'
require_text "$IMAGE" $'printf \'%s=%s\\n\' "$name" "$value"'
reject_text "$IMAGE" $'printf \'%s=%s\\\\n\' "$name" "$value"'
require_text "$IMAGE" '>/dev/console'
reject_text "$IMAGE" '>/dev/ttyS0'
require_text "$IMAGE" '. /usr/local/libexec/vm-machine-interface-id'
require_text "$IMAGE" 'interface-id = "$DPU_MACHINE_INTERFACE_ID"'
require_text "$IMAGE" \
  'sudo install -m 0644 /tmp/vm-machine-interface-id /usr/local/libexec/vm-machine-interface-id'

readonly EXPECTED_MACHINE_INTERFACE_ID=09e956ad-af6c-4852-8e84-311fcbd6ae21
# shellcheck source=../examples/nico-local/dpu/machine-interface-id.sh
source "$MACHINE_INTERFACE_ID"
machine_interface_id=$(cat <<EOF | nico_machine_interface_id_from_user_data
run-scout --machine-interface-id=$EXPECTED_MACHINE_INTERFACE_ID --mode=standalone
report-error --machine-interface-id=$EXPECTED_MACHINE_INTERFACE_ID
EOF
)
if [[ $machine_interface_id != "$EXPECTED_MACHINE_INTERFACE_ID" ]]; then
  printf 'NICo local did not extract the machine interface ID from NICo cloud-init data.\n' >&2
  exit 1
fi
if printf '%s\n' 'cloud-init without an interface identity' |
  nico_machine_interface_id_from_user_data >/dev/null 2>&1; then
  printf 'NICo local accepted cloud-init data without a machine interface ID.\n' >&2
  exit 1
fi
if printf '%s\n' \
  "--machine-interface-id=$EXPECTED_MACHINE_INTERFACE_ID" \
  '--machine-interface-id=11111111-1111-1111-1111-111111111111' |
  nico_machine_interface_id_from_user_data >/dev/null 2>&1; then
  printf 'NICo local accepted conflicting machine interface IDs.\n' >&2
  exit 1
fi

interface_fixture=$(mktemp -d)
trap 'rm -rf -- "$interface_fixture"' EXIT
mkdir -p \
  "$interface_fixture/class/net/enp0s3" \
  "$interface_fixture/devices/pci0000:00/0000:00:03.0/virtio2"
ln -s \
  "$interface_fixture/devices/pci0000:00/0000:00:03.0/virtio2" \
  "$interface_fixture/class/net/enp0s3/device"
# shellcheck source=../examples/nico-local/dpu/interface-discovery.sh
source "$INTERFACE_DISCOVERY"
VM_SYS_CLASS_NET_DIR="$interface_fixture/class/net"
if [[ $(interface_for_pci_slot 00:03.0) != enp0s3 ]]; then
  printf 'NICo local cannot discover a virtio-net interface beneath its PCI device.\n' >&2
  exit 1
fi
if interface_for_pci_slot 00:04.0 >/dev/null; then
  printf 'NICo local matched a network interface from the wrong PCI slot.\n' >&2
  exit 1
fi

if [[ -e "$EXAMPLE_DIR/boot-artifacts/nico-local-disk-imaging.service" ]]; then
  printf 'NICo local still installs a duplicate qcow-imager systemd unit.\n' >&2
  exit 1
fi

for file in \
  "$IMAGE" \
  "$AGENT_SERVICE" \
  "$DPU_LIBRARY_DIR/vm-nico-dhcp-server.service" \
  "$DPU_LIBRARY_DIR/vm-nico-agent-filesystem.conf"; do
  reject_text "$file" '/var/lib/nico-hardware-shim/hbn'
done

printf 'NICo local uses the real DPU agent init-container enrollment workflow.\n'
