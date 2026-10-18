#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
# The single-node lab cannot schedule a second 8 GiB API pod. Configure the
# Kubernetes Deployment, never NICo's upstream chart template. Reapply after
# image-owned Helm upgrades, which render the upstream RollingUpdate default.
"$microk8s" kubectl --request-timeout=30s patch deployment/nico-api \
  -n nico-system --type=merge \
  -p '{"spec":{"strategy":{"type":"Recreate","rollingUpdate":null}}}' >/dev/null
