#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ "$#" -le 1 ]] || {
  echo "usage: $0 [NICO_VERSION]" >&2
  exit 2
}

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
if [[ ${NICO_LOCAL_PROFILE:-spark} == spark ]]; then
  export NICO_LOCAL_HOST_COUNT=3
fi
. "$example_dir/topology.sh"
repo_root=$(cd -- "$example_dir/../.." && pwd)
: "${NICO_LOCAL_OVS_CNI_ARTIFACTS:?Set the directory produced by cni-image/export-stock.sh}"
for file in cni-image.tar.gz cni-image.id cni-image.ref; do
  [[ -s $NICO_LOCAL_OVS_CNI_ARTIFACTS/$file ]] || {
    echo "missing CNI build artifact: $NICO_LOCAL_OVS_CNI_ARTIFACTS/$file" >&2; exit 1;
  }
done
[[ $(bash "$repo_root/library/nico/lab/build/cni-image/archive-config-id.sh" \
  "$NICO_LOCAL_OVS_CNI_ARTIFACTS/cni-image.tar.gz") == "$(<"$NICO_LOCAL_OVS_CNI_ARTIFACTS/cni-image.id")" ]] || {
  echo 'packaged CNI archive identity mismatch' >&2; exit 1;
}
source "$repo_root/library/nico/source.env"
source "$example_dir/host-platform.sh"
nico_local_select_host_platform
if [[ ${NICO_LOCAL_PROFILE:-spark} == spark && $NICO_LOCAL_IMAGE_ARCH != arm64 ]]; then
  echo "the Spark profile must be built on a native ARM64 host" >&2
  exit 2
fi
default_nico_version=$NICO_UPSTREAM_COMMIT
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
  python3 "$example_dir/stage-build-inputs.py" "${@: -1}" || return
  PKR_VAR_vm_accelerator=kvm PKR_VAR_vm_cpu_model=host \
    "$VM_BIN" image build "$@"
}

build_arm_image() {
  if [[ "$NICO_LOCAL_IMAGE_ARCH" == arm64 ]]; then
    build_native_image "$@"
  else
    python3 "$example_dir/stage-build-inputs.py" "${@: -1}" || return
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
install -d -m 0755 "$example_dir/host/build/output"
ln -sfn -- "$NICO_LOCAL_HOST_FIRMWARE" \
  "$example_dir/host/build/output/host-firmware.fd"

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
  ! timeout --kill-after=5s 30s "$VM_BIN" ps -q >/dev/null 2>&1; then
  echo "vm-daemon.service is not ready for the selected vm executable" >&2
  echo "  client executable: $VM_BIN" >&2
  echo "  daemon executable: ${daemon_executable:-unavailable}" >&2
  echo "hint: start the matching user daemon before running this example" >&2
  exit 1
fi

VM_BIN="$VM_BIN" bash "$example_dir/check-native-stack.sh" true

install -d -m 0755 "$example_dir/output"
renderer=render-spark.py
case ${NICO_LOCAL_PROFILE:-spark} in
  spark) ;;
  *) echo "unknown NICO_LOCAL_PROFILE" >&2; exit 2 ;;
esac
python3 "$example_dir/$renderer" >"$example_dir/output/stack.yaml.tmp"
mv -- "$example_dir/output/stack.yaml.tmp" "$example_dir/output/stack.yaml"
stack_file=$example_dir/output/stack.yaml

build_images() (
  "$repo_root/scripts/require-library-kvm.sh"
  cni_artifacts=$(realpath -- "$NICO_LOCAL_OVS_CNI_ARTIFACTS")

  # Own one workspace, even when the caller supplies a shared staging parent.
  # Export destinations are paths inside it, not pre-created files.
  if [[ -n ${NICO_LOCAL_INPUT_DIR:-} ]]; then
    install -d -m 0700 "$NICO_LOCAL_INPUT_DIR"
  fi
  input_dir=$(mktemp -d "${NICO_LOCAL_INPUT_DIR:-${TMPDIR:-/tmp}}/nico-dpf-inputs.XXXXXX")
  readonly input_dir
  cleanup_build_inputs() {
    rm -rf -- "$input_dir" ||
      printf 'warning: failed to remove temporary NICo DPF inputs: %s\n' "$input_dir" >&2
  }
  trap cleanup_build_inputs EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM

  # mlx5-direct embeds this generated boot ROM. Prepare it before expensive
  # image builds so a clean checkout can describe and build the device.
  bash "$repo_root/devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh"

  native_spec=$input_dir/native-doca-spec.json
  python3 - "$example_dir/flavors/doca-on-v1.yaml" "$native_spec" <<'PYTHON'
import json, pathlib, sys, yaml
spec = yaml.safe_load(pathlib.Path(sys.argv[1]).read_text())["spec"]
pathlib.Path(sys.argv[2]).write_text(json.dumps(spec))
PYTHON

  build_binary() {
    local arch=$1 name=$2
    shift 2
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 \
      go build -trimpath "$@" -o "$input_dir/$name" "$example_dir/src/$name"
    export "PKR_VAR_nico_local_${name//-/_}_binary=$input_dir/$name"
  }

  cargo_home=${NICO_LOCAL_CARGO_HOME:-${XDG_CACHE_HOME:-$HOME/.cache}/vmctl/nico-local-dpf/cargo}
  install -d -m 0755 "$cargo_home"
  [[ -w "$cargo_home" ]] || {
    echo "NICo-local Cargo cache is not writable: $cargo_home" >&2
    exit 1
  }
  CARGO_HOME="$cargo_home" NICO_VERSION="$nico_version" \
    "$repo_root/library/dpu/build-inputs.sh"
  nico_revision=$(<"$repo_root/library/dpu/build/inputs/nico-revision")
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
    -t nico-local-dpf/fabric:latest "$example_dir/fabric/build"
  build_native_image \
    -t "library/nico-deps-${NICO_LOCAL_IMAGE_ARCH}:latest" "$nico_deps_build"
  PKR_VAR_nico_version="$nico_revision" \
    build_native_image \
      -t "library/nico-images-${NICO_LOCAL_IMAGE_ARCH}:latest" "$nico_images_build"
  build_native_image \
    -t "library/nico-dpf-${NICO_LOCAL_IMAGE_ARCH}:latest" \
    "$nico_control_plane_build"
  build_binary "$NICO_LOCAL_IMAGE_ARCH" tenant-bgp
  PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \
    build_native_image \
      -t nico-local-dpf/host-os "$example_dir/host-os/build"

  export PKR_VAR_nico_local_firmware_installer_binary=$repo_root/library/dpu/build/inputs/nico_local_firmware_installer_binary
  build_binary arm64 host-firmware-installer
  "$repo_root/library/bmc/build-inputs.sh" "$NICO_LOCAL_IMAGE_ARCH"
  build_native_image \
    -t "library/bmc-${NICO_LOCAL_IMAGE_ARCH}:latest" "$bmc_build"
  build_arm_image \
    -t library/ubuntu-24.04-arm64:latest \
    "$repo_root/library/roots/ubuntu-24.04-arm64/build"
  build_arm_image \
    -t library/dpu:latest "$repo_root/library/dpu/build"
  build_arm_image \
    -t nico-local-dpf/dpu-os "$example_dir/dpu/build"
  "$VM_BIN" image export --flatten nico-local-dpf/dpu-os \
    --output "$input_dir/dpu-image.vmi"
  "$VM_BIN" image export --flatten nico-local-dpf/host-os \
    --output "$input_dir/host-image.vmi"
  # The target recipe creates an empty disk; firmware installs the DPU image.
  build_arm_image \
    -t nico-local-dpf/dpu-target "$example_dir/dpu-target/build"
  for proxy in bmc-proxy dhcp-relay registry-proxy installer-media; do
    build_binary "$NICO_LOCAL_IMAGE_ARCH" "$proxy"
  done
  lab_build=$repo_root/library/nico/lab/build
  install -d -m 0755 "$lab_build/output"
  export PKR_VAR_nico_local_installer_template="$lab_build/output/dpu-installer-template.img"
  # A cache hit does not repeat Packer downloads. Retain this generated output;
  # if it was removed, rebuild its producer once to recover the missing artifact.
  lab_cache_args=()
  [[ -s "$PKR_VAR_nico_local_installer_template" ]] || lab_cache_args=(--no-cache)
  export PKR_VAR_nico_local_installer_template_output="$PKR_VAR_nico_local_installer_template"
  # Stage generated images and binaries inside the recipe before cache lookup.
  PKR_VAR_nico_control_plane_arch="$NICO_LOCAL_HOST_ARCH" \
    PKR_VAR_nico_control_plane_contract=dpf \
    PKR_VAR_nico_build_cpus=16 PKR_VAR_nico_build_memory_mib=32768 \
    PKR_VAR_nico_local_dpu_image="$input_dir/dpu-image.vmi" \
    PKR_VAR_nico_local_host_image="$input_dir/host-image.vmi" \
    PKR_VAR_nico_local_native_doca_spec="$native_spec" \
    PKR_VAR_nico_local_ovs_cni_artifacts="$cni_artifacts" \
    build_native_image "${lab_cache_args[@]}" \
      -t nico-local-dpf/control-plane:latest "$repo_root/library/nico/lab/build"
  # BMC payloads are staged inside its build context as well.
  PKR_VAR_nico_bmc_arch="$NICO_LOCAL_HOST_ARCH" \
    build_native_image -t nico-local-dpf/bmc "$example_dir/bmc/build"
  PKR_VAR_nico_host_arch="$NICO_LOCAL_HOST_ARCH" \
    PKR_VAR_nico_bmc_arch="$NICO_LOCAL_HOST_ARCH" \
    "$VM_BIN" stack build -f "$stack_file"
)

build_images

"$VM_BIN" stack up -f "$stack_file"
VM_BIN="$VM_BIN" python3 "$example_dir/configure-service-uplink.py"
VM_BIN="$VM_BIN" python3 "$example_dir/configure-routed-pxe.py"
VM_BIN="$VM_BIN" python3 "$example_dir/configure-service-bgp.py"
VM_BIN="$VM_BIN" python3 "$example_dir/verify-service-bgp.py"
VM_BIN="$VM_BIN" "$example_dir/start-power-controller.sh"

# The control-plane first-boot service starts REST only after Keycloak is ready,
# so preparation can use the published endpoint without replacing its pod.
VM_BIN="$VM_BIN" "$example_dir/get-token.sh" |
  NICO_REST_TOKEN_FILE=- \
  NICO_REST_URL=http://127.0.0.1:18388/v2/org/ncx/nico \
    "$repo_root/library/nico/lab/build/wait-rest-api.sh"

# The control-plane finalizer rolls nico-pxe after publishing the mutable DPU
# image. Its boot-artifact volume is pod-local, so publish the launch-time site
# root into the final pod rather than relying on the copy made before that
# rollout.
timeout --kill-after=5s 300s "$VM_BIN" shell nico-local-dpf-nico -- sudo env \
  NICO_LOCAL_PROVISIONING_MODE_FILE=/usr/share/nico/provisioning-mode \
  /usr/share/nico-local/publish-site-root.sh --pxe-only

printf 'NICo control plane and bare target machines are running with active discovery.\n'
