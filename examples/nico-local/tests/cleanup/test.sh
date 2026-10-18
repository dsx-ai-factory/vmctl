#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
mkdir -p "$fixture/example/output"
cp "$example_dir/down.sh" "$example_dir/topology.sh" "$example_dir/vm.yaml" "$fixture/example/"
NICO_LOCAL_HOST_COUNT=3 python3 "$example_dir/render-stack.py" >"$fixture/example/output/stack.yaml"
export NICO_LOCAL_HOST_COUNT=3

cat >"$fixture/stop-power-controller" <<'SCRIPT'
#!/bin/sh
exit 1
SCRIPT
chmod 0755 "$fixture/stop-power-controller"

cat >"$fixture/vm" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VM_CALLS"
case "$1:$2" in
  shell:nico-local-dpf-nico)
    case "$*" in
      *'sudo test -x /usr/share/nico-local/detach-nico.sh'*) exit 0 ;;
      *'/usr/share/nico-local/detach-nico.sh'*) exit 1 ;;
    esac
    ;;
  stack:down)
    exit "${STACK_DOWN_EXIT:-0}"
    ;;
esac
echo "unexpected vm invocation: $*" >&2
exit 2
SCRIPT
chmod 0755 "$fixture/vm"

output=$(VM_BIN="$fixture/vm" VM_CALLS="$fixture/calls" \
  NICO_LOCAL_STOP_POWER_CONTROLLER_COMMAND="$fixture/stop-power-controller" \
  "$fixture/example/down.sh" 2>&1)
grep -Fq 'warning: failed to stop the legacy NICo-local power controller' <<<"$output"
grep -Fq 'warning: failed to detach NICo-local guest resources' <<<"$output"
grep -Fq 'stack down --force --remove-orphans -f ' "$fixture/calls"
test ! -e "$fixture/example/output/stack.yaml"
NICO_LOCAL_HOST_COUNT=3 python3 "$example_dir/render-stack.py" >"$fixture/example/output/stack.yaml"

if VM_BIN="$fixture/vm" VM_CALLS="$fixture/calls" STACK_DOWN_EXIT=7 \
    NICO_LOCAL_STOP_POWER_CONTROLLER_COMMAND="$fixture/stop-power-controller" \
    "$fixture/example/down.sh" >/dev/null 2>&1; then
  echo 'NICo-local cleanup ignored a stack-down failure' >&2
  exit 1
else
  status=$?
fi
test "$status" -eq 7
test -s "$fixture/example/output/stack.yaml"

printf 'NICo-local cleanup always removes the stack and preserves its result.\n'

# Interrupt the actual E2E entry point while its run stage returns success.
# A stopped run must neither report success nor tear down diagnostic evidence.
cp "$example_dir/test.sh" "$example_dir/progress.sh" "$fixture/example/"
cat > "$fixture/example/run.sh" <<'SCRIPT'
#!/bin/sh
kill -TERM "$PPID"
exit 0
SCRIPT
cat > "$fixture/example/down.sh" <<'SCRIPT'
#!/bin/sh
touch "$UNEXPECTED_CLEANUP"
SCRIPT
chmod +x "$fixture/example/run.sh" "$fixture/example/down.sh"
status=0
UNEXPECTED_CLEANUP="$fixture/unexpected-cleanup" VM_BIN="$fixture/vm" \
  sh "$fixture/example/test.sh" > "$fixture/result" 2>&1 || status=$?
test "$status" -eq 143
test ! -e "$fixture/unexpected-cleanup"
printf 'Interrupted E2E exits with signal status and preserves the lab.\n'
