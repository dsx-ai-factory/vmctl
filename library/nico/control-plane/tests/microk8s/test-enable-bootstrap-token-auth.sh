#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../../build" && pwd)
work_dir=$(mktemp -d)
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

api_server_args=$work_dir/kube-apiserver
command_dir=$work_dir/commands
command_log=$work_dir/commands.log
install -d -m 0755 "$command_dir"
printf '%s\n' '--secure-port=16443' >"$api_server_args"

cat >"$command_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'microk8s %s\n' "$*" >>"$VM_NICO_BOOTSTRAP_AUTH_TEST_LOG"
test "$*" = 'status --wait-ready'
SCRIPT
cat >"$command_dir/snap" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'snap %s\n' "$*" >>"$VM_NICO_BOOTSTRAP_AUTH_TEST_LOG"
case "$*" in
  'restart microk8s'|'watch --last=service-control') ;;
  *) exit 1 ;;
esac
SCRIPT
chmod +x "$command_dir/microk8s" "$command_dir/snap"

VM_NICO_MICROK8S_COMMAND="$command_dir/microk8s" \
VM_NICO_SNAP_COMMAND="$command_dir/snap" \
VM_NICO_KUBE_APISERVER_ARGS="$api_server_args" \
VM_NICO_BOOTSTRAP_AUTH_TEST_LOG="$command_log" \
  sh "$nico_dir/enable-bootstrap-token-auth.sh"

grep -Fxq -- '--enable-bootstrap-token-auth=true' "$api_server_args"
test "$(grep -Fxc -- '--enable-bootstrap-token-auth=true' "$api_server_args")" -eq 1
cat >"$work_dir/commands.expected" <<'EOF'
snap restart microk8s
snap watch --last=service-control
microk8s status --wait-ready
EOF
cmp "$work_dir/commands.expected" "$command_log"

VM_NICO_MICROK8S_COMMAND="$command_dir/microk8s" \
VM_NICO_SNAP_COMMAND="$command_dir/snap" \
VM_NICO_KUBE_APISERVER_ARGS="$api_server_args" \
VM_NICO_BOOTSTRAP_AUTH_TEST_LOG="$command_log" \
  sh "$nico_dir/enable-bootstrap-token-auth.sh"
cmp "$work_dir/commands.expected" "$command_log"

printf '%s\n' '--enable-bootstrap-token-auth=false' >"$api_server_args"
if VM_NICO_MICROK8S_COMMAND="$command_dir/microk8s" \
    VM_NICO_SNAP_COMMAND="$command_dir/snap" \
    VM_NICO_KUBE_APISERVER_ARGS="$api_server_args" \
    VM_NICO_BOOTSTRAP_AUTH_TEST_LOG="$command_log" \
      sh "$nico_dir/enable-bootstrap-token-auth.sh" 2>/dev/null; then
  echo "conflicting bootstrap-token authentication setting was accepted" >&2
  exit 1
fi
grep -Fxq -- '--enable-bootstrap-token-auth=false' "$api_server_args"
cmp "$work_dir/commands.expected" "$command_log"
