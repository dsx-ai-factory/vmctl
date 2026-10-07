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

native_file=${NICO_LOCAL_NATIVE_DOCA_SPEC:-/tmp/nico-local-native-doca-spec.json}
[[ -s $native_file ]] || { echo 'Native DOCA flavor spec is required' >&2; exit 1; }
native_spec=$(jq -ce 'select(.dpuMode == "zero-trust" and (.configFiles | type == "array") and (.ovs.rawConfigScript | type == "string"))' "$native_file")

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
replacement_names=$(jq -c --argjson native "$native_spec" '
  [.items[] | select(.spec.dpuMode == "zero-trust" and
    any(.spec.nvconfig[]?.parameters[]?; . == "HIDE_PORT2_PF=True")) |
    select(.spec != $native) | .metadata.name]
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
  needs_replacement=$(jq --arg name "$flavor" --argjson native "$native_spec" '
    any(.items[]; .metadata.name == $name and
      (.spec != $native))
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
  if [[ $(jq --argjson native "$native_spec" '.spec == $native' <<<"$current") == true ]]; then
    continue
  fi

  # DPUFlavor.spec is immutable. NICo creates this hash-named object once and
  # deliberately reuses it on later API starts, so preserve its NICo-owned
  # identity while replacing only the generic-QEMU hardware configuration.
  # There are no enrolled DPUs while the lab image is constructed.
  # New-object metadata must not copy the old object's controller finalizers.
  # The existing object's finalizers remain intact for normal DPF deletion.
  replacement=$(jq -c --argjson native "$native_spec" '
    .spec = $native |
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
