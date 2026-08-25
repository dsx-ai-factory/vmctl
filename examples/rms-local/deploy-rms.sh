#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$example_dir/../.." && pwd)
sim_pods=${SIM_PODS_SOURCE:-$repo_root/../sim-pods}
rms_source=${RMS_SOURCE:-$sim_pods/sources/rms_rebase}
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
HELM_BIN=${HELM_BIN:-helm}
image=${RMS_LOCAL_IMAGE:-127.0.0.1:5000/nico/rms:lab}
staging=$repo_root/build/rms-local-rms-source

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

[ -f "$rms_source/Dockerfile" ] || {
  echo "RMS source is missing: $rms_source" >&2
  echo "run $example_dir/prepare-sources.sh after authorizing its Git operations" >&2
  exit 1
}
[ -f "$rms_source/helm/Chart.yaml" ] || {
  echo "RMS Helm chart is missing: $rms_source/helm/Chart.yaml" >&2
  exit 1
}
curl --fail --silent --show-error http://127.0.0.1:5000/v2/ >/dev/null

if [[ ${RMS_LOCAL_SKIP_BUILD:-0} == 1 ]]; then
  repository_tag=${image#*/}
  repository=${repository_tag%:*}
  tag=${repository_tag##*:}
  curl --fail --silent --show-error \
    -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json' \
    "http://127.0.0.1:5000/v2/$repository/manifests/$tag" >/dev/null
else
  mkdir -p "$staging"
  rsync -a --delete --delete-excluded \
    --exclude .git --exclude target --exclude .dpf-src \
    "$rms_source/" "$staging/"
  "$sim_pods/scripts/prepare-rms-dockerfile.sh" "$staging/Dockerfile"
  docker build \
    --build-arg VERGEN_GIT_SHA=lab \
    --build-arg VERGEN_GIT_DESCRIBE=lab \
    --tag "$image" "$staging"
  docker push "$image"
fi

kube create namespace lab-system --dry-run=client -o yaml | kube apply -f -
"$HELM_BIN" --kubeconfig "$KUBECONFIG" upgrade --install rms "$rms_source/helm" \
  --namespace lab-system \
  --values "$rms_source/helm/examples/overrides/local-dev-values.yaml" \
  --values "$example_dir/rms-values.yaml"

if [[ ${RMS_LOCAL_SKIP_ATTACH:-0} != 1 ]]; then
  KUBECTL_BIN="$KUBECTL_BIN" KUBECONFIG="$KUBECONFIG" "$example_dir/attach-rms.sh"
fi
kube -n lab-system get deployment,service rms-api-server -o wide
