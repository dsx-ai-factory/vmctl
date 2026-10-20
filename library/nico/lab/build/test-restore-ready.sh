#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT HUP INT TERM
export VM_NICO_READY_FILE="$work/ready"
export VM_NICO_INITIALIZED_FILE="$work/initialized"
export NICO_LOCAL_PREPARED_MARKER="$work/prepared"
export NICO_LOCAL_PROVISIONED_MARKER="$work/provisioned"
export VM_NICO_ENVIRONMENT_FILE="$work/environment"
export VM_NICO_CERT_HISTORY="$work/history"
export VM_NICO_CERT_ACTIVE="$work/active"
export VM_NICO_IP_COMMAND="$work/ip"
export VM_NICO_MICROK8S_COMMAND="$work/microk8s"
export VM_NICO_PUBLISHED_COMMAND="$work/published"
export VM_NICO_CONFIGURATION_PENDING="$work/pending"
export VM_NICO_READINESS_LOCK="$work/readiness.lock"
export TEST_CALLS="$work/calls"
cat > "$work/ip" <<'MOCK'
#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
printf '%s\n' "ip:$*" >> "$TEST_CALLS"
[ "$*" = "-d link show dev $5" ] || exit 99
[ "${FAIL_CHECK:-}" != "$5" ] || exit 1
if [ "${FAIL_CHECK:-}" = "not-bridge" ]; then printf '%s\n' 'ether link'; else printf '%s\n' ' link bridge forward_delay 1500'; fi
MOCK
cat > "$work/microk8s" <<'MOCK'
#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
printf '%s\n' "microk8s:$*" >> "$TEST_CALLS"
case "$*" in
 'status --wait-ready') check=microk8s ;;
 'kubectl --request-timeout=20s get nodes -o name')
  [ "${FAIL_CHECK:-}" != nodes-query ] || exit 1
  if [ "${FAIL_CHECK:-}" = nodes-extra ]; then printf '%s\n' node/nico-control-plane node/extra
  elif [ "${FAIL_CHECK:-}" = nodes-empty ]; then :
  else printf '%s\n' node/nico-control-plane; fi
  exit 0 ;;
 'kubectl --request-timeout=20s rollout status deployment/nico-api -n nico-system --timeout=10s') check=api ;;
 'kubectl --request-timeout=20s rollout status deployment/nico-rest-api -n nico-rest --timeout=10s') check=rest ;;
 'kubectl --request-timeout=10s get deployment '* )
  if [ "${FAIL_CHECK:-}" = pxe-zero ]; then echo 0; else echo 1; fi
  exit 0 ;;
 'kubectl --request-timeout=10s rollout status deployment/'*) check=pxe-rollout ;;
 *) exit 99 ;;
esac
[ "${FAIL_CHECK:-}" != "$check" ]
MOCK
cat > "$work/published" <<'MOCK'
#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
printf '%s\n' published >> "$TEST_CALLS"
[ "${FAIL_CHECK:-}" != published ]
MOCK
chmod +x "$work/ip" "$work/microk8s" "$work/published"
reset_case() {
 rm -f "$VM_NICO_CONFIGURATION_PENDING"
 rm -rf -- "$VM_NICO_CERT_ACTIVE" "$VM_NICO_CERT_HISTORY"
 mkdir "$VM_NICO_CERT_HISTORY"
 : > "$VM_NICO_INITIALIZED_FILE"
 : > "$NICO_LOCAL_PREPARED_MARKER"
 : > "$NICO_LOCAL_PROVISIONED_MARKER"
 printf '%s\n' NICO_OOB_MAC=example > "$VM_NICO_ENVIRONMENT_FILE"
 : > "$TEST_CALLS"
 : > "$VM_NICO_READY_FILE"
 export FAIL_CHECK=
}
count=0
for check in pending initialized prepared provisioned pxe-zero pxe-rollout environment nico-vm-admin nico-vm-oob nico-vm-fabric not-bridge history cert-active microk8s nodes-query nodes-extra nodes-empty api rest published; do
 reset_case
 case "$check" in
 pending) touch "$VM_NICO_CONFIGURATION_PENDING" ;;
 initialized) rm "$VM_NICO_INITIALIZED_FILE" ;;
 prepared) rm "$NICO_LOCAL_PREPARED_MARKER" ;;
 provisioned) rm "$NICO_LOCAL_PROVISIONED_MARKER" ;;
 environment) rm "$VM_NICO_ENVIRONMENT_FILE" ;;
 history) rmdir "$VM_NICO_CERT_HISTORY" ;;
 cert-active) mkdir "$VM_NICO_CERT_ACTIVE" ;;
 *) export FAIL_CHECK=$check ;;
 esac
 if "$script_dir/restore-ready.sh" > "$work/output" 2>&1; then printf 'FAIL: accepted %s\n' "$check" >&2; exit 1; fi
 [ ! -e "$VM_NICO_READY_FILE" ] || { printf 'FAIL: stale marker survived %s\n' "$check" >&2; exit 1; }
 grep -q 'NICo readiness recovery failed:' "$work/output" || { printf 'FAIL: missing failure context %s\n' "$check" >&2; exit 1; }
 if [ "$check" = initialized ]; then [ ! -s "$TEST_CALLS" ] || exit 1; fi
 case "$check" in
 initialized) expected='successful initialization has not completed' ;;
 prepared) expected='control-plane preparation has not completed' ;;
 provisioned) expected='discovery provisioning has not completed' ;;
 pending) expected='example configuration is incomplete' ;;
 pxe-zero) expected='nico-pxe has no desired replicas' ;;
 pxe-rollout) expected='nico-pxe rollout is not ready' ;;
 *) expected= ;;
 esac
 if [ -n "$expected" ]; then
   printf 'NICo readiness recovery failed: %s\n' "$expected" > "$work/expected"
   cmp "$work/expected" "$work/output"
 fi
 count=$((count+1))
done
for oob in yes no; do
 reset_case
 rm "$VM_NICO_READY_FILE"
 if [ "$oob" = no ]; then printf '%s\n' 'OTHER_SETTING=example' > "$VM_NICO_ENVIRONMENT_FILE"; export FAIL_CHECK=nico-vm-oob; fi
 "$script_dir/restore-ready.sh" > "$work/output" 2>&1
 [ -f "$VM_NICO_READY_FILE" ]
 grep -q '^published$' "$TEST_CALLS"
 if [ "$oob" = no ]; then
  if grep -q 'nico-vm-oob' "$TEST_CALLS"; then printf 'FAIL: optional OOB checked\n' >&2; exit 1; fi
 fi
 count=$((count+1))
done
printf 'PASS: %s readiness recovery cases\n' "$count"
