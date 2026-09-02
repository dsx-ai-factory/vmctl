#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

kubectl=/snap/microk8s/current/kubectl
kubeconfig=/var/snap/microk8s/current/credentials/client.config
assets=/usr/share/nico-local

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

printf 'NICo-local cluster attachments, credentials, and site root are ready.\n'
