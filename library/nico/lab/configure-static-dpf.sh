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

ovs-vsctl --timeout 15 --if-exists del-br ovsbr1
ovs-vsctl --timeout 15 --if-exists del-br ovsbr2
ovs-vsctl --timeout 15 set Open_vSwitch . other_config:hw-offload=false
ovs-vsctl --timeout 15 remove Open_vSwitch . other_config default-datapath-type || true
systemctl restart openvswitch-switch.service

ovs-vsctl --timeout 15 --may-exist add-br br-sfc
ovs-vsctl --timeout 15 set bridge br-sfc datapath_type=system fail_mode=secure
ovs-vsctl --timeout 15 --may-exist add-port br-sfc p0
ovs-vsctl --timeout 15 set interface p0 mtu_request=1500
ovs-vsctl --timeout 15 set port p0 external_ids:dpf-type=physical

ovs-vsctl --timeout 15 --may-exist add-br br-hbn
ovs-vsctl --timeout 15 set bridge br-hbn datapath_type=system fail_mode=secure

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
