#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
lab_dir=$repo_root/library/nico/lab
fixture=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-startup-test.XXXXXX")
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

if rg -n 'rollout restart' \
    "$lab_dir/attach-nico.sh" \
    "$example_dir/prepare.sh" \
    "$repo_root/examples/nico-local-dpf/prepare.sh"; then
  printf 'NICo-local startup must not perform rolling restarts.\n' >&2
  exit 1
fi
for script in attach-nico.sh detach-nico.sh; do
  grep -Fq 'KUBECONFIG=${KUBECONFIG:-/var/snap/microk8s/current/credentials/client.config}' \
    "$lab_dir/$script" || {
      printf '%s must use the MicroK8s-owned kubeconfig without relying on HOME.\n' \
        "$script" >&2
      exit 1
    }
done
grep -Fq -- '--ignore-not-found --grace-period=0 --force --wait=true' \
  "$lab_dir/attach-nico.sh"
grep -Fq 'quiesce_deployment nico-rest nico-rest-api' \
  "$lab_dir/finalize.sh"
awk '
  $1 == "name:" && $2 == "nico-local-dhcp-relay" { relay = 1 }
  relay && $1 == "replicas:" { exit !($2 == 0) }
  END { if (!relay) exit 1 }
' "$lab_dir/k8s/dhcp-relay.yaml"

cat >"$fixture/step" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$(basename -- "$0") $*" >>"$STARTUP_LOG"
SCRIPT
chmod 0755 "$fixture/step"
for command in configure-runtime deps-first-boot configure-dpf-bfb \
  refresh-certificates check-published; do
  cp "$fixture/step" "$fixture/$command"
done
cat >"$fixture/configure-topology" <<'SCRIPT'
#!/bin/sh
set -eu
test "${VM_NICO_DEFER_APPLICATION_START:-}" = true
printf 'configure-topology %s\n' "$*" >>"$STARTUP_LOG"
SCRIPT
cat >"$fixture/systemctl" <<'SCRIPT'
#!/bin/sh
set -eu
test "$*" = 'restart vm-nico-vault-unseal.service'
printf 'systemctl %s\n' "$*" >>"$STARTUP_LOG"
SCRIPT
cat >"$fixture/prepare-control-plane" <<'SCRIPT'
#!/bin/sh
set -eu
test "$*" = --prepare-control-plane
printf 'prepare-control-plane %s %s\n' \
  "$*" "$NICO_LOCAL_PXE_ARTIFACT_IMAGE" >>"$STARTUP_LOG"
SCRIPT
cat >"$fixture/provision-lab" <<'SCRIPT'
#!/bin/sh
set -eu
test "$NICO_DPF_HELM_REPOSITORY" = oci://nico-local.test/nico
printf 'provision-lab %s\n' "$*" >>"$STARTUP_LOG"
SCRIPT
chmod 0755 "$fixture/configure-topology" "$fixture/systemctl" \
  "$fixture/prepare-control-plane" "$fixture/provision-lab"
cat >"$fixture/environment" <<'EOF'
NICO_DPF_HELM_REPOSITORY=oci://nico-local.test/nico
EOF
printf 'dpf\n' >"$fixture/provisioning-mode"

STARTUP_LOG="$fixture/startup.log" \
VM_NICO_CONFIGURE_RUNTIME_COMMAND="$fixture/configure-runtime" \
VM_NICO_DEPS_FIRST_BOOT_COMMAND="$fixture/deps-first-boot" \
VM_NICO_CONFIGURE_TOPOLOGY_COMMAND="$fixture/configure-topology" \
VM_NICO_REFRESH_CERTIFICATES_COMMAND="$fixture/refresh-certificates" \
VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
VM_NICO_SYSTEMCTL_COMMAND="$fixture/systemctl" \
NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND="$fixture/configure-dpf-bfb" \
NICO_LOCAL_PREPARE_CONTROL_PLANE_COMMAND="$fixture/prepare-control-plane" \
NICO_LOCAL_PROVISION_LAB_COMMAND="$fixture/provision-lab" \
NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND="$fixture/check-published" \
NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
VM_NICO_READY_FILE="$fixture/ready" \
VM_NICO_SERIAL_DEVICE="$fixture/serial" \
  "$lab_dir/first-boot.sh"
cat >"$fixture/expected" <<'EOF'
configure-runtime 
deps-first-boot 
configure-topology 
configure-dpf-bfb
refresh-certificates 
systemctl restart vm-nico-vault-unseal.service
prepare-control-plane --prepare-control-plane localhost:32000/nico/nvmetal-carbide:nico-local-pxe-artifacts
provision-lab
check-published 
EOF
cmp "$fixture/expected" "$fixture/startup.log"
test -f "$fixture/ready"
grep -Fxq 'VM-NICO-CONTROL-PLANE/1 READY' "$fixture/serial"

mkdir "$fixture/assets"
for command in attach-nico publish-site-root seed-credentials; do
  cp "$fixture/step" "$fixture/assets/$command.sh"
done
printf 'pxe\n' >"$fixture/provisioning-mode"
: >"$fixture/enrollment.log"
STARTUP_LOG="$fixture/enrollment.log" \
NICO_LOCAL_ASSETS="$fixture/assets" \
NICO_LOCAL_KUBECTL_BIN="$fixture/kubectl" \
NICO_LOCAL_KUBECONFIG="$fixture/kubeconfig" \
NICO_LOCAL_PROVISIONED_MARKER="$fixture/provisioned" \
NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
NICO_LOCAL_SYSTEMCTL_COMMAND="$fixture/systemctl" \
  "$lab_dir/provision-lab.sh" >/dev/null
test -f "$fixture/provisioned"
test "$(wc -l <"$fixture/enrollment.log")" -eq 4
STARTUP_LOG="$fixture/enrollment.log" \
NICO_LOCAL_ASSETS="$fixture/assets" \
NICO_LOCAL_KUBECTL_BIN="$fixture/kubectl" \
NICO_LOCAL_KUBECONFIG="$fixture/kubeconfig" \
NICO_LOCAL_PROVISIONED_MARKER="$fixture/provisioned" \
NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
NICO_LOCAL_SYSTEMCTL_COMMAND="$fixture/systemctl" \
  "$lab_dir/provision-lab.sh" >"$fixture/repeated"
test "$(wc -l <"$fixture/enrollment.log")" -eq 4
grep -Fxq 'NICo-local cluster was already enrolled.' "$fixture/repeated"

printf 'NICo-local quiesced startup and one-shot enrollment activation are valid.\n'
