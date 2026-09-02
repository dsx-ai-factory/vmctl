#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
source_namespace=${NICO_LOCAL_SITE_ROOT_NAMESPACE:-cert-manager}
source_secret=${NICO_LOCAL_SITE_ROOT_SECRET:-site-root}
pxe_namespace=${NICO_LOCAL_PXE_NAMESPACE:-nico-system}
pxe_deployment=${NICO_LOCAL_PXE_DEPLOYMENT:-nico-pxe}
pxe_container=${NICO_LOCAL_PXE_CONTAINER:-nico-pxe}
destination=${NICO_LOCAL_SITE_ROOT_PATH:-/forge-boot-artifacts/blobs/internal/site-root.pem}

kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

kube get secret "$source_secret" -n "$source_namespace" \
  -o 'go-template={{index .data "tls.crt" | base64decode}}' |
  kube exec -i "deployment/$pxe_deployment" -n "$pxe_namespace" \
    -c "$pxe_container" -- sh -ec '
      destination=$1
      temporary=${destination}.tmp.$$
      cleanup() {
        rm -f -- "$temporary"
      }
      trap cleanup EXIT HUP INT TERM
      install -d -m 0755 "$(dirname -- "$destination")"
      umask 022
      cat >"$temporary"
      test -s "$temporary"
      mv -f -- "$temporary" "$destination"
      trap - EXIT HUP INT TERM
    ' sh "$destination"

echo "published the active NICo site root for DPU Scout bootstrap"
