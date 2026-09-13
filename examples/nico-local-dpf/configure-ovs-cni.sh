#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# -le 1 ]] || { echo 'usage: configure-ovs-cni.sh [REGISTRY/IMAGE@sha256:DIGEST]' >&2; exit 2; }
if [[ $# == 1 ]]; then
  image=$1
else
  image_file=${NICO_LOCAL_OVS_CNI_IMAGE_FILE:-/usr/share/nico-local/ovs-cni/cni-cluster.ref}
  [[ -s $image_file ]] || {
    echo "image-built OVS CNI reference is missing: $image_file" >&2; exit 1;
  }
  image=$(<"$image_file")
fi
[[ $image =~ ^[a-zA-Z0-9._:/-]+/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$ ]] || {
  echo 'OVS CNI image must be a registry-qualified immutable SHA256 reference' >&2
  exit 2
}
example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
kubectl=${KUBECTL_BIN:-$example_dir/guest-kubectl.sh}
namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
objects=$("$kubectl" get dpfoperatorconfigs -n "$namespace" -o json)
owner=$(jq -er 'if (.items | length) == 1 then .items[0].metadata.name
  else error("expected exactly one DPFOperatorConfig") end' <<< "$objects")
# Only the owning API is changed. Remove the deprecated image field if present;
# the API rejects specifying both it and cni.image. Preserve all other settings.
patch=$(jq -cn --arg image "$image" '{spec:{ovsCNI:{image:null,cni:{image:$image}}}}')
"$kubectl" patch "dpfoperatorconfig/$owner" -n "$namespace" --type=merge -p "$patch"
updated=$("$kubectl" get "dpfoperatorconfig/$owner" -n "$namespace" -o json)
jq -e --arg image "$image" '.spec.ovsCNI.cni.image == $image and
  (.spec.ovsCNI.image == null)' <<< "$updated" >/dev/null || {
  echo 'DPFOperatorConfig did not retain the requested OVS CNI image' >&2
  exit 1
}
echo "Selected OVS CNI image through DPFOperatorConfig/$owner: $image"
