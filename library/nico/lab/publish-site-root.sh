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

if [ "$provisioning_mode" = pxe ]; then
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
  exit 0
fi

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

kube create secret generic "$dpf_secret" -n "$dpf_namespace" \
  --from-file="ca.crt=$site_root" --dry-run=client -o yaml |
  kube apply -f - >/dev/null
kube label secret "$dpf_secret" -n "$dpf_namespace" \
  dpu.nvidia.com/image-pull-secret= --overwrite >/dev/null

trap - EXIT HUP INT TERM
if ! cleanup; then
  echo "failed to remove the temporary NICo site root" >&2
  exit 1
fi
echo "published the active NICo site root for PXE and DPF bootstrap"
