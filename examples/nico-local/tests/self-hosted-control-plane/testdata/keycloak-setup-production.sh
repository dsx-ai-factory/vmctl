#!/usr/bin/env bash
set -euo pipefail

NS="${KEYCLOAK_NS:-nico-rest}"

echo "  Waiting for Keycloak to be ready..."
kubectl rollout status deployment/keycloak -n "${NS}" --timeout=180s

echo "  Keycloak ready (realm: nico, client: nico-rest)"
