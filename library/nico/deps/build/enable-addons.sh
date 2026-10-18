#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -ge 2 ] || {
  echo "usage: $0 MICROK8S ADDON..." >&2
  exit 2
}

microk8s=$1
shift
retry_delay=${VM_NICO_ADDON_RETRY_DELAY_SECONDS:-2}
case "$retry_delay" in
  *[!0-9]*|'') echo "VM_NICO_ADDON_RETRY_DELAY_SECONDS must be a non-negative integer" >&2; exit 2 ;;
esac

registry_rendered=
cleanup() {
  result=$?
  trap - EXIT
  if [ -n "$registry_rendered" ] && ! rm -f -- "$registry_rendered"; then
    echo "failed to remove temporary registry manifest: $registry_rendered" >&2
    result=1
  fi
  exit "$result"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

registry_created() {
  "$microk8s" kubectl --request-timeout=30s get -n container-registry \
    deployment/registry service/registry persistentvolumeclaim/registry-claim >/dev/null &&
    "$microk8s" kubectl --request-timeout=30s get -n kube-public \
      configmap/local-registry-hosting >/dev/null
}

for addon in "$@"; do
  attempt=1
  while :; do
    if "$microk8s" enable "$addon"; then
      case "$addon" in
        registry|core/registry)
          if registry_created; then
            break
          fi
          # MicroK8s 1.32's registry hook ignores kubectl apply failures, and
          # enable skips partial installs once the Deployment exists. Reapply
          # its shipped manifest with checked errors, not a copied chart or
          # patched hook. Keep its default 20Gi storage request.
          echo "warning: registry resources are incomplete; reapplying the shipped MicroK8s manifest" >&2
          if [ -z "$registry_rendered" ]; then
            registry_manifest=${VM_NICO_REGISTRY_MANIFEST:-/var/snap/microk8s/common/addons/core/addons/registry/registry.yaml}
            registry_rendered=$(mktemp)
            sed 's/\$DISKSIZE/20Gi/g' "$registry_manifest" >"$registry_rendered"
          fi
          if "$microk8s" kubectl --request-timeout=30s apply -f "$registry_rendered" && registry_created; then
            break
          else
            status=$?
          fi
          ;;
        *) break ;;
      esac
    else
      status=$?
    fi
    if [ "$attempt" -ge 5 ]; then
      echo "MicroK8s add-on $addon failed after $attempt attempts" >&2
      exit "$status"
    fi
    echo "warning: MicroK8s add-on $addon failed with status $status; retrying" >&2
    sleep "$retry_delay"
    attempt=$((attempt + 1))
  done
done
