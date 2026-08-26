#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly EXAMPLE_DIR="$REPOSITORY_DIR/examples/nico-local"
readonly IMAGE="$EXAMPLE_DIR/dpu/Image.pkr.hcl"
readonly AGENT_SERVICE="$EXAMPLE_DIR/dpu/vm-nico-dpu-agent.service"
readonly RUNNER="$EXAMPLE_DIR/run.sh"
readonly BUILDER="$EXAMPLE_DIR/build-arm64-nico.sh"
readonly REFRESH="$EXAMPLE_DIR/refresh-dpu-shim.sh"
readonly VERIFY="$EXAMPLE_DIR/verify-agents.sh"

require_text() {
  local file=$1
  local expected=$2
  if ! grep -F -- "$expected" "$file" >/dev/null; then
    printf 'NICo local DPU workflow is missing %s in %s.\n' "$expected" "$file" >&2
    return 1
  fi
}

reject_text() {
  local file=$1
  local retired=$2
  if grep -F -- "$retired" "$file" >/dev/null; then
    printf 'NICo local DPU workflow still references retired component %s in %s.\n' \
      "$retired" "$file" >&2
    return 1
  fi
}

for expected in \
  'init-container' \
  '--bootstrap-ca-source=mounted' \
  '/opt/forge/forge_root.pem:/var/run/secrets/nico-bootstrap-ca/ca.pem:ro' \
  '/data:/data:Z' \
  '/sys:/sys' \
  '/dev:/dev' \
  '/usr/local/bin/flint:/usr/local/bin/flint:ro'; do
  require_text "$AGENT_SERVICE" "$expected"
done

for expected in \
  'variable "nico_forge_root_ca"' \
  'cat >/opt/forge/config.toml' \
  'is-fake-dpu = false' \
  'source      = var.nico_forge_root_ca' \
  'sudo install -m 0644 /tmp/forge_root.pem /opt/forge/forge_root.pem'; do
  require_text "$IMAGE" "$expected"
done

for expected in \
  '-n cert-manager get secret site-root' \
  'go-template={{index .data "tls.crt" | base64decode}}' \
  'openssl x509 -in "$site_root_tmp" -checkend 0 -noout' \
  'export PKR_VAR_nico_forge_root_ca="$site_root"'; do
  require_text "$RUNNER" "$expected"
done

for file in "$IMAGE" "$AGENT_SERVICE" "$RUNNER" "$BUILDER"; do
  for retired in \
    nico-dpu-bootstrap \
    nico_dpu_bootstrap \
    forge-scout \
    vm-nico-scout \
    nico_scout_binary; do
    reject_text "$file" "$retired"
  done
done

if [[ -e "$EXAMPLE_DIR/dpu/vm-nico-scout.service" ]]; then
  printf 'NICo local still packages the retired standalone Scout service.\n' >&2
  exit 1
fi

for guard in nico-dpu-bootstrap forge-scout vm-nico-scout.service; do
  require_text "$REFRESH" "$guard"
  require_text "$VERIFY" "$guard"
done

for file in \
  "$IMAGE" \
  "$AGENT_SERVICE" \
  "$EXAMPLE_DIR/dpu/vm-nico-dhcp-server.service" \
  "$EXAMPLE_DIR/dpu/vm-nico-agent-filesystem.conf"; do
  reject_text "$file" '/var/lib/nico-hardware-shim/hbn'
done

printf 'NICo local uses the real DPU agent init-container enrollment workflow.\n'
