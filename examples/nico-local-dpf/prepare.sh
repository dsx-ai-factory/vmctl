#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
source "$repo_root/library/bmc/bmc-mock/source.env"
source "$example_dir/host-platform.sh"
nico_local_select_host_platform
default_nico_version=$BMC_MOCK_UPSTREAM_COMMIT
if [[ "$#" -eq 1 ]]; then
  nico_version=$1
elif [[ -n ${NICO_VERSION+x} ]]; then
  nico_version=$NICO_VERSION
else
  nico_version=$default_nico_version
fi
VM_BIN=${VM_BIN:-$(command -v vm || true)}

case "$NICO_LOCAL_IMAGE_ARCH" in
  amd64)
    nico_deps_build=$repo_root/library/nico/deps/build
    nico_images_build=$repo_root/library/nico/images/build
    nico_control_plane_build=$repo_root/library/nico/control-plane/build
    bmc_build=$repo_root/library/bmc/build
    ;;
  arm64)
    nico_deps_build=$repo_root/library/nico/deps-arm64/build
    nico_images_build=$repo_root/library/nico/images-arm64/build
    nico_control_plane_build=$repo_root/library/nico/control-plane-dpf-arm64/build
    bmc_build=$repo_root/library/bmc/arm64/build
    ;;
esac

build_native_image() {
  PKR_VAR_vm_accelerator=kvm PKR_VAR_vm_cpu_model=host \
    "$VM_BIN" image build "$@"
}

build_arm_image() {
  if [[ "$NICO_LOCAL_IMAGE_ARCH" == arm64 ]]; then
    build_native_image "$@"
  else
    "$VM_BIN" image build "$@"
  fi
}

case "$nico_version" in
  [A-Za-z0-9]*) ;;
  *) echo "NICo version must be a tag name or full lowercase commit SHA" >&2; exit 2 ;;
esac
case "$nico_version" in
  *[!A-Za-z0-9._-]*|*..*|*.lock|*.)
    echo "NICo version must be a tag name or full lowercase commit SHA" >&2
    exit 2
    ;;
esac
if [[ ${#nico_version} -gt 128 ]]; then
  echo "NICo version must be a tag name or full lowercase commit SHA" >&2
  exit 2
fi
[[ -n "$VM_BIN" && -x "$VM_BIN" ]] || {
  echo "installed vm is unavailable in PATH" >&2
  exit 1
}
[[ -r "$NICO_LOCAL_HOST_FIRMWARE" ]] || {
  echo "NICo-local DPF host firmware is unavailable: $NICO_LOCAL_HOST_FIRMWARE" >&2
  exit 1
}
install -d -m 0755 "$example_dir/host/output"
ln -sfn -- "$NICO_LOCAL_HOST_FIRMWARE" \
  "$example_dir/host/output/host-firmware.fd"

daemon_state=$(systemctl --user show vm-daemon.service \
  -p MainPID -p ExecStart --no-pager) || {
  echo "vm-daemon.service status is unavailable" >&2
  exit 1
}
daemon_pid=$(sed -n 's/^MainPID=//p' <<<"$daemon_state")
daemon_executable=$(sed -n 's/^ExecStart={ path=\([^ ;]*\).*$/\1/p' <<<"$daemon_state")
daemon_tree_runs_client() {
  local target current executable children child
  target=$(readlink -f -- "$VM_BIN") || return 1
  local -a pending=("$daemon_pid")
  local -A visited=()
  while [[ ${#pending[@]} -gt 0 ]]; do
    current=${pending[0]}
    pending=("${pending[@]:1}")
    [[ $current =~ ^[1-9][0-9]*$ && -z ${visited[$current]+x} ]] || continue
    visited[$current]=true
    executable=$(readlink -f -- "/proc/$current/exe" 2>/dev/null || true)
    [[ "$executable" != "$target" ]] || return 0
    if [[ -r "/proc/$current/task/$current/children" ]]; then
      children=$(<"/proc/$current/task/$current/children")
      for child in $children; do
        pending+=("$child")
      done
    fi
  done
  return 1
}
if [[ ! "$daemon_pid" =~ ^[1-9][0-9]*$ ]] ||
  [[ -z "$daemon_executable" ]] ||
  ! daemon_tree_runs_client ||
  ! "$VM_BIN" ps -q >/dev/null 2>&1; then
  echo "vm-daemon.service is not ready for the selected vm executable" >&2
  echo "  client executable: $VM_BIN" >&2
  echo "  daemon executable: ${daemon_executable:-unavailable}" >&2
  echo "hint: start the matching user daemon before running this example" >&2
  exit 1
fi

VM_BIN="$VM_BIN" bash "$example_dir/check-native-stack.sh" true

build_images() {
  "$repo_root/scripts/require-library-kvm.sh"

  input_dir=${NICO_LOCAL_INPUT_DIR:-}
  remove_input_dir=false
  if [[ -z "$input_dir" ]]; then
    input_dir=$(mktemp -d)
    remove_input_dir=true
  else
    install -d -m 0700 "$input_dir"
  fi
  scout_binary=$(mktemp "$input_dir/.forge-scout.XXXXXX")
  nico_revision_file=$(mktemp "$input_dir/.nico-revision.XXXXXX")
  bmc_proxy_binary=$(mktemp "$input_dir/.bmc-proxy.XXXXXX")
  dhcp_relay_binary=$(mktemp "$input_dir/.dhcp-relay.XXXXXX")
  registry_proxy_binary=$(mktemp "$input_dir/.registry-proxy.XXXXXX")
  flint_binary=$(mktemp "$input_dir/.flint.XXXXXX")
  devlink_binary=$(mktemp "$input_dir/.devlink.XXXXXX")
  firmware_media_binary=$(mktemp "$input_dir/.firmware-media.XXXXXX")
  firmware_installer_binary=$(mktemp "$input_dir/.firmware-installer.XXXXXX")
  host_firmware_installer_binary=$(mktemp "$input_dir/.host-firmware-installer.XXXXXX")
  hardware_init_binary=$(mktemp "$input_dir/.hardware-init.XXXXXX")
  host_link_binary=$(mktemp "$input_dir/.host-link.XXXXXX")
  tenant_bgp_binary=$(mktemp "$input_dir/.tenant-bgp.XXXXXX")
  mlxconfig_binary=$(mktemp "$input_dir/.mlxconfig.XXXXXX")
  mlxdevm_binary=$(mktemp "$input_dir/.mlxdevm.XXXXXX")
  mlxfwreset_binary=$(mktemp "$input_dir/.mlxfwreset.XXXXXX")
  mlnx_sf_binary=$(mktemp "$input_dir/.mlnx-sf.XXXXXX")
  mlxprivhost_binary=$(mktemp "$input_dir/.mlxprivhost.XXXXXX")
  nvue_binary=$(mktemp "$input_dir/.nico-hardware-shim.XXXXXX")
  hbn_ip_binary=$(mktemp "$input_dir/.hbn-ip.XXXXXX")
  platform_detect_binary=$(mktemp "$input_dir/.platform-detect.XXXXXX")
  image_archive_dir=$(mktemp -d "$input_dir/.image-archives.XXXXXX")
  dpu_image_archive=$image_archive_dir/dpu-image.vmi
  host_image_archive=$image_archive_dir/host-image.vmi
  cleanup_build_inputs() {
    for input_path in \
      "$scout_binary" \
      "$nico_revision_file" \
      "$bmc_proxy_binary" \
      "$dhcp_relay_binary" \
      "$registry_proxy_binary" \
      "$flint_binary" \
      "$devlink_binary" \
      "$firmware_media_binary" \
      "$firmware_installer_binary" \
      "$host_firmware_installer_binary" \
      "$hardware_init_binary" \
      "$host_link_binary" \
      "$tenant_bgp_binary" \
      "$mlxconfig_binary" \
      "$mlxdevm_binary" \
      "$mlxfwreset_binary" \
      "$mlnx_sf_binary" \
      "$mlxprivhost_binary" \
      "$nvue_binary" \
      "$hbn_ip_binary" \
      "$platform_detect_binary" \
      "$dpu_image_archive" \
      "$host_image_archive"; do
      case "$input_path" in
        "$input_dir"/.forge-scout.*|\
        "$input_dir"/.nico-revision.*|\
        "$input_dir"/.bmc-proxy.*|\
        "$input_dir"/.dhcp-relay.*|\
        "$input_dir"/.registry-proxy.*|\
        "$input_dir"/.flint.*|\
        "$input_dir"/.devlink.*|\
        "$input_dir"/.firmware-media.*|\
        "$input_dir"/.firmware-installer.*|\
        "$input_dir"/.host-firmware-installer.*|\
        "$input_dir"/.hardware-init.*|\
        "$input_dir"/.host-link.*|\
        "$input_dir"/.tenant-bgp.*|\
        "$input_dir"/.mlxconfig.*|\
        "$input_dir"/.mlxdevm.*|\
        "$input_dir"/.mlxfwreset.*|\
        "$input_dir"/.mlnx-sf.*|\
        "$input_dir"/.mlxprivhost.*|\
        "$input_dir"/.nico-hardware-shim.*|\
        "$input_dir"/.hbn-ip.*|\
        "$input_dir"/.platform-detect.*|\
        "$input_dir"/.image-archives.*/dpu-image.vmi|\
        "$input_dir"/.image-archives.*/host-image.vmi)
          rm -f -- "$input_path" ||
            echo "warning: failed to remove temporary NICo DPF input: $input_path" >&2
          ;;
        *) echo "refusing unsafe NICo input cleanup: $input_path" >&2 ;;
      esac
    done
    case "$image_archive_dir" in
      "$input_dir"/.image-archives.*)
        rmdir -- "$image_archive_dir" ||
          echo "warning: failed to remove temporary NICo DPF archive directory: $image_archive_dir" >&2
        ;;
      *) echo "refusing unsafe NICo archive cleanup: $image_archive_dir" >&2 ;;
    esac
    if [[ "$remove_input_dir" == true ]]; then
      rmdir -- "$input_dir" ||
        echo "warning: failed to remove temporary NICo input directory: $input_dir" >&2
    fi
  }
  cleanup_build_failure() {
    command_status=$?
    trap - EXIT HUP INT TERM
    cleanup_build_inputs
    exit "$command_status"
  }
  trap cleanup_build_failure EXIT HUP INT TERM

  cargo_home=${NICO_LOCAL_CARGO_HOME:-${XDG_CACHE_HOME:-$HOME/.cache}/vmctl/nico-local-dpf/cargo}
  install -d -m 0755 "$cargo_home"
  [[ -w "$cargo_home" ]] || {
    echo "NICo-local Cargo cache is not writable: $cargo_home" >&2
    exit 1
  }
  CARGO_HOME="$cargo_home" "$repo_root/library/nico/build-scout.sh" \
    "$nico_version" "$scout_binary" "$nico_revision_file"
  nico_revision=$(<"$nico_revision_file")
  [[ $nico_revision =~ ^[0-9a-f]{40}$ ]] || {
    echo "resolved NICo revision is invalid" >&2
    exit 1
  }

  build_native_image \
    -t "library/ubuntu-26.04-${NICO_LOCAL_IMAGE_ARCH}:latest" \
    "$repo_root/library/roots/ubuntu-26.04-${NICO_LOCAL_IMAGE_ARCH}/build"
  build_native_image \
    -t "library/tor-${NICO_LOCAL_IMAGE_ARCH}:latest" \
    "$repo_root/library/network/tor/${NICO_LOCAL_IMAGE_ARCH}/build"
  PKR_VAR_nico_fabric_arch="$NICO_LOCAL_HOST_ARCH" build_native_image \
    -t nico-local-dpf/fabric:latest "$example_dir/fabric"
  build_native_image \
    -t "library/nico-deps-${NICO_LOCAL_IMAGE_ARCH}:latest" "$nico_deps_build"
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -trimpath -o "$flint_binary" "$example_dir/src/flint"
  PKR_VAR_nico_version="$nico_revision" \
    PKR_VAR_nico_local_flint_binary="$flint_binary" \
    PKR_VAR_vm_accelerator=kvm PKR_VAR_vm_cpu_model=host \
    "$VM_BIN" image build \
      -t "library/nico-images-${NICO_LOCAL_IMAGE_ARCH}:latest" "$nico_images_build"
  build_native_image \
    -t "library/nico-dpf-${NICO_LOCAL_IMAGE_ARCH}:latest" \
    "$nico_control_plane_build"
  GOOS=linux GOARCH="$NICO_LOCAL_IMAGE_ARCH" CGO_ENABLED=0 \
    go build -trimpath -o "$tenant_bgp_binary" \
      "$example_dir/src/tenant-bgp"
  PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \
    PKR_VAR_nico_local_tenant_bgp_binary="$tenant_bgp_binary" \
    build_native_image \
      -t nico-local-dpf/host-os "$example_dir/host-os"

  export PKR_VAR_nico_scout_binary=$scout_binary
  for hardware_command in \
    devlink firmware-media hardware-init host-link mlxconfig mlxdevm mlxfwreset mlnx-sf mlxprivhost platform-detect; do
    output_variable=${hardware_command//-/_}_binary
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
      go build -trimpath -o "${!output_variable}" \
        "$example_dir/src/$hardware_command"
  done
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -trimpath -o "$nvue_binary" \
      "$example_dir/src/nico-hardware-shim"
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -buildvcs=false -trimpath -o "$hbn_ip_binary" \
      "$example_dir/src/hbn-ip"
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -trimpath -o "$firmware_installer_binary" \
      "$example_dir/src/firmware-installer"
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -trimpath -o "$host_firmware_installer_binary" \
      "$example_dir/src/host-firmware-installer"
  export \
    PKR_VAR_nico_local_devlink_binary=$devlink_binary \
    PKR_VAR_nico_local_firmware_media_binary=$firmware_media_binary \
    PKR_VAR_nico_local_hardware_init_binary=$hardware_init_binary \
    PKR_VAR_nico_local_host_link_binary=$host_link_binary \
    PKR_VAR_nico_local_mlxconfig_binary=$mlxconfig_binary \
    PKR_VAR_nico_local_mlxdevm_binary=$mlxdevm_binary \
    PKR_VAR_nico_local_mlxfwreset_binary=$mlxfwreset_binary \
    PKR_VAR_nico_local_mlnx_sf_binary=$mlnx_sf_binary \
    PKR_VAR_nico_local_mlxprivhost_binary=$mlxprivhost_binary \
    PKR_VAR_nico_local_nvue_binary=$nvue_binary \
    PKR_VAR_nico_local_hbn_ip_binary=$hbn_ip_binary \
    PKR_VAR_nico_local_platform_detect_binary=$platform_detect_binary
  "$repo_root/library/bmc/build-inputs.sh" "$NICO_LOCAL_IMAGE_ARCH"
  build_native_image \
    -t "library/bmc-${NICO_LOCAL_IMAGE_ARCH}:latest" "$bmc_build"
  if [[ "$NICO_LOCAL_IMAGE_ARCH" != arm64 ]]; then
    "$VM_BIN" image build \
      -t library/ubuntu-26.04-arm64:latest \
      "$repo_root/library/roots/ubuntu-26.04-arm64/build"
  fi
  "$repo_root/library/dpu/build-inputs.sh"
  build_arm_image \
    -t library/dpu:latest "$repo_root/library/dpu/build"
  build_arm_image \
    -t nico-local-dpf/dpu-os "$example_dir/dpu"
  "$VM_BIN" image export --flatten nico-local-dpf/dpu-os \
    --output "$dpu_image_archive"
  "$VM_BIN" image export --flatten nico-local-dpf/host-os \
    --output "$host_image_archive"
  build_arm_image \
    -t nico-local-dpf/dpu-target "$example_dir/dpu-target"
  GOOS=linux GOARCH="$NICO_LOCAL_IMAGE_ARCH" CGO_ENABLED=0 \
    go build -trimpath -o "$bmc_proxy_binary" \
      "$example_dir/src/bmc-proxy"
  GOOS=linux GOARCH="$NICO_LOCAL_IMAGE_ARCH" CGO_ENABLED=0 \
    go build -trimpath -o "$dhcp_relay_binary" \
      "$example_dir/src/dhcp-relay"
  GOOS=linux GOARCH="$NICO_LOCAL_IMAGE_ARCH" CGO_ENABLED=0 \
    go build -trimpath -o "$registry_proxy_binary" \
      "$example_dir/src/registry-proxy"
  PKR_VAR_nico_control_plane_arch="$NICO_LOCAL_HOST_ARCH" \
    PKR_VAR_nico_control_plane_contract=dpf \
    PKR_VAR_nico_build_cpus=16 PKR_VAR_nico_build_memory_mib=24576 \
    PKR_VAR_nico_local_bmc_proxy_binary="$bmc_proxy_binary" \
    PKR_VAR_nico_local_dhcp_relay_binary="$dhcp_relay_binary" \
    PKR_VAR_nico_local_registry_proxy_binary="$registry_proxy_binary" \
    PKR_VAR_nico_local_firmware_installer_binary="$firmware_installer_binary" \
    PKR_VAR_nico_local_host_firmware_installer_binary="$host_firmware_installer_binary" \
    PKR_VAR_nico_local_dpu_image="$dpu_image_archive" \
    PKR_VAR_nico_local_host_image="$host_image_archive" \
    build_native_image \
      -t nico-local-dpf/control-plane:latest "$repo_root/library/nico/lab"
  PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \
    PKR_VAR_nico_bmc_arch="$NICO_LOCAL_HOST_ARCH" \
    "$VM_BIN" stack build -f "$example_dir/vm.yaml"

  trap - EXIT HUP INT TERM
  cleanup_build_inputs
}

build_images

"$VM_BIN" stack up -f "$example_dir/vm.yaml"
VM_BIN="$VM_BIN" "$example_dir/start-power-controller.sh"

# The control-plane first-boot service starts REST only after Keycloak is ready,
# so preparation can use the published endpoint without replacing its pod.
VM_BIN="$VM_BIN" "$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico \
    "$repo_root/library/nico/lab/wait-rest-api.sh"

# The control-plane finalizer rolls nico-pxe after publishing the mutable DPU
# image. Its boot-artifact volume is pod-local, so publish the launch-time site
# root into the final pod rather than relying on the copy made before that
# rollout.
"$VM_BIN" shell nico-local-dpf-nico -- sudo env \
  NICO_LOCAL_PROVISIONING_MODE_FILE=/usr/share/nico/provisioning-mode \
  /usr/share/nico-local/publish-site-root.sh --pxe-only

printf 'NICo control plane and bare target machines are running with active discovery.\n'
