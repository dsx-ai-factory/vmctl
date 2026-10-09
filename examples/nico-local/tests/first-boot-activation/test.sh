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
  configure-dpf-bfb configure-hbn-chart configure-hardware-chart configure-ovs-cni refresh-certificates start-site-agent provision-lab check-published network-diagnostics; do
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
test "$NICO_DPF_HELM_REPOSITORY" = oci://192.168.49.250:32443/nico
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
  "$fixture"/refresh-certificates "$fixture"/start-site-agent "$fixture"/provision-lab \
  "$fixture"/check-published "$fixture"/attach-nico "$fixture"/systemctl
printf 'dpf\n' >"$fixture/provisioning-mode"
printf 'NICO_DPF_HELM_REPOSITORY=oci://192.168.49.250:32443/nico\n' \
  >"$fixture/environment"

run_first_boot() {
STARTUP_LOG="$fixture/startup.log" \
VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
VM_NICO_NETWORK_DIAGNOSTICS_COMMAND="$fixture/network-diagnostics" \
VM_NICO_CONFIGURE_RUNTIME_COMMAND="$fixture/configure-runtime" \
VM_NICO_CONFIGURE_TOPOLOGY_COMMAND="$fixture/configure-topology" \
NICO_LOCAL_IMAGE_TOPOLOGY_FILE="$fixture/image-topology.json" \
NICO_LOCAL_IMAGE_TOPOLOGY_COMMAND="$fixture/image-topology" \
VM_NICO_DEPS_FIRST_BOOT_COMMAND="$fixture/deps-first-boot" \
NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND="$fixture/configure-dpf-bfb" \
NICO_LOCAL_CONFIGURE_HBN_CHART_COMMAND="$fixture/configure-hbn-chart" \
NICO_LOCAL_CONFIGURE_HARDWARE_CHART_COMMAND="$fixture/configure-hardware-chart" \
NICO_LOCAL_CONFIGURE_OVS_CNI_COMMAND="$fixture/configure-ovs-cni" \
VM_NICO_REFRESH_CERTIFICATES_COMMAND="$fixture/refresh-certificates" \
VM_NICO_SYSTEMCTL_COMMAND="$fixture/systemctl" \
NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND="$fixture/attach-nico" \
NICO_LOCAL_START_SITE_AGENT_COMMAND="$fixture/start-site-agent" \
NICO_LOCAL_PROVISION_LAB_COMMAND="$fixture/provision-lab" \
NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND="$fixture/check-published" \
NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
VM_NICO_READY_FILE="$fixture/ready" \
VM_NICO_SERIAL_DEVICE="$fixture/serial" \
  "$first_boot"
}
run_first_boot

cat >"$fixture/expected" <<'EOF'
configure-runtime
deps-first-boot
configure-topology
configure-dpf-bfb
configure-hbn-chart
configure-hardware-chart
configure-ovs-cni
refresh-certificates
systemctl restart vm-nico-vault-unseal.service
attach-nico --prepare-control-plane localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
start-site-agent
provision-lab
check-published
EOF
cmp "$fixture/expected" "$fixture/startup.log"
test -f "$fixture/ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 READY' "$fixture/serial"
echo 'First boot imports runtime DPF settings before activating discovery.'

# Fixed-topology lab images must never mutate Helm topology at runtime.
printf '{}\n' >"$fixture/image-topology.json"
cp "$fixture/step" "$fixture/image-topology"
chmod +x "$fixture/image-topology"
: >"$fixture/startup.log"
run_first_boot
grep -Fxq "image-topology validate $fixture/image-topology.json" "$fixture/startup.log"
if grep -Eq '^configure-(topology|dpf-bfb|hbn-chart|hardware-chart|ovs-cni)$' "$fixture/startup.log"; then
  echo 'baked image reapplied its topology at runtime' >&2
  exit 1
fi
printf '#!/bin/sh\nexit 44\n' >"$fixture/image-topology"
rm "$fixture/ready"
: >"$fixture/startup.log"
result=0
run_first_boot || result=$?
test "$result" -eq 44
test ! -e "$fixture/ready"
if grep -Eq 'configure-topology|attach-nico|provision-lab' "$fixture/startup.log"; then
  echo 'topology mismatch did not stop activation' >&2
  exit 1
fi
rm "$fixture/image-topology.json"
echo 'Baked topology skips runtime upgrade; topology drift prevents activation.'
run_first_boot

# A failed image-owned CNI selection must stop launch before discovery, not
# produce a Ready marker and leave an outer installer to repair the cluster.
printf '#!/bin/sh\nexit 42\n' >"$fixture/configure-ovs-cni"
rm "$fixture/ready"
: >"$fixture/startup.log"
if run_first_boot; then
  echo 'first boot ignored failed CNI selection' >&2
  exit 1
else
  test "$?" -eq 42
fi
test ! -e "$fixture/ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 ERROR' "$fixture/serial"
grep -Fxq network-diagnostics "$fixture/startup.log"
if grep -Eq 'attach-nico|provision-lab|check-published' "$fixture/startup.log"; then
  echo 'first boot continued after failed CNI selection' >&2
  exit 1
fi

# The shared PXE-only image does not need DPF CNI artifacts or configuration.
printf 'pxe\n' >"$fixture/provisioning-mode"
: >"$fixture/startup.log"
run_first_boot
test -f "$fixture/ready"
if grep -Eq 'configure-(hbn-chart|hardware-chart|ovs-cni)' "$fixture/startup.log"; then
  echo 'PXE-only first boot invoked DPF configuration' >&2
  exit 1
fi
echo 'CNI failure stops DPF activation; PXE-only images remain independent.'

# Temporal failure must prevent enrollment and the Ready marker, even when
# Kubernetes reports the agent pod itself as Ready.
printf '#!/bin/sh\nexit 43\n' >"$fixture/start-site-agent"
rm "$fixture/ready"
: >"$fixture/startup.log"
result=0
run_first_boot || result=$?
test "$result" -eq 43
test ! -e "$fixture/ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 ERROR' "$fixture/serial"
if grep -Eq 'provision-lab|check-published' "$fixture/startup.log"; then
  echo 'first boot continued after failed site-agent startup' >&2
  exit 1
fi
echo 'Site-agent startup failure prevents enrollment and readiness.'
