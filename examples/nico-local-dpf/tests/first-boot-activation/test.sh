#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
first_boot=$repo_root/library/nico/lab/first-boot.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT

cat >"$fixture/step" <<'EOF'
#!/bin/sh
set -eu
printf '%s%s%s\n' "$(basename -- "$0")" "${*:+ }" "$*" >>"$STARTUP_LOG"
EOF
for command in configure-runtime configure-topology deps-first-boot \
  configure-dpf-bfb refresh-certificates provision-lab check-published; do
  cp "$fixture/step" "$fixture/$command"
done
cat >"$fixture/attach-nico" <<'EOF'
#!/bin/sh
set -eu
test "$*" = --prepare-control-plane
image=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:?}
printf 'attach-nico %s %s\n' "$*" "$image" >>"$STARTUP_LOG"
EOF
cat >"$fixture/provision-lab" <<'EOF'
#!/bin/sh
set -eu
test "$NICO_DPF_HELM_REPOSITORY" = oci://192.168.49.250:32000/nico
printf 'provision-lab%s%s\n' "${*:+ }" "$*" >>"$STARTUP_LOG"
EOF
cat >"$fixture/systemctl" <<'EOF'
#!/bin/sh
set -eu
printf 'systemctl %s\n' "$*" >>"$STARTUP_LOG"
EOF
chmod +x "$fixture"/step "$fixture"/configure-runtime \
  "$fixture"/configure-topology "$fixture"/deps-first-boot \
  "$fixture"/configure-dpf-bfb \
  "$fixture"/refresh-certificates "$fixture"/provision-lab \
  "$fixture"/check-published "$fixture"/attach-nico "$fixture"/systemctl
printf 'dpf\n' >"$fixture/provisioning-mode"
printf 'NICO_DPF_HELM_REPOSITORY=oci://192.168.49.250:32000/nico\n' \
  >"$fixture/environment"

STARTUP_LOG="$fixture/startup.log" \
VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
VM_NICO_CONFIGURE_RUNTIME_COMMAND="$fixture/configure-runtime" \
VM_NICO_CONFIGURE_TOPOLOGY_COMMAND="$fixture/configure-topology" \
VM_NICO_DEPS_FIRST_BOOT_COMMAND="$fixture/deps-first-boot" \
NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND="$fixture/configure-dpf-bfb" \
VM_NICO_REFRESH_CERTIFICATES_COMMAND="$fixture/refresh-certificates" \
VM_NICO_SYSTEMCTL_COMMAND="$fixture/systemctl" \
NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND="$fixture/attach-nico" \
NICO_LOCAL_PROVISION_LAB_COMMAND="$fixture/provision-lab" \
NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND="$fixture/check-published" \
NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
VM_NICO_READY_FILE="$fixture/ready" \
VM_NICO_SERIAL_DEVICE="$fixture/serial" \
  "$first_boot"

cat >"$fixture/expected" <<'EOF'
configure-runtime
deps-first-boot
configure-topology
configure-dpf-bfb
refresh-certificates
systemctl restart vm-nico-vault-unseal.service
attach-nico --prepare-control-plane localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
provision-lab
check-published
EOF
cmp "$fixture/expected" "$fixture/startup.log"
test -f "$fixture/ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 READY' "$fixture/serial"
echo 'First boot imports runtime DPF settings before activating discovery.'
