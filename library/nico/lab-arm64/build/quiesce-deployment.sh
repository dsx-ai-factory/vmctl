#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

[[ $# == 2 ]] || { echo "usage: $0 NAMESPACE DEPLOYMENT" >&2; exit 2; }
namespace=$1
deployment=$2
kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
pod_root=${NICO_LOCAL_KUBELET_POD_ROOT:-/var/snap/microk8s/common/var/lib/kubelet/pods}
storage_wait=${NICO_LOCAL_POD_STORAGE_WAIT_SECONDS:-180}
[[ "$storage_wait" =~ ^[0-9]+$ ]] || {
  echo 'NICo pod storage wait must be a non-negative number of seconds' >&2
  exit 2
}
kube() { "$kubectl" --kubeconfig "$kubeconfig" "$@"; }

definition=$(kube get deployment/"$deployment" -n "$namespace" -o json)
selector=$(jq -er '.spec.selector.matchLabels | to_entries |
  map(.key + "=" + .value) | join(",") | select(length > 0)' <<<"$definition")
# Completed Helm migration Jobs share the application labels.
selector+=,pod-template-hash
before=$(kube get pods -n "$namespace" -l "$selector" -o json)
kube scale deployment/"$deployment" -n "$namespace" --replicas=0 >/dev/null
after=$(kube get pods -n "$namespace" -l "$selector" -o json)
pods=$(jq -c --argjson before "$before" \
  '.items = ((.items + $before.items) | unique_by(.metadata.uid))' <<<"$after")
stop_wait=$(jq -er --argjson pods "$pods" '
  [(.spec.template.spec.terminationGracePeriodSeconds // 30),
    ($pods.items[] | .spec.terminationGracePeriodSeconds // 30)] | max + 60
' <<<"$definition")
uids=$(jq -er '.items | map(.metadata.uid) |
  if all(.[]; test("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"))
  then join("\n") else error("invalid pod UID") end' <<<"$pods")

# A forced API deletion does not confirm that containers stopped. Retain a
# nonzero grace and allow a stop already using the original pod grace to finish.
kube delete pods -n "$namespace" -l "$selector" --ignore-not-found \
  --grace-period=1 --wait=true --timeout="${stop_wait}s" >/dev/null
remaining=$(kube get pods -n "$namespace" -l "$selector" -o json)
if [[ $(jq '.items | length' <<<"$remaining") != 0 ]]; then
  echo 'NICo deployment still has pods after shutdown' >&2
  printf '  deployment: %s/%s\n' "$namespace" "$deployment" >&2
  exit 1
fi

# Pod API deletion can precede kubelet's emptyDir cleanup. Those copies can be
# several GiB; capturing before their removal would retain them in the layer.
deadline=$((SECONDS + storage_wait))
while :; do
  pending=
  while IFS= read -r uid; do
    [[ -n "$uid" ]] || continue
    if [[ -e "$pod_root/$uid" ]]; then pending=$pod_root/$uid; break; fi
  done <<<"$uids"
  [[ -n "$pending" ]] || break
  if (( SECONDS >= deadline )); then
    echo 'NICo pod storage did not finish cleanup before image capture' >&2
    printf '  deployment: %s/%s\n  remaining directory: %s\n' \
      "$namespace" "$deployment" "$pending" >&2
    exit 1
  fi
  sleep 1
done
printf 'Stopped %s/%s and reclaimed its pod storage.\n' "$namespace" "$deployment"
