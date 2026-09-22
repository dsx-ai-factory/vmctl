#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly stack=${MLX5_STACK:-"$fixture/vm.yaml"}
readonly control=${1:?usage: test.sh /path/to/mlx5-control /path/to/mlx5-backend}
readonly backend=${2:?usage: test.sh /path/to/mlx5-control /path/to/mlx5-backend}
[[ -x $control && -x $backend ]]
command -v vm >/dev/null
command -v python3 >/dev/null

cleanup() {
    local status=$?
    trap - EXIT
    if ! vm stack down --force -f "$stack"; then
        echo 'Standalone stack cleanup failed.' >&2
        status=1
    fi
    exit "$status"
}
trap cleanup EXIT

client() {
    local machine=$1
    shift
    vm shell "$machine" -- sudo /usr/local/libexec/mlx5-standalone client "$@"
}

assert_state() {
    local machine=$1 mode=$2 generation=$3 observed
    shift 3
    observed=$(client "$machine" "$@")
    printf '%s: %s\n' "$machine" "$observed"
    python3 - "$observed" "$mode" "$generation" <<'PY'
import json, sys
actual = json.loads(sys.argv[1])
expected = {"mode": sys.argv[2], "generation": int(sys.argv[3])}
if actual != expected:
    raise SystemExit(f"unexpected state: {actual!r}; expected {expected!r}")
PY
}

assert_rejected() {
    local machine=$1 expected=$2 output
    shift 2
    if output=$(client "$machine" "$@" 2>&1); then
        echo 'Device unexpectedly accepted the request.' >&2
        exit 1
    fi
    printf '%s: %s\n' "$machine" "$output"
    [[ $output == *"$expected"* ]]
}

wait_client() {
    local machine=$1 deadline=$((SECONDS + 180))
    # Queries can be retried during reconnect. Mutations are never retried.
    until client "$machine" query; do
        [[ $SECONDS -lt $deadline ]] || return 1
        printf 'Waiting for %s control path to reconnect.\n' "$machine" >&2
        sleep 2
    done
}

vm stack up -f "$stack"
for machine in mlx5-host mlx5-dpu; do
    vm cp "$control" "$machine:/tmp/mlx5-control"
    vm cp "$fixture/guest.sh" "$machine:/tmp/mlx5-standalone"
done
vm cp "$backend" mlx5-dpu:/tmp/mlx5-backend
vm cp "$fixture/../guest/mlx5-backend@.service" mlx5-dpu:/tmp/mlx5-backend@.service
vm shell mlx5-host -- sudo bash /tmp/mlx5-standalone install host
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-standalone install dpu

wait_client mlx5-host
wait_client mlx5-dpu
serial=$(bash "$fixture/identity-test.sh")
assert_state mlx5-host zero-trust 1 query
assert_state mlx5-dpu zero-trust 1 query
assert_rejected mlx5-host 'Device mode denies this host operation' set-mode --mode trusted-host --generation 1
assert_state mlx5-dpu trusted-host 2 set-mode --mode trusted-host --generation 1
assert_state mlx5-host trusted-host 2 query
assert_rejected mlx5-host 'Device configuration changed before this request' set-mode --mode zero-trust --generation 1
assert_state mlx5-host zero-trust 3 set-mode --mode zero-trust --generation 2
assert_state mlx5-dpu zero-trust 3 query
assert_rejected mlx5-host 'Device mode denies this host operation' set-mode --mode trusted-host --generation 3

vm shell mlx5-dpu -- sudo systemctl restart mlx5-backend@nic.service
assert_state mlx5-host zero-trust 3 query
assert_state mlx5-dpu zero-trust 3 query

# The OS service does not own firmware; controls work while it is stopped.
vm shell mlx5-dpu -- sudo systemctl stop mlx5-backend@nic.service
assert_state mlx5-host zero-trust 3 query
vm shell mlx5-dpu -- sudo systemctl start mlx5-backend@nic.service
wait_client mlx5-host
assert_state mlx5-host zero-trust 3 query

# Recreate each QEMU process while retaining its VM disk and device identity.
vm stop mlx5-host
assert_state mlx5-dpu trusted-host 4 set-mode --mode trusted-host --generation 3
vm start mlx5-host
wait_client mlx5-host
assert_state mlx5-host trusted-host 4 query
vm stop mlx5-dpu
vm start mlx5-dpu
wait_client mlx5-dpu
wait_client mlx5-host
assert_state mlx5-dpu trusted-host 4 query
assert_state mlx5-host trusted-host 4 query
assert_state mlx5-dpu zero-trust 5 set-mode --mode zero-trust --generation 4
assert_rejected mlx5-host 'Device mode denies this host operation' set-mode --mode trusted-host --generation 5
assert_state mlx5-host zero-trust 5 query
vm shell mlx5-dpu -- sudo systemctl is-active mlx5-backend@nic.service
vm shell mlx5-dpu -- sudo journalctl -u mlx5-backend@nic.service --no-pager -n 30
printf 'MLX5_TRIPLE_ATTACHMENT_PASSED\n'
bash "$fixture/identity-test.sh" "$serial"
bash "$fixture/packet-test.sh"
bash "$fixture/vf-test.sh"

if [[ ${MLX5_TEST_OVS:-0} == 1 ]]; then
    bash "$fixture/ovs-test.sh"
fi
