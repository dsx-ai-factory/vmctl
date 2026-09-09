#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly TEST_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly EXAMPLE_DIR="$(cd -- "$TEST_DIR/../.." && pwd)"
readonly REPO_ROOT="$(cd -- "$EXAMPLE_DIR/../.." && pwd)"
readonly LAUNCHER="$EXAMPLE_DIR/dpu/run-scout.sh"
readonly CONTAINER_PREPARER="$EXAMPLE_DIR/dpu/prepare-containers.sh"
readonly PULL_POLICY="$EXAMPLE_DIR/dpu/configure-container-pull-policy.sh"
readonly SITE_ROOT_PUBLISHER="$REPO_ROOT/library/nico/lab/publish-site-root.sh"
readonly SCOUT_BUILDER="$REPO_ROOT/library/nico/build-scout.sh"
readonly PREPARER="$EXAMPLE_DIR/prepare.sh"

fixture=$(mktemp -d "${TMPDIR:-/tmp}/vm-nico-scout-test.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/vm-nico-scout-test.*) ;;
  *) printf 'Refusing unsafe Scout fixture path: %s\n' "$fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT

mkdir -p "$fixture/bin" "$fixture/state"
printf '%s\n' \
  "NICO_CORE_API=https://nico.example.test:1079" \
  "NICO_PXE_URL=http://nico-pxe.example.test:8080" \
  "DPU_MACHINE_INTERFACE_ID=11111111-2222-3333-4444-555555555555" \
  "DPU_FACTORY_MAC=02:00:00:01:00:02" \
  >"$fixture/environment"
printf '%s\n' 'stale root CA' >"$fixture/root.pem"

cat >"$fixture/bin/curl" <<'SCRIPT'
#!/bin/sh
set -eu
output=
url=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output)
      shift
      output=$1
      ;;
    http://*|https://*) url=$1 ;;
  esac
  shift
done
case "$url" in
  */public/blobs/internal/site-root.pem)
    printf '%s\n' 'current root CA' >"$output"
    ;;
  https://nico.example.test:1079) ;;
  *) printf 'unexpected curl URL: %s\n' "$url" >&2; exit 2 ;;
esac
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
grep -Fqx 'current root CA' "$fixture/root.pem"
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

cat >"$fixture/bin/podman" <<'SCRIPT'
#!/bin/sh
printf 'podman %s\n' "$*" >>"$PODMAN_CALLS_FILE"
if [ "$*" = "system check --repair --force" ]; then
  exit "${PODMAN_CHECK_EXIT_CODE:-0}"
fi
if [ "$*" = "system reset --force" ]; then
  exit "${PODMAN_RESET_EXIT_CODE:-0}"
fi
SCRIPT
chmod 0755 "$fixture/bin/podman"

cat >"$fixture/bin/sync" <<'SCRIPT'
#!/bin/sh
printf 'sync\n' >>"$PODMAN_CALLS_FILE"
SCRIPT
chmod 0755 "$fixture/bin/sync"

export PODMAN_CALLS_FILE="$fixture/podman-calls"
export VM_NICO_PODMAN_BINARY="$fixture/bin/podman"
export VM_NICO_SYNC_BINARY="$fixture/bin/sync"
export NICO_DHCP_SERVER_IMAGE=registry.example.test/nico/dhcp:test
export NICO_DPU_AGENT_IMAGE=registry.example.test/nico/agent:test

sh "$CONTAINER_PREPARER"
mapfile -t podman_calls <"$PODMAN_CALLS_FILE"
expected_podman_calls=(
  'podman rm --force --ignore vm-nico-dhcp-server vm-nico-dpu-agent'
  'podman system check --repair --force'
  'podman pull registry.example.test/nico/dhcp:test'
  'podman pull registry.example.test/nico/agent:test'
  'sync'
)
[[ "${podman_calls[*]}" == "${expected_podman_calls[*]}" ]] || {
  printf 'DPU container preparation does not repair and pull in order.\n' >&2
  printf 'received: %s\n' "${podman_calls[*]}" >&2
  exit 1
}

: >"$PODMAN_CALLS_FILE"
PODMAN_CHECK_EXIT_CODE=1 sh "$CONTAINER_PREPARER" >/dev/null 2>&1
mapfile -t podman_calls <"$PODMAN_CALLS_FILE"
expected_podman_calls=(
  'podman rm --force --ignore vm-nico-dhcp-server vm-nico-dpu-agent'
  'podman system check --repair --force'
  'podman system reset --force'
  'podman pull registry.example.test/nico/dhcp:test'
  'podman pull registry.example.test/nico/agent:test'
  'sync'
)
[[ "${podman_calls[*]}" == "${expected_podman_calls[*]}" ]] || {
  printf 'DPU container preparation did not reset a store that repair rejected.\n' >&2
  printf 'received: %s\n' "${podman_calls[*]}" >&2
  exit 1
}

: >"$PODMAN_CALLS_FILE"
if PODMAN_CHECK_EXIT_CODE=1 PODMAN_RESET_EXIT_CODE=1 \
  sh "$CONTAINER_PREPARER" >/dev/null 2>&1; then
  printf 'DPU container preparation ignored a failed store reset.\n' >&2
  exit 1
fi
if grep -Fq 'podman pull ' "$PODMAN_CALLS_FILE"; then
  printf 'DPU container preparation pulled images after a failed store reset.\n' >&2
  exit 1
fi

readonly SCOUT_SERVICE="$EXAMPLE_DIR/dpu/vm-nico-dpu-scout.service"
grep -Fqx 'Before=vm-nico-dhcp-server.service vm-nico-dpu-agent.service' "$SCOUT_SERVICE"
if grep -Eq '^(After|Requires)=.*vm-nico-dhcp-server\.service' "$SCOUT_SERVICE"; then
  printf 'Scout must prepare the Podman store before the DHCP service starts.\n' >&2
  exit 1
fi
grep -Fqx 'ExecStartPre=/usr/local/libexec/prepare-nico-dpu-containers' "$SCOUT_SERVICE"
grep -Fqx 'Requires=vm-nico-dpu-scout.service' "$EXAMPLE_DIR/dpu/vm-nico-dpu-agent-scout.conf"
grep -Fq -- '--bin carbide-fmds --bin forge-dpu-agent --bin forge-dhcp-server --bin forge-scout' \
  "$REPO_ROOT/library/nico/images/build-arm64-nico.sh"
grep -Fq 'git -C "$source_dir" fetch --depth 1 --no-tags origin "$revision"' \
  "$SCOUT_BUILDER"
grep -Fq 'git -C "$source_dir" checkout --detach "$source_revision"' \
  "$SCOUT_BUILDER"
if grep -Fq 'git -C "$source_dir" rev-parse' "$SCOUT_BUILDER"; then
  printf 'NICo Scout performs an extra Git inspection outside its exact source-fetch workflow.\n' >&2
  exit 1
fi
if grep -Fq 'infra-controller/archive/$revision.tar.gz' "$SCOUT_BUILDER"; then
  printf 'NICo Scout still builds from an archive that cannot embed its version.\n' >&2
  exit 1
fi
grep -Fq 'source      = var.nico_scout_binary' "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq 'source      = "prepare-containers.sh"' "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq '/usr/local/libexec/prepare-nico-dpu-containers' "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq 'vm-nico-dpu-scout.service vm-nico-dpu-agent.service' \
  "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq 'source      = "configure-container-pull-policy.sh"' \
  "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
grep -Fq 'configure-nico-dpu-container-pull-policy /etc/systemd/system/vm-nico-dpu-agent.service /etc/systemd/system/vm-nico-dhcp-server.service' \
  "$EXAMPLE_DIR/dpu/Image.pkr.hcl"
cp "$REPO_ROOT/library/dpu/vm-nico-dpu-agent.service" "$fixture/agent.service"
cp "$REPO_ROOT/library/dpu/vm-nico-dhcp-server.service" "$fixture/dhcp.service"
sh "$PULL_POLICY" "$fixture/agent.service" "$fixture/dhcp.service"
if grep -Fq -- '--pull=always' "$fixture/agent.service" "$fixture/dhcp.service"; then
  printf 'NICo-local DPU pull-policy helper retained concurrent pulls.\n' >&2
  exit 1
fi
[[ $(grep -F -- '--pull=never' "$fixture/agent.service" "$fixture/dhcp.service" | wc -l) -eq 3 ]]
if grep -Fq 'nico_forge_root_ca' "$EXAMPLE_DIR/dpu/Image.pkr.hcl"; then
  printf 'NICo-local DPU image still embeds a bootstrap control-plane CA.\n' >&2
  exit 1
fi

stack_up_line=$(grep -Fn '"$VM_BIN" stack up -f "$example_dir/vm.yaml"' \
  "$PREPARER" | cut -d: -f1)
site_root_publish_line=$(grep -Fn \
  '/usr/share/nico-local/publish-site-root.sh --pxe-only' \
  "$PREPARER" | cut -d: -f1)
[[ -n "$stack_up_line" && -n "$site_root_publish_line" &&
  "$site_root_publish_line" -gt "$stack_up_line" ]] || {
  printf 'NICo-local preparation does not republish the site root after the final PXE rollout.\n' >&2
  exit 1
}
grep -Fq \
  'NICO_LOCAL_PROVISIONING_MODE_FILE=/usr/share/nico/provisioning-mode' \
  "$PREPARER"

cat >"$fixture/bin/kubectl" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$KUBECTL_CALLS_FILE"
case " $* " in
  *' get secret site-root -n cert-manager '*)
    printf '%s\n' 'current published root CA'
    ;;
  *' exec -i deployment/nico-pxe -n nico-system -c nico-pxe -- '*)
    cat >"$PUBLISHED_ROOT_FILE"
    ;;
  *' create secret generic nico-local-site-root -n dpf-operator-system '*)
    for argument in "$@"; do
      case "$argument" in
        --from-file=ca.crt=*) cat "${argument#--from-file=ca.crt=}" >"$DPF_ROOT_FILE" ;;
      esac
    done
    printf '%s\n' 'apiVersion: v1' 'kind: Secret'
    ;;
  *' apply -f - '*)
    cat >/dev/null
    ;;
  *' label secret nico-local-site-root -n dpf-operator-system dpu.nvidia.com/image-pull-secret= --overwrite '*) ;;
  *)
    printf 'unexpected kubectl invocation: %s\n' "$*" >&2
    exit 2
    ;;
esac
SCRIPT
chmod 0755 "$fixture/bin/kubectl"
export KUBECTL_CALLS_FILE="$fixture/kubectl-calls"
export PUBLISHED_ROOT_FILE="$fixture/published-root"
export DPF_ROOT_FILE="$fixture/dpf-root"
printf '%s\n' dpf >"$fixture/provisioning-mode"
KUBECTL_BIN="$fixture/bin/kubectl" KUBECONFIG="$fixture/kubeconfig" \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
  sh "$SITE_ROOT_PUBLISHER" >/dev/null
grep -Fqx 'current published root CA' "$PUBLISHED_ROOT_FILE"
grep -Fqx 'current published root CA' "$DPF_ROOT_FILE"
grep -Fq -- '--kubeconfig' "$KUBECTL_CALLS_FILE"
grep -Fq 'get secret site-root -n cert-manager' "$KUBECTL_CALLS_FILE"
grep -Fq 'exec -i deployment/nico-pxe -n nico-system -c nico-pxe' \
  "$KUBECTL_CALLS_FILE"
grep -Fq 'dpu.nvidia.com/image-pull-secret= --overwrite' \
  "$KUBECTL_CALLS_FILE"

rm -f "$PUBLISHED_ROOT_FILE" "$DPF_ROOT_FILE"
: >"$KUBECTL_CALLS_FILE"
KUBECTL_BIN="$fixture/bin/kubectl" KUBECONFIG="$fixture/kubeconfig" \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
  sh "$SITE_ROOT_PUBLISHER" --dpf-only >/dev/null
test ! -e "$PUBLISHED_ROOT_FILE"
grep -Fqx 'current published root CA' "$DPF_ROOT_FILE"
if grep -Fq 'exec -i deployment/nico-pxe' "$KUBECTL_CALLS_FILE"; then
  printf 'DPF-only site-root publication waited for the gated PXE deployment.\n' >&2
  exit 1
fi

rm -f "$PUBLISHED_ROOT_FILE" "$DPF_ROOT_FILE"
: >"$KUBECTL_CALLS_FILE"
KUBECTL_BIN="$fixture/bin/kubectl" KUBECONFIG="$fixture/kubeconfig" \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
  sh "$SITE_ROOT_PUBLISHER" --pxe-only >/dev/null
grep -Fqx 'current published root CA' "$PUBLISHED_ROOT_FILE"
test ! -e "$DPF_ROOT_FILE"
if grep -Fq 'dpu.nvidia.com/image-pull-secret=' "$KUBECTL_CALLS_FILE"; then
  printf 'PXE-only site-root publication changed the DPF bootstrap secret.\n' >&2
  exit 1
fi

rm -f "$DPF_ROOT_FILE"
: >"$KUBECTL_CALLS_FILE"
printf '%s\n' pxe >"$fixture/provisioning-mode"
KUBECTL_BIN="$fixture/bin/kubectl" KUBECONFIG="$fixture/kubeconfig" \
  NICO_LOCAL_PROVISIONING_MODE_FILE="$fixture/provisioning-mode" \
  sh "$SITE_ROOT_PUBLISHER" >/dev/null
test ! -e "$DPF_ROOT_FILE"
if grep -Fq 'dpu.nvidia.com/image-pull-secret=' "$KUBECTL_CALLS_FILE"; then
  printf 'PXE provisioning mode unexpectedly published a DPF bootstrap secret.\n' >&2
  exit 1
fi
grep -Fq '"$assets/publish-site-root.sh"' \
  "$REPO_ROOT/library/nico/lab/provision-lab.sh"

cat >"$fixture/bin/git" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$BUILD_SCOUT_GIT_LOG"
case "$1" in
  init)
    mkdir -p "$2"
    ;;
  -C) ;;
  *) exit 2 ;;
esac
SCRIPT
chmod 0755 "$fixture/bin/git"

cat >"$fixture/bin/docker" <<'SCRIPT'
#!/bin/sh
set -eu
case " $* " in
  *" image inspect "*) exit 0 ;;
esac
source_dir=
version=
for argument in "$@"; do
  case "$argument" in
    *:/carbide) source_dir=${argument%:/carbide} ;;
    VERSION=*) version=${argument#VERSION=} ;;
  esac
done
case " $* " in
  *" cargo build "*)
    release_dir=$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release
    mkdir -p "$release_dir"
    for binary in carbide-fmds forge-dpu-agent forge-dhcp-server forge-scout; do
      printf '#!/bin/sh\n# %s\n' "$version" >"$release_dir/$binary"
      chmod 0755 "$release_dir/$binary"
    done
    ;;
esac
SCRIPT
chmod 0755 "$fixture/bin/docker"

build_scout_revision=$(printf 'a%.0s' {1..40})
export BUILD_SCOUT_GIT_LOG=$fixture/build-scout-git.log
export BUILD_SCOUT_REVISION=$build_scout_revision
mkdir -p "$fixture/cargo"
PATH="$fixture/bin:$PATH" CARGO_HOME=$fixture/cargo \
  "$SCOUT_BUILDER" "$build_scout_revision" \
    "$fixture/built-scout" "$fixture/built-scout-revision"
test -x "$fixture/built-scout"
grep -Fq 'v0.0.0-vm' "$fixture/built-scout"
grep -Fqx "$build_scout_revision" "$fixture/built-scout-revision"
grep -Fq "fetch --depth 1 --no-tags origin $build_scout_revision" \
  "$BUILD_SCOUT_GIT_LOG"
grep -Fq "checkout --detach $build_scout_revision" "$BUILD_SCOUT_GIT_LOG"
grep -Fq 'submodule update --init --recursive --depth 1' "$BUILD_SCOUT_GIT_LOG"

printf 'NICo-local Scout lifecycle assets are valid.\n'
