#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Configure the virtual hardware's real Linux/OVS dataplane without changing
# NICo or DPF source. The DPU agent still owns execution and status reporting.
set -euo pipefail

image_build=false
case "${1:-}" in
  --image-build) image_build=true; shift ;;
esac
[[ $# == 0 ]] || { echo "usage: $0 [--image-build]" >&2; exit 2; }

kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
nico_namespace=${NICO_LOCAL_NICO_NAMESPACE:-nico-system}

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
  # p0/p1 are native mlx5 uplinks; p0virt/p1virt are backend transports.
  # Validate both before changing OVS. Use Linux ports for software forwarding;
  # discard stale DPDK device arguments from an earlier accelerated flavor.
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
  # isolated hostpf0 endpoint is attached by host-link, never the raw host0
  # PF/VF transport wire; unmodeled VFs have no fake netdev.
  # These are transparent representor boundaries. DPF owns the patch pairs,
  # br-sfc flows and service chains; HBN owns all tenant L3/EVPN behavior.
  local vf bridge patch
  for vf in {-1..13}; do
    if (( vf == -1 )); then bridge=br-vpc; patch=phost
    else bridge=br-vf$vf; patch=pvf$vf; fi
    ovs-vsctl --timeout 15 --may-exist add-br "$bridge" || return
    ovs-vsctl --timeout 15 set bridge "$bridge" datapath_type=system fail_mode=standalone || return
    ovs-vsctl --timeout 15 br-set-external-id "$bridge" bridge-uplink "$patch" || return
  done
}

# The first provisioning pass runs before the GRUB hugepage reservation applies.
# Retain the existing HBN hugepage reservation during this forwarding transition.
sysctl -w vm.nr_hugepages=512
test "$(cat /proc/sys/vm/nr_hugepages)" -ge 512
sed -i 's/^OVS_DOCA=.*/OVS_DOCA="no"/' /etc/mellanox/mlnx-ovs.conf
ovs-vsctl --timeout 15 --if-exists del-br ovsbr1
ovs-vsctl --timeout 15 --if-exists del-br ovsbr2
ovs-vsctl --timeout 15 set Open_vSwitch . other_config:doca-init=false \
  other_config:dpdk-init=false other_config:hw-offload=false \
  other_config:pmd-quiet-idle=true other_config:max-idle=20000 \
  other_config:max-revalidator=5000
ovs-vsctl --timeout 15 set Open_vSwitch . other_config:default-datapath-type=system
modprobe openvswitch
systemctl restart openvswitch-switch.service

ovs-vsctl --timeout 15 --may-exist add-br br-sfc
ovs-vsctl --timeout 15 set bridge br-sfc datapath_type=system fail_mode=secure
# The internal bridge port otherwise auto-configures to the minimum MTU
# across every attached interface, including patch-port peers several
# hops away (e.g. an SF port left at the 1500 default). That silently
# caps the whole br-sfc mesh below the jumbo physical uplinks configured
# in configure_physical_uplinks, forcing software GSO segmentation for
# any tenant traffic crossing it.
ovs-vsctl --timeout 15 set interface br-sfc mtu_request=9216
configure_physical_uplinks

ovs-vsctl --timeout 15 --may-exist add-br br-hbn
ovs-vsctl --timeout 15 set bridge br-hbn datapath_type=system fail_mode=secure
# Same auto-MTU pitfall as br-sfc above; HBN owns tenant L3/EVPN traffic
# so it must match the jumbo path too.
ovs-vsctl --timeout 15 set interface br-hbn mtu_request=9216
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

native_spec=null
native_file=${NICO_LOCAL_NATIVE_DOCA_SPEC:-/tmp/nico-local-native-doca-spec.json}
if [[ -s $native_file ]]; then
  native_spec=$(jq -ce 'select(.dpuMode == "zero-trust" and (.configFiles | type == "array") and (.ovs.rawConfigScript | type == "string"))' "$native_file")
  ovs_script=$(jq -r '.ovs.rawConfigScript' <<<"$native_spec")
fi

mapfile -t flavor_names < <(jq -r '.items[] | select(
  .spec.dpuMode == "zero-trust" and
  any(.spec.nvconfig[]?.parameters[]?; . == "HIDE_PORT2_PF=True")
) | .metadata.name' <<<"$flavors")
dpus=$(kube get dpus -n "$namespace" -o json)
dpusets=$(kube get dpusets -n "$namespace" -o json)
deployments=$(kube get dpudeployments -n "$namespace" -o json)
# The prepared parent already ran NICo's DPF initialization, which creates a
# DPUDeployment even without hardware. Only image construction may release
# those future references; ordinary invocations retain the in-use refusal.
replacement_names=$(jq -c --arg script "$ovs_script" --argjson native "$native_spec" '
  [.items[] | select(.spec.dpuMode == "zero-trust" and
    any(.spec.nvconfig[]?.parameters[]?; . == "HIDE_PORT2_PF=True")) |
    select(($native != null and .spec != $native) or .spec.ovs.rawConfigScript != $script or
      (.spec.grub.kernelParameters // []) != ["hugepagesz=2048kB", "hugepages=512"]) | .metadata.name]
' <<<"$flavors")
api_replicas=
restore_api() {
  [[ -n "$api_replicas" ]] || return 0
  kube scale deployment/nico-api -n "$nico_namespace" --replicas="$api_replicas" >/dev/null || return
  api_replicas=
}
finish_image_configuration() {
  local result=$?
  trap - EXIT
  if ! restore_api; then
    echo 'Cannot restore NICo API replicas after image flavor configuration' >&2
    result=1
  fi
  exit "$result"
}
if [[ "$image_build" == true && "$replacement_names" != '[]' ]]; then
  hardware=$(kube get dpus,dpudevices,dpunodes -n "$namespace" -o json)
  jq -e '.items | length == 0' <<<"$hardware" >/dev/null || {
    echo 'Cannot configure image DPU flavors after hardware enrollment' >&2
    exit 1
  }
  owners=$(jq -c --argjson names "$replacement_names" '
    [.items[] | select(.spec.dpus.flavor as $flavor | $names | index($flavor))]
  ' <<<"$deployments")
  # These are NICo's startup-created deployments, not arbitrary user owners.
  jq -e 'all(.[]; .metadata.annotations |
    has("svc.dpu.nvidia.com/dpudeployment-skip-chain-requestor"))' <<<"$owners" >/dev/null || {
    echo 'Cannot release a DPU flavor owned by a non-NICo deployment' >&2
    exit 1
  }
  owner_names=$(jq -c '[.[].metadata.name]' <<<"$owners")
  jq -e --argjson flavors "$replacement_names" --argjson owners "$owner_names" '
    all(.items[] | select(.spec.dpuTemplate.spec.dpuFlavor as $flavor | $flavors | index($flavor));
      any(.metadata.ownerReferences[]?; .kind == "DPUDeployment" and
        (.name as $name | $owners | index($name))))
  ' <<<"$dpusets" >/dev/null || {
    echo 'Cannot release a DPU flavor referenced by an independently owned DPUSet' >&2
    exit 1
  }
  api=$(kube get deployment/nico-api -n "$nico_namespace" -o json)
  api_replicas=$(jq -er '.spec.replicas | select(. > 0)' <<<"$api")
  selector=$(jq -er '.spec.selector.matchLabels | to_entries |
    map(.key + "=" + .value) | join(",") | select(length > 0)' <<<"$api")
  # Helm's completed migration Job shares the application labels. Only wait
  # for ReplicaSet-managed API pods, as the lab finalizer does on API restart.
  selector+=,pod-template-hash
  pods=$(kube get pods -n "$nico_namespace" -l "$selector" -o json)
  api_stop_timeout_seconds=$(jq -er --argjson pods "$pods" '
    [(.spec.template.spec.terminationGracePeriodSeconds // 30),
      ($pods.items[] | .spec.terminationGracePeriodSeconds // 30)] |
    max + 60
  ' <<<"$api")
  trap finish_image_configuration EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  kube scale deployment/nico-api -n "$nico_namespace" --replicas=0 >/dev/null
  # This image-only path has no enrolled hardware to drain. Request a short,
  # nonzero grace so kubelet kills lingering containers before removing their
  # pod records. API-only --force deletion would let the old process continue
  # reconciling the objects we are about to replace. Leave the chart unchanged.
  # Scale-down can start kubelet termination with the original pod grace
  # before the delete request shortens it. Allow that grace plus bounded
  # cleanup time, including older pods whose grace differs from the template.
  printf 'Stopping image-build NICo API pods with a 1s termination grace (waiting up to %ss)\n' \
    "$api_stop_timeout_seconds"
  if ! kube delete pods -n "$nico_namespace" -l "$selector" \
    --grace-period=1 --wait=true --timeout="${api_stop_timeout_seconds}s" \
    --ignore-not-found >/dev/null; then
    echo 'NICo API did not stop before image flavor configuration' >&2
    exit 1
  fi
  pods=$(kube get pods -n "$nico_namespace" -l "$selector" -o json)
  [[ $(jq '.items | length' <<<"$pods") == 0 ]] || {
    echo 'NICo API did not stop before image flavor configuration' >&2
    exit 1
  }
  # Recheck after quiescing NICo. Never migrate an enrolled cluster here.
  hardware=$(kube get dpus,dpudevices,dpunodes -n "$namespace" -o json)
  jq -e '.items | length == 0' <<<"$hardware" >/dev/null || {
    echo 'Cannot configure image DPU flavors after hardware enrollment' >&2
    exit 1
  }
  while IFS= read -r owner; do
    [[ -n "$owner" ]] || continue
    kube delete dpudeployment "$owner" -n "$namespace" \
      --cascade=foreground --wait=true --timeout=5m >/dev/null
  done < <(jq -r '.[]' <<<"$owner_names")
  dpus=$(kube get dpus -n "$namespace" -o json)
  dpusets=$(kube get dpusets -n "$namespace" -o json)
  deployments=$(kube get dpudeployments -n "$namespace" -o json)
  flavors=$(kube get dpuflavors -n "$namespace" -o json)
fi
# Preflight every replacement before mutating any flavor. This is an image
# construction step, not an enrolled-cluster migration mechanism.
for flavor in "${flavor_names[@]}"; do
  needs_replacement=$(jq --arg name "$flavor" --arg script "$ovs_script" --argjson native "$native_spec" '
    any(.items[]; .metadata.name == $name and
      (($native != null and .spec != $native) or .spec.ovs.rawConfigScript != $script or
        (.spec.grub.kernelParameters // []) != ["hugepagesz=2048kB", "hugepages=512"]))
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
  current_grub_parameters=$(jq -c '.spec.grub.kernelParameters // []' <<<"$current")
  if [[ $(jq --argjson native "$native_spec" '$native == null or .spec == $native' <<<"$current") == true && "$current_script" == "$ovs_script" && "$current_grub_parameters" == '["hugepagesz=2048kB","hugepages=512"]' ]]; then
    continue
  fi

  # DPUFlavor.spec is immutable. NICo creates this hash-named object once and
  # deliberately reuses it on later API starts, so preserve its NICo-owned
  # identity while replacing only the generic-QEMU hardware configuration.
  # There are no enrolled DPUs while the lab image is constructed.
  # New-object metadata must not copy the old object's controller finalizers.
  # The existing object's finalizers remain intact for normal DPF deletion.
  replacement=$(jq -c --arg script "$ovs_script" --argjson native "$native_spec" '
    if $native != null then .spec = $native else
    .spec.ovs.rawConfigScript = $script |
    .spec.grub.kernelParameters = ["hugepagesz=2048kB", "hugepages=512"] |
    (.spec.configFiles[] | select(.path == "/etc/mellanox/mlnx-ovs.conf") | .raw) |= gsub("OVS_DOCA=\"yes\""; "OVS_DOCA=\"no\"") end |
    del(
      .metadata.creationTimestamp,
      .metadata.generation,
      .metadata.managedFields,
      .metadata.resourceVersion,
      .metadata.uid,
      .metadata.finalizers,
      .status
    )
  ' <<<"$current")
  printf '%s\n' "$replacement" |
    kube replace --force -f - >/dev/null
  configured_flavors=$((configured_flavors + 1))
done

if [[ -n "$api_replicas" ]]; then
  # Recreate provisioning resources through NICo, never a saved manifest.
  restore_api
  kube rollout status deployment/nico-api -n "$nico_namespace" --timeout=15m >/dev/null
fi
printf 'Configured %d of %d upstream DPF flavor(s) for the virtual hardware boundary.\n' \
  "$configured_flavors" "${#flavor_names[@]}"
