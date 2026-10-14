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
bash "$fixture/ovs-install.sh"
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-standalone install dpu

wait_client mlx5-host
wait_client mlx5-dpu
serial=$(bash "$fixture/identity-test.sh")
generation=$(client mlx5-host query | python3 -c 'import json,sys; print(json.load(sys.stdin)["generation"])')
for machine in mlx5-host mlx5-dpu; do
    assert_state "$machine" zero-trust "$generation" query
    assert_rejected "$machine" 'Device configuration denies this operation' set-mode --mode trusted-host --generation "$generation"
done
vm shell mlx5-dpu -- sudo systemctl restart mlx5-backend@nic.service
assert_state mlx5-host zero-trust "$generation" query
# Host PCI enumeration must also work with the DPU QEMU process absent.
vm stop mlx5-dpu
vm stop mlx5-host
vm start mlx5-host
deadline=$((SECONDS + 180))
# vm start returns before guest SSH is ready; retry only this read-only probe.
until vm shell mlx5-host -- sudo bash -se <<'GUEST'
pf=$(/usr/local/libexec/mlx5-standalone find-client)
[[ $(cat "$pf/sriov_totalvfs") == 2 ]]
GUEST
do
    [[ $SECONDS -lt $deadline ]] || exit 1
    sleep 2
done
printf 'MLX5_HOST_BOOT_WITHOUT_AUTHORITY_PASSED\n'
vm start mlx5-dpu
wait_client mlx5-dpu
wait_client mlx5-host
for machine in mlx5-host mlx5-dpu; do
    assert_state "$machine" zero-trust "$generation" query
done
vm shell mlx5-dpu -- sudo systemctl is-active mlx5-backend@nic.service
vm shell mlx5-dpu -- sudo journalctl -u mlx5-backend@nic.service --no-pager -n 30
printf 'MLX5_TRIPLE_ATTACHMENT_PASSED\n'
bash "$fixture/identity-test.sh" "$serial"
bash "$fixture/packet-test.sh"
bash "$fixture/vf-test.sh"

bash "$fixture/ovs-test.sh"
