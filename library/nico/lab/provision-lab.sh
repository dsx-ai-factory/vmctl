#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

kubectl=${NICO_LOCAL_KUBECTL_BIN:-/snap/microk8s/current/kubectl}
kubeconfig=${NICO_LOCAL_KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}
assets=${NICO_LOCAL_ASSETS:-/usr/share/nico-local}
provisioned_marker=${NICO_LOCAL_PROVISIONED_MARKER:-/var/lib/vm/nico-local-provisioned}

if [[ -f "$provisioned_marker" ]]; then
  printf 'NICo-local cluster was already enrolled.\n'
  exit 0
fi

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
PXE_ARTIFACT_IMAGE=localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts \
  "$assets/attach-nico.sh"

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
  "$assets/publish-site-root.sh"

KUBECTL_BIN=$kubectl \
KUBECONFIG=$kubeconfig \
NICO_LOCAL_REGISTRY_ENDPOINT=localhost:32000 \
  "$assets/seed-credentials.sh"

install -d -m 0755 "$(dirname -- "$provisioned_marker")"
: >"$provisioned_marker"
printf 'NICo-local cluster attachments, credentials, and site root are ready.\n'
