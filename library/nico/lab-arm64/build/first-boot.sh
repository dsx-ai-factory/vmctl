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
deps_first_boot=${VM_NICO_DEPS_FIRST_BOOT_COMMAND:-/usr/local/libexec/vm-nico-deps-first-boot}
refresh_certificates=${VM_NICO_REFRESH_CERTIFICATES_COMMAND:-/usr/local/libexec/vm-nico-refresh-certificates}
configure_dpf_bfb=${NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND:-/usr/local/libexec/nico-local-configure-dpf-bfb}
configure_hbn_chart=${NICO_LOCAL_CONFIGURE_HBN_CHART_COMMAND:-/usr/share/nico-local/hbn/configure-site.sh}
configure_ovs_cni=${NICO_LOCAL_CONFIGURE_OVS_CNI_COMMAND:-/usr/share/nico-local/ovs-cni/configure.sh}
prepare_control_plane=${NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND:-/usr/share/nico-local/attach-nico.sh}
start_site_agent=${NICO_LOCAL_START_SITE_AGENT_COMMAND:-/usr/local/libexec/nico-local-start-site-agent}
provision_lab=${NICO_LOCAL_PROVISION_LAB_COMMAND:-/usr/share/nico-local/provision-lab.sh}
check_published_services=${NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND:-/usr/local/libexec/nico-local-check-published-services}
systemctl_command=${VM_NICO_SYSTEMCTL_COMMAND:-systemctl}
ready_file=${VM_NICO_READY_FILE:-/run/vm-nico-control-plane-ready}
serial_device=${VM_NICO_SERIAL_DEVICE:-/dev/console}
initialized=${VM_NICO_INITIALIZED_FILE:-/var/lib/vm/nico-initialized}
stage=initialization

startup_error() {
  result=$?
  printf 'NICo first boot failed during %s (exit %s)\n' "$stage" "$result" >&2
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
rm -f -- "$ready_file" "$initialized"

pxe_artifact_image=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts

stage=configure_runtime
"$configure_runtime"
stage=deps_first_boot
"$deps_first_boot"
# Apply the current VM environment before starting attached applications.
stage=configure_topology
VM_NICO_DEFER_APPLICATION_START=true "$configure_topology"
# The topology writer resets site values; restore the packaged DPU selections
# before NICo performs its startup-only DPF reconciliation.
stage=configure_dpf_bfb
"$configure_dpf_bfb"
stage=configure_hbn_chart
bash "$configure_hbn_chart"
stage=configure_ovs_cni
KUBECTL_BIN=/snap/microk8s/current/kubectl \
  KUBECONFIG=/var/snap/microk8s/current/credentials/client.config \
  bash "$configure_ovs_cni"
stage=refresh_certificates
"$refresh_certificates"

stage=vault_unseal
timeout --foreground 970 "$systemctl_command" restart \
  vm-nico-vault-unseal.service
stage=prepare_control_plane
NICO_LOCAL_PXE_ARTIFACT_IMAGE="$pxe_artifact_image" \
  "$prepare_control_plane" --prepare-control-plane
stage=start_site_agent
"$start_site_agent"
stage=provision_lab
"$provision_lab"
stage=check_published_services
"$check_published_services"

stage=publish_initialization
install -d -m 0755 "$(dirname -- "$initialized")"
: >"$initialized"
: >"$ready_file"
if ! printf "%s\n" "VM-NICO-CONTROL-PLANE/1 READY" >"$serial_device"; then
  echo "warning: failed to report NICo-local control-plane READY status to $serial_device" >&2
fi
trap - EXIT
