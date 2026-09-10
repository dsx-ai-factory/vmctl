#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Configure the virtual hardware's real Linux/OVS dataplane without changing
# NICo or DPF source. The DPU agent still owns execution and status reporting.
set -euo pipefail

kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}

kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

flavors=
for _attempt in {1..300}; do
  if flavors=$(kube get dpuflavors -n "$namespace" -o json 2>/dev/null) &&
    [[ $(jq '[.items[] | select(
      .spec.dpuMode == "zero-trust" and
      any(.spec.nvconfig[]?.parameters[]?; . == "HIDE_PORT2_PF=True")
    )] | length' <<<"$flavors") -ge 1 ]]; then
    break
  fi
  sleep 1
done
[[ -n "$flavors" ]] || {
  echo "NICo did not create its BF3 DPU flavor during image construction" >&2
  exit 1
}

read -r -d '' ovs_script <<'SCRIPT' || true
#!/bin/bash
set -euo pipefail

configure_physical_uplinks() {
  # The two virtio wires are real Linux netdevs, not mlx5 DPDK devices.
  # Validate both before changing OVS. DPF's AddPort preserves an existing
  # port in this bridge, so native SFC remains the forwarding owner.
  local uplink
  for uplink in p0 p1; do
    ip link show dev "$uplink" >/dev/null || {
      echo "Missing physical DPU uplink: $uplink" >&2
      return 1
    }
  done
  for uplink in p0 p1; do
    ovs-vsctl --timeout 15 --may-exist add-port br-sfc "$uplink" \
      -- set interface "$uplink" type=system mtu_request=9216 \
      -- clear interface "$uplink" options \
      -- set port "$uplink" external_ids:dpf-type=physical || return
  done
}

configure_intercept_bridges() {
  # Match the fixed PF/VF inventory rendered by prepare-core-values.py. The
  # real host0 wire is attached by host-link; unmodeled VFs have no fake netdev.
  # These are transparent representor boundaries. DPF owns the patch pairs,
  # br-sfc flows and service chains; HBN owns all tenant L3/EVPN behavior.
  local vf bridge patch
  for vf in {-1..13}; do
    if (( vf == -1 )); then bridge=br-vpc; patch=phost
    else bridge=br-vf$vf; patch=pvf$vf; fi
    ovs-vsctl --timeout 15 --may-exist add-br "$bridge" || return
    ovs-vsctl --timeout 15 set bridge "$bridge" datapath_type=netdev fail_mode=standalone || return
    ovs-vsctl --timeout 15 br-set-external-id "$bridge" bridge-uplink "$patch" || return
  done
}

ovs-vsctl --timeout 15 --if-exists del-br ovsbr1
ovs-vsctl --timeout 15 --if-exists del-br ovsbr2
ovs-vsctl --timeout 15 set Open_vSwitch . other_config:hw-offload=false
# Native HBN uses the userspace OVS datapath on modeled SF veths. Keep this
# DPF-executed script aligned with the image's host-link hardware setup:
# DPF runs it after VM first boot and would otherwise revert those bridges.
ovs-vsctl --timeout 15 set Open_vSwitch . other_config:default-datapath-type=netdev
systemctl restart openvswitch-switch.service

ovs-vsctl --timeout 15 --may-exist add-br br-sfc
ovs-vsctl --timeout 15 set bridge br-sfc datapath_type=netdev fail_mode=secure
configure_physical_uplinks

ovs-vsctl --timeout 15 --may-exist add-br br-hbn
ovs-vsctl --timeout 15 set bridge br-hbn datapath_type=netdev fail_mode=secure
configure_intercept_bridges

mapfile -t oob_addresses < <(
  ip -4 -o address show dev oob_net0 scope global |
    awk '{sub(/\/.*/, "", $4); if (NF) print $4}'
)
if (( ${#oob_addresses[@]} != 1 )); then
  echo "expected exactly one global IPv4 address on oob_net0; found ${#oob_addresses[@]}" >&2
  exit 1
fi
ovs-vsctl --timeout 15 set Open_vSwitch . "external_ids:ovn-encap-ip=${oob_addresses[0]}"
SCRIPT

mapfile -t flavor_names < <(jq -r '.items[] | select(
  .spec.dpuMode == "zero-trust" and
  any(.spec.nvconfig[]?.parameters[]?; . == "HIDE_PORT2_PF=True")
) | .metadata.name' <<<"$flavors")
dpus=$(kube get dpus -n "$namespace" -o json)
dpusets=$(kube get dpusets -n "$namespace" -o json)
deployments=$(kube get dpudeployments -n "$namespace" -o json)
# Preflight every replacement before mutating any flavor. This is an image
# construction step, not an enrolled-cluster migration mechanism.
for flavor in "${flavor_names[@]}"; do
  needs_replacement=$(jq --arg name "$flavor" --arg script "$ovs_script" '
    any(.items[]; .metadata.name == $name and
      (.spec.ovs.rawConfigScript != $script or
        (.spec.grub.kernelParameters // [] | length) != 0))
  ' <<<"$flavors")
  referenced=$(jq --arg name "$flavor" 'any(.items[]; .spec.dpuFlavor == $name)' <<<"$dpus")
  set_referenced=$(jq --arg name "$flavor" 'any(.items[]; .spec.dpuTemplate.spec.dpuFlavor == $name)' <<<"$dpusets")
  deployment_referenced=$(jq --arg name "$flavor" 'any(.items[]; .spec.dpus.flavor == $name)' <<<"$deployments")
  if [[ "$needs_replacement" == true && "$referenced" == true ]]; then
    echo 'Cannot replace a DPU flavor referenced by enrolled DPUs' >&2
    echo "  flavor: $flavor" >&2
    echo '  hint: migrate through NICo provisioning before replacing this immutable flavor' >&2
    exit 1
  fi
  if [[ "$needs_replacement" == true && ( "$set_referenced" == true || "$deployment_referenced" == true ) ]]; then
    echo 'Cannot replace a DPU flavor referenced by a DPF provisioning owner' >&2
    echo "  flavor: $flavor" >&2
    echo '  hint: release the future flavor reference through its DPUDeployment and wait for DPF dependency cleanup before replacement' >&2
    exit 1
  fi
done
configured_flavors=0
for flavor in "${flavor_names[@]}"; do
  current=$(jq -c --arg name "$flavor" '
    .items[] | select(.metadata.name == $name)
  ' <<<"$flavors")
  current_script=$(jq -r '.spec.ovs.rawConfigScript // ""' <<<"$current")
  current_grub_parameters=$(jq '.spec.grub.kernelParameters // [] | length' <<<"$current")
  if [[ "$current_script" == "$ovs_script" && "$current_grub_parameters" -eq 0 ]]; then
    continue
  fi

  # DPUFlavor.spec is immutable. NICo creates this hash-named object once and
  # deliberately reuses it on later API starts, so preserve its NICo-owned
  # identity while replacing only the generic-QEMU hardware configuration.
  # There are no enrolled DPUs while the lab image is constructed.
  replacement=$(jq -c --arg script "$ovs_script" '
    .spec.ovs.rawConfigScript = $script |
    .spec.grub.kernelParameters = [] |
    del(
      .metadata.creationTimestamp,
      .metadata.generation,
      .metadata.managedFields,
      .metadata.resourceVersion,
      .metadata.uid,
      .status
    )
  ' <<<"$current")
  printf '%s\n' "$replacement" |
    kube replace --force -f - >/dev/null
  configured_flavors=$((configured_flavors + 1))
done

printf 'Configured %d of %d upstream DPF flavor(s) for the virtual hardware boundary.\n' \
  "$configured_flavors" "${#flavor_names[@]}"
