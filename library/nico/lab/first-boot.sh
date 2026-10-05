#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
set -a
. "$environment_file"
set +a

configure_runtime=${VM_NICO_CONFIGURE_RUNTIME_COMMAND:-/usr/local/libexec/vm-nico-configure-runtime}
configure_topology=${VM_NICO_CONFIGURE_TOPOLOGY_COMMAND:-/usr/local/libexec/vm-nico-configure-topology}
image_topology=${NICO_LOCAL_IMAGE_TOPOLOGY_FILE:-/usr/share/nico-local/image-topology.json}
check_image_topology=${NICO_LOCAL_IMAGE_TOPOLOGY_COMMAND:-/usr/local/libexec/nico-local-image-topology}
deps_first_boot=${VM_NICO_DEPS_FIRST_BOOT_COMMAND:-/usr/local/libexec/vm-nico-deps-first-boot}
refresh_certificates=${VM_NICO_REFRESH_CERTIFICATES_COMMAND:-/usr/local/libexec/vm-nico-refresh-certificates}
configure_dpf_bfb=${NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND:-/usr/local/libexec/nico-local-configure-dpf-bfb}
configure_hbn_chart=${NICO_LOCAL_CONFIGURE_HBN_CHART_COMMAND:-/usr/share/nico-local/hbn-chart/tools/configure-site.sh}
configure_hardware_chart=${NICO_LOCAL_CONFIGURE_HARDWARE_CHART_COMMAND:-/usr/share/nico-local/dpu-hardware-chart/tools/configure.sh}
configure_ovs_cni=${NICO_LOCAL_CONFIGURE_OVS_CNI_COMMAND:-/usr/share/nico-local/ovs-cni/configure.sh}
prepare_control_plane=${NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND:-/usr/share/nico-local/attach-nico.sh}
start_site_agent=${NICO_LOCAL_START_SITE_AGENT_COMMAND:-/usr/local/libexec/nico-local-start-site-agent}
provision_lab=${NICO_LOCAL_PROVISION_LAB_COMMAND:-/usr/share/nico-local/provision-lab.sh}
check_published_services=${NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND:-/usr/local/libexec/nico-local-check-published-services}
provisioning_mode_file=${NICO_LOCAL_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
systemctl_command=${VM_NICO_SYSTEMCTL_COMMAND:-systemctl}
ready_file=${VM_NICO_READY_FILE:-/run/vm-nico-control-plane-ready}
serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}

startup_error() {
  result=$?
  if ! KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
      sh "${VM_NICO_NETWORK_DIAGNOSTICS_COMMAND:-/usr/local/libexec/vm-nico-record-network-state}"; then
    echo 'warning: NICo network snapshot is incomplete; preserving first-boot failure' >&2
  fi
  if ! printf "%s\n" "VM-NICO-CONTROL-PLANE/1 ERROR" >"$serial_device"; then
    echo "warning: failed to report NICo-local control-plane ERROR status to $serial_device" >&2
  fi
  exit "$result"
}

trap startup_error EXIT

provisioning_mode=$(cat "$provisioning_mode_file")
case "$provisioning_mode" in
  dpf|pxe)
    pxe_artifact_image=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
    ;;
  *)
    echo "NICo image provisioning mode must be dpf or pxe" >&2
    exit 1
    ;;
esac

"$configure_runtime"
"$deps_first_boot"
if [ -f "$image_topology" ]; then
  # The lab image already contains these values and quiesced applications.
  # Fail on drift instead of changing service addresses under running DNS.
  "$check_image_topology" validate "$image_topology"
else
  # Compatibility for lab images built without a fixed topology.
  VM_NICO_DEFER_APPLICATION_START=true "$configure_topology"
  # Reassert the image-built BFB selection before attachment starts the API and
  # its startup-only DPF initialization.
  "$configure_dpf_bfb"
  if [ "$provisioning_mode" = dpf ]; then
    # Ensure the packaged chart selection before startup-only NICo reconciliation,
    # including images that still apply topology at boot. No publication at launch.
    bash "$configure_hbn_chart"
    bash "$configure_hardware_chart"
    KUBECTL_BIN=/snap/microk8s/current/kubectl \
      KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
      bash "$configure_ovs_cni"
  fi
fi
"$refresh_certificates"

timeout --foreground 970 "$systemctl_command" restart \
  vm-nico-vault-unseal.service
NICO_LOCAL_PXE_ARTIFACT_IMAGE="$pxe_artifact_image" \
  "$prepare_control_plane" --prepare-control-plane
"$start_site_agent"
"$provision_lab"
"$check_published_services"

: >"$ready_file"
if ! printf "%s\n" "VM-NICO-CONTROL-PLANE/1 READY" >"$serial_device"; then
  echo "warning: failed to report NICo-local control-plane READY status to $serial_device" >&2
fi
trap - EXIT
