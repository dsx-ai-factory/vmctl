#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

NS="${KEYCLOAK_NS:-nico-rest}"

echo "  Waiting for Keycloak to be ready..."
kubectl rollout status deployment/keycloak -n "${NS}" --timeout=180s

echo "  Keycloak ready (realm: nico, client: nico-rest)"
