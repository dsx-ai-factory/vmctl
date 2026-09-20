#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -le 1 ] || {
  echo "usage: $0 [--dpf-only|--pxe-only]" >&2
  exit 2
}

kubectl=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
source_namespace=${NICO_LOCAL_SITE_ROOT_NAMESPACE:-cert-manager}
source_secret=${NICO_LOCAL_SITE_ROOT_SECRET:-site-root}
pxe_namespace=${NICO_LOCAL_PXE_NAMESPACE:-nico-system}
pxe_deployment=${NICO_LOCAL_PXE_DEPLOYMENT:-nico-pxe}
pxe_container=${NICO_LOCAL_PXE_CONTAINER:-nico-pxe}
destination=${NICO_LOCAL_SITE_ROOT_PATH:-/forge-boot-artifacts/blobs/internal/site-root.pem}
provisioning_mode_file=${NICO_LOCAL_PROVISIONING_MODE_FILE:-/usr/share/nico/provisioning-mode}
provisioning_mode=$(cat "$provisioning_mode_file")
dpf_namespace=${NICO_LOCAL_DPF_NAMESPACE:-dpf-operator-system}
dpf_secret=${NICO_LOCAL_DPF_SITE_ROOT_SECRET:-nico-local-site-root}
runtime_dir=${NICO_LOCAL_RUNTIME_DIR:-${TMPDIR:-/tmp}}

kube() {
  "$kubectl" --kubeconfig "$kubeconfig" "$@"
}

case "$provisioning_mode" in
  dpf|pxe) ;;
  *) echo "NICo image provisioning mode must be dpf or pxe" >&2; exit 1 ;;
esac

publish_pxe=true
publish_dpf=false
if [ "$provisioning_mode" = dpf ]; then
  publish_dpf=true
fi
case "${1:-}" in
  '') ;;
  --dpf-only)
    [ "$provisioning_mode" = dpf ] || {
      echo "--dpf-only requires DPF provisioning mode" >&2
      exit 2
    }
    publish_pxe=false
    ;;
  --pxe-only)
    publish_dpf=false
    ;;
  *)
    echo "usage: $0 [--dpf-only|--pxe-only]" >&2
    exit 2
    ;;
esac

site_root=$(mktemp "$runtime_dir/nico-local-site-root.XXXXXX")
cleanup() {
  rm -f -- "$site_root"
}
trap cleanup EXIT HUP INT TERM
chmod 0600 "$site_root"
kube get secret "$source_secret" -n "$source_namespace" \
  -o 'go-template={{index .data "tls.crt" | base64decode}}' >"$site_root"
[ -s "$site_root" ] || {
  echo "NICo site root secret $source_namespace/$source_secret is empty" >&2
  exit 1
}

if [ "$publish_pxe" = true ]; then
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
      ' sh "$destination" <"$site_root"
fi

if [ "$publish_dpf" = true ]; then
  kube create secret generic "$dpf_secret" -n "$dpf_namespace" \
    --from-file="ca.crt=$site_root" --dry-run=client -o yaml |
    kube apply -f - >/dev/null
  kube label secret "$dpf_secret" -n "$dpf_namespace" \
    dpu.nvidia.com/image-pull-secret= --overwrite >/dev/null
fi

trap - EXIT HUP INT TERM
if ! cleanup; then
  echo "failed to remove the temporary NICo site root" >&2
  exit 1
fi
case "$publish_pxe:$publish_dpf" in
  true:true) echo "published the active NICo site root for PXE and DPF bootstrap" ;;
  true:false) echo "published the active NICo site root for DPU Scout bootstrap" ;;
  false:true) echo "published the active NICo site root for DPF bootstrap" ;;
esac
