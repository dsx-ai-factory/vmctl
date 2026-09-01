#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly EXAMPLE_DIR="$(cd -- "$TEST_DIR/../.." && pwd)"
readonly REPO_ROOT="$(cd -- "$EXAMPLE_DIR/../.." && pwd)"
readonly LAUNCHER="$EXAMPLE_DIR/dpu/run-scout.sh"

fixture=$(mktemp -d "${TMPDIR:-/tmp}/vm-nico-scout-test.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/vm-nico-scout-test.*) ;;
  *) printf 'Refusing unsafe Scout fixture path: %s\n' "$fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT

mkdir -p "$fixture/bin" "$fixture/state"
printf '%s\n' \
  "NICO_CORE_API=https://nico.example.test:1079" \
  "DPU_MACHINE_INTERFACE_ID=11111111-2222-3333-4444-555555555555" \
  "DPU_FACTORY_MAC=02:00:00:01:00:02" \
  >"$fixture/environment"
printf '%s\n' 'test root CA' >"$fixture/root.pem"

cat >"$fixture/bin/curl" <<'SCRIPT'
#!/bin/sh
exit 0
SCRIPT
chmod 0755 "$fixture/bin/curl"

cat >"$fixture/forge-scout" <<'SCRIPT'
#!/bin/sh
printf 'called\n' >>"$SCOUT_CALLS_FILE"
printf '%s\n' "$@" >"$SCOUT_ARGS_FILE"
printf '%s\n' "$DPU_FACTORY_MAC" >"$SCOUT_FACTORY_MAC_FILE"
exit "${SCOUT_EXIT_CODE:-0}"
SCRIPT
chmod 0755 "$fixture/forge-scout"

export SCOUT_ARGS_FILE="$fixture/args"
export SCOUT_CALLS_FILE="$fixture/calls"
export SCOUT_FACTORY_MAC_FILE="$fixture/factory-mac"
export VM_NICO_SCOUT_ENVIRONMENT_FILE="$fixture/environment"
export VM_NICO_SCOUT_ROOT_CA="$fixture/root.pem"
export VM_NICO_SCOUT_BINARY="$fixture/forge-scout"
export VM_NICO_SCOUT_STATE_DIRECTORY="$fixture/state"

PATH="$fixture/bin:$PATH" sh "$LAUNCHER" >/dev/null
test -f "$fixture/state/completed"
mapfile -t arguments <"$fixture/args"
expected=(
  "--api=https://nico.example.test:1079"
  "--root-ca=$fixture/root.pem"
  "--machine-interface-id=11111111-2222-3333-4444-555555555555"
  "--mode=standalone"
  "auto-detect"
)
[[ "${arguments[*]}" == "${expected[*]}" ]] || {
  printf 'Scout arguments do not match the discovery contract.\n' >&2
  printf 'received: %s\n' "${arguments[*]}" >&2
  exit 1
}
grep -Fqx '02:00:00:01:00:02' "$fixture/factory-mac"

PATH="$fixture/bin:$PATH" sh "$LAUNCHER" >/dev/null
[[ $(wc -l <"$fixture/calls") -eq 1 ]] || {
  printf 'completed Scout discovery was run more than once.\n' >&2
  exit 1
}

rm -f "$fixture/state/completed"
if SCOUT_EXIT_CODE=1 PATH="$fixture/bin:$PATH" sh "$LAUNCHER" >/dev/null 2>&1; then
  printf 'Scout launcher accepted a failed discovery command.\n' >&2
  exit 1
fi
test ! -e "$fixture/state/completed"

readonly SCOUT_SERVICE="$EXAMPLE_DIR/dpu/vm-nico-dpu-scout.service"
grep -Fqx 'Before=vm-nico-dhcp-server.service vm-nico-dpu-agent.service' "$SCOUT_SERVICE"
if grep -Eq '^(After|Requires)=.*vm-nico-dhcp-server\.service' "$SCOUT_SERVICE"; then
  printf 'Scout must prepare the Podman store before the DHCP service starts.\n' >&2
  exit 1
fi
mapfile -t image_preparation < <(grep '^ExecStartPre=' "$SCOUT_SERVICE")
expected_image_preparation=(
  'ExecStartPre=/usr/bin/podman system check --repair --force'
  'ExecStartPre=/usr/bin/podman pull ${NICO_DHCP_SERVER_IMAGE}'
  'ExecStartPre=/usr/bin/podman pull ${NICO_DPU_AGENT_IMAGE}'
  'ExecStartPre=/usr/bin/sync'
)
[[ "${image_preparation[*]}" == "${expected_image_preparation[*]}" ]] || {
  printf 'Scout does not repair, pre-pull, and flush DPU images in order.\n' >&2
  printf 'received: %s\n' "${image_preparation[*]}" >&2
  exit 1
}
grep -Fqx 'Requires=vm-nico-dpu-scout.service' "$EXAMPLE_DIR/dpu/vm-nico-dpu-agent-scout.conf"
grep -Fq -- '--bin forge-dpu-agent --bin forge-dhcp-server --bin forge-scout' \
  "$REPO_ROOT/library/nico/images/build-arm64-nico.sh"
grep -Fq 'source      = var.nico_scout_binary' "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq 'vm-nico-dpu-scout.service vm-nico-dpu-agent.service' \
  "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq "s/--pull=always/--pull=never/g" "$EXAMPLE_DIR/dpu/Image.pkr.hcl"

printf 'NICo-local Scout lifecycle assets are valid.\n'
