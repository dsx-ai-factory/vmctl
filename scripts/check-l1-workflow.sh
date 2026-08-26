#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly WORKFLOW="$REPOSITORY_DIR/.github/workflows/l1-acceptance.yml"
readonly RUNNER="$REPOSITORY_DIR/integration/scripts/run.sh"
readonly LIBRARY="$REPOSITORY_DIR/integration/scripts/lib.sh"
readonly LIBRARY_BUILD="$REPOSITORY_DIR/integration/scripts/build-library.sh"
readonly LIBRARY_SETUP="$REPOSITORY_DIR/integration/tests/library-images/setup.sh"
readonly LIBRARY_VALIDATE="$REPOSITORY_DIR/integration/tests/library-images/validate.sh"
readonly DPU_TEMPLATE="$REPOSITORY_DIR/library/dpu/Image.pkr.hcl"
readonly DPU_PROVISION="$REPOSITORY_DIR/library/dpu/provision.sh"
readonly ROOTS_DIR="$REPOSITORY_DIR/integration/roots"
readonly BASES_DIR="$REPOSITORY_DIR/integration/bases"
readonly TESTS_DIR="$REPOSITORY_DIR/integration/tests"

require_line() {
  local expected=$1
  if ! grep -Fx -- "$expected" "$WORKFLOW" >/dev/null; then
    printf 'L1 workflow is missing the required line: %s\n' "$expected" >&2
    return 1
  fi
}

require_text() {
  local expected=$1
  if ! grep -F -- "$expected" "$WORKFLOW" >/dev/null; then
    printf 'L1 workflow is missing the required capability check: %s\n' "$expected" >&2
    return 1
  fi
}

require_line '      group: nv-cpu-general'
require_line '      labels: linux-amd64-cpu16'
for capability in \
    'l1-image-build:' \
    'library-amd64-root-build:' \
    'library-arm64-root-build:' \
    'library-build:' \
    '- library-amd64-root-build' \
    '- library-arm64-root-build' \
    'VM_INTEGRATION_LIBRARY_TAG: ${{ github.sha }}' \
    'NVCR_USERNAME: $oauthtoken' \
    'NGC_CLI_API_KEY: ${{ secrets.NGC_CLI_API_KEY }}' \
    'VM_INTEGRATION_PUSH_REPLACE: "1"' \
    'just --justfile integration/Justfile build-push' \
    'library-build ubuntu-26.04-amd64' \
    'library-build ubuntu-26.04-arm64' \
    'library-build "${{ matrix.image }}"' \
    'image:' \
    'ubuntu-26.04-arm64' \
    'dhcp' \
    'dpu' \
    'nat' \
    'pxe' \
    'name: L1 acceptance (${{ matrix.job }})' \
    'max-parallel: 3' \
    'job: default-debian-13' \
    'job: default-ubuntu-22.04' \
    'job: default-ubuntu-24.04' \
    'job: default-ubuntu-26.04' \
    'job: default-rocky-10.2' \
    'job: library-ubuntu-26.04' \
    'base: debian-13' \
    'base: ubuntu-22.04' \
    'base: ubuntu-24.04' \
    'base: ubuntu-26.04' \
    'base: rocky-10.2' \
    'tests: library-images' \
    'run_suffix: -library' \
    'VM_INTEGRATION_BASES: ${{ matrix.base }}' \
    'VM_INTEGRATION_TESTS: ${{ matrix.tests }}' \
    'run: just test-full' \
    'name: l1-results-${{ matrix.job }}-${{ github.run_id }}-${{ github.run_attempt }}' \
    'if [[ -c /dev/kvm ]]' \
    VM_INTEGRATION_ACCELERATION \
    /dev/vhost-vsock \
    /dev/net/tun \
    MemAvailable \
    'df -PB1'; do
  require_text "$capability"
done
if [[ $(grep -Ec '^[[:space:]]+- job: default-' "$WORKFLOW") -ne 5 ]]; then
  printf 'L1 workflow must contain exactly five per-base default acceptance jobs.\n' >&2
  exit 1
fi
if [[ $(grep -Fc -- 'tests: ""' "$WORKFLOW") -ne 5 ]]; then
  printf 'L1 workflow must leave the test selector empty for each default L1 base.\n' >&2
  exit 1
fi
if [[ $(grep -Fc -- 'run: just test-full' "$WORKFLOW") -ne 1 ]]; then
  printf 'L1 workflow must use the canonical test-full recipe for acceptance.\n' >&2
  exit 1
fi
if grep -F -- 'matrix.command' "$WORKFLOW" >/dev/null; then
  printf 'L1 workflow must select acceptance cases through VM_INTEGRATION_TESTS.\n' >&2
  exit 1
fi
if ! grep -Fx -- 'readonly LIBRARY_INTEGRATION_TESTS="library-images"' \
    "$LIBRARY" >/dev/null; then
  printf 'L1 harness does not register the combined reusable-library case.\n' >&2
  exit 1
fi
if ! grep -F -- 'library/dpu' "$LIBRARY" >/dev/null; then
  printf 'L1 harness does not preload the reusable DPU image.\n' >&2
  exit 1
fi
if grep -F -- 'vm-l1' "$WORKFLOW" >/dev/null; then
  printf 'L1 workflow still targets the retired vm-l1 runner label.\n' >&2
  exit 1
fi
for expected in 'readonly ACCELERATION="${VM_INTEGRATION_ACCELERATION:-nested-kvm}"' '--acceleration "$ACCELERATION"'; do
  if ! grep -F -- "$expected" "$RUNNER" >/dev/null; then
    printf 'L1 harness is missing the required acceleration behavior: %s\n' "$expected" >&2
    exit 1
  fi
done
if ! grep -F -- '--env VM_INTEGRATION_ACCELERATION="${VM_INTEGRATION_ACCELERATION:-}"' "$LIBRARY" >/dev/null; then
  printf 'L1 launcher does not forward VM_INTEGRATION_ACCELERATION.\n' >&2
  exit 1
fi
if ! grep -F -- '--env VM_INTEGRATION_LIBRARY_TAG="${VM_INTEGRATION_LIBRARY_TAG:-}"' "$LIBRARY" >/dev/null; then
  printf 'L1 launcher does not forward VM_INTEGRATION_LIBRARY_TAG.\n' >&2
  exit 1
fi
for expected in 'remote_library_reference "$image"' 'image pull' 'image export' 'image import'; do
  if ! grep -F -- "$expected" "$RUNNER" >/dev/null; then
    printf 'L1 harness is missing reusable-library preload behavior: %s\n' "$expected" >&2
    exit 1
  fi
done
for expected in 'image pull' 'image build' 'image push' 'remote_library_reference'; do
  if ! grep -F -- "$expected" "$LIBRARY_BUILD" >/dev/null; then
    printf 'Reusable-library build worker is missing required behavior: %s\n' "$expected" >&2
    exit 1
  fi
done
for expected in \
    'start_vm_daemon "$VM_BINARY" "$STATE_DIR/vm-daemon.log"' \
    'trap stop_vm_daemon EXIT'; do
  if ! grep -F -- "$expected" "$LIBRARY_BUILD" >/dev/null; then
    printf 'Reusable-library build worker is missing daemon lifecycle behavior: %s\n' \
      "$expected" >&2
    exit 1
  fi
done
if grep -F -- '/dev/kvm' "$LIBRARY_BUILD" >/dev/null; then
  printf 'Reusable-library build worker still requires KVM instead of allowing TCG fallback.\n' >&2
  exit 1
fi
if grep -F -- 'image build' "$LIBRARY_SETUP" >/dev/null \
    || grep -F -- 'stack up --build' "$LIBRARY_SETUP" >/dev/null; then
  printf 'Reusable-library L1 setup still builds images instead of consuming NVCR publications.\n' >&2
  exit 1
fi
for root in ubuntu-26.04-amd64 ubuntu-26.04-arm64; do
  first_boot="$REPOSITORY_DIR/library/roots/$root/first-boot.sh"
  template="$REPOSITORY_DIR/library/roots/$root/Image.pkr.hcl"
  if ! grep -F -- 'VM_SSH_AUTHORIZED_KEY' "$first_boot" >/dev/null \
      || ! grep -F -- 'source      = "first-boot.sh"' "$template" >/dev/null; then
    printf 'Reusable-library root does not rotate the build identity after transfer: %s\n' "$root" >&2
    exit 1
  fi
done
for capability in dhcp nat pxe; do
  if ! grep -F -- '/usr/local/libexec/vm-library-authorize-key' \
      "$REPOSITORY_DIR/library/$capability/first-boot.sh" >/dev/null; then
    printf 'Reusable-library capability does not rotate the build identity: %s\n' "$capability" >&2
    exit 1
  fi
done
for expected in \
    'vm_from = "library/ubuntu-26.04-arm64"' \
    'qemu_binary  = "qemu-system-aarch64"' \
    'accelerator  = "tcg"' \
    '"vm.arch"       = "aarch64"'; do
  if ! grep -F -- "$expected" "$DPU_TEMPLATE" >/dev/null; then
    printf 'Reusable DPU template is missing its ARM capability contract: %s\n' \
      "$expected" >&2
    exit 1
  fi
done
for expected in \
    curl \
    libtss2-esys-3.0.2-0t64 \
    libtss2-tctildr0t64 \
    openvswitch-switch \
    openssl \
    podman; do
  if ! grep -F -- "$expected" "$DPU_PROVISION" >/dev/null; then
    printf 'Reusable DPU provisioner is missing prerequisite: %s\n' "$expected" >&2
    exit 1
  fi
done
for expected in \
    'source      = "output/shims/nico-hardware-shim"' \
    'source      = "output/shims/nico-flint"' \
    'source      = "vm-nico-dpu-agent.service"' \
    'source      = "vm-nico-dhcp-server.service"'; do
  if ! grep -F -- "$expected" "$DPU_TEMPLATE" >/dev/null; then
    printf 'Reusable DPU template is missing NICo agent or shim packaging: %s\n' \
      "$expected" >&2
    exit 1
  fi
done
for expected in \
    'expect_layers library/dpu 2' \
    'test "$(uname -m)" = aarch64' \
    'systemctl is-active --quiet openvswitch-switch' \
    'command -v podman' \
    'command -v nico-hardware-shim' \
    'command -v flint' \
    'systemctl cat vm-nico-dpu-agent.service' \
    'systemctl cat vm-nico-dhcp-server.service'; do
  if ! grep -F -- "$expected" "$LIBRARY_VALIDATE" >/dev/null; then
    printf 'Reusable DPU L1 validation is missing contract check: %s\n' "$expected" >&2
    exit 1
  fi
done

while IFS= read -r template; do
  if grep -Eq '^[[:space:]]*accelerator[[:space:]]*=' "$template"; then
    printf 'Native L1 image template forces an accelerator instead of allowing KVM/TCG fallback: %s\n' \
      "$template" >&2
    exit 1
  fi
  if grep -Eq '^[[:space:]]*cpu_model[[:space:]]*=[[:space:]]*"host"' "$template"; then
    printf 'Native L1 image template forces the KVM-only host CPU model: %s\n' "$template" >&2
    exit 1
  fi
done < <(find "$ROOTS_DIR" "$BASES_DIR" "$TESTS_DIR" \
  -type f -name 'Image.pkr.hcl' -print | sort)

for template in \
    "$REPOSITORY_DIR/library/roots/ubuntu-26.04-amd64/Image.pkr.hcl" \
    "$REPOSITORY_DIR/library/dhcp/Image.pkr.hcl" \
    "$REPOSITORY_DIR/library/nat/Image.pkr.hcl" \
    "$REPOSITORY_DIR/library/pxe/Image.pkr.hcl"; do
  if grep -Eq '^[[:space:]]*accelerator[[:space:]]*=' "$template"; then
    printf 'Native reusable-library template forces an accelerator instead of allowing KVM/TCG fallback: %s\n' \
      "$template" >&2
    exit 1
  fi
  if grep -Eq '^[[:space:]]*cpu_model[[:space:]]*=[[:space:]]*"host"' "$template"; then
    printf 'Native reusable-library template forces the KVM-only host CPU model: %s\n' \
      "$template" >&2
    exit 1
  fi
done

for template in \
    "$ROOTS_DIR/rocky-10.2/Image.pkr.hcl" \
    "$BASES_DIR/rocky-10.2/Image.pkr.hcl"; do
  if ! grep -Eq '^[[:space:]]*cpu_model[[:space:]]*=[[:space:]]*"max"' "$template"; then
    printf 'Rocky Linux 10 L1 image template does not expose the x86-64-v3 CPU baseline under TCG: %s\n' \
      "$template" >&2
    exit 1
  fi
done

printf 'L1 workflow runner routing, acceleration fallback, and capability checks are correct.\n'
