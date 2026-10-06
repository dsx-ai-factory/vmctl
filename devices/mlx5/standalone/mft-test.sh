#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly fixture
readonly stack=${MLX5_STACK:-"$fixture/vm.yaml"}
readonly control=${1:?usage: mft-test.sh /path/to/mlx5-control /path/to/mlx5-backend /path/to/mft.deb}
readonly backend=${2:?expected mlx5-backend}
readonly package=${3:?expected official MFT 4.34.1-25 package}
readonly evidence=${MLX5_MFT_RESULTS_DIR:-"$fixture/../../../build/mlx5-mft-evidence"}
[[ -x $control && -x $backend && -f $package ]]
command -v vm >/dev/null
case $(dpkg-deb -f "$package" Architecture) in
    arm64) checksum=5a42f6e47957c2c80b4c08b0087da2aa088d958d1a72eda1fb29275d979f8afe ;;
    amd64) checksum=a46ba562edc274fc3f6a6d817bc43edec89d93cbf9a6cb5a6a870fa5a0655627 ;;
    *) echo 'Expected an Arm64 or AMD64 MFT package.' >&2; exit 1 ;;
esac
printf '%s  %s\n' "$checksum" "$package" | sha256sum -c -
mkdir -p "$evidence"
results=$(mktemp -d "$evidence/run.XXXXXX")
readonly results
cleanup() {
    local result=$?
    trap - EXIT
    if [[ $result != 0 ]]; then
        for machine in mlx5-host mlx5-dpu; do
            if ! vm shell "$machine" -- sudo bash -c '
                failed=0
                for command in "dmesg" "devlink port show" "ip -details link show" "journalctl -u mlx5-backend@nic.service --no-pager -n 100"; do
                    bash -c "$command" || failed=1
                done
                exit "$failed"
            ' > "$results/$machine-failure.log" 2>&1; then
                printf 'Warning: incomplete failure diagnostics for %s.\n' "$machine" >&2
            fi
        done
    fi
    if ! vm stack down --force -f "$stack"; then
        echo 'MFT stack cleanup failed.' >&2
        result=1
    fi
    exit "$result"
}
trap cleanup EXIT
vm stack up -f "$stack"
for machine in mlx5-host mlx5-dpu; do
    vm cp "$control" "$machine:/tmp/mlx5-control"
    vm cp "$fixture/guest.sh" "$machine:/tmp/mlx5-standalone"
    vm cp "$package" "$machine:/tmp/mft.deb"
    vm cp "$fixture/mft-install.sh" "$machine:/tmp/mft-install.sh"
    vm cp "$fixture/mft-guest.sh" "$machine:/tmp/mft-guest.sh"
    vm cp "$fixture/flint-guest.py" "$machine:/var/tmp/flint-guest.py"
    vm cp "$fixture/mft-actions.sh" "$machine:/var/tmp/mft-actions.sh"
    vm cp "$fixture/firmware-guest.sh" "$machine:/var/tmp/firmware-guest.sh"
done
vm cp "$backend" mlx5-dpu:/tmp/mlx5-backend
vm cp "$fixture/../guest/mlx5-backend@.service" mlx5-dpu:/tmp/mlx5-backend@.service
vm shell mlx5-host -- sudo bash /tmp/mlx5-standalone install host
bash "$fixture/ovs-install.sh"
vm shell mlx5-dpu -- sudo bash /tmp/mlx5-standalone install dpu
serial=$(bash "$fixture/identity-test.sh")
for machine in mlx5-host mlx5-dpu; do
    vm shell "$machine" -- sudo bash /tmp/mft-install.sh /tmp/mft.deb
done
failure=0
for machine in mlx5-host mlx5-dpu; do
    printf '\nOfficial MFT probe: %s\n' "$machine"
    if ! vm shell "$machine" -- sudo bash /tmp/mft-guest.sh; then
        failure=1
    fi
    vm cp "$machine:/var/tmp/mft-traces" "$results/$machine"
done
action() {
    local machine=$1
    shift
    vm shell "$machine" -- sudo bash /var/tmp/mft-actions.sh "$@"
}
wait_mode() {
    local machine=$1 expected=$2 deadline=$((SECONDS + 180))
    # VM start precedes SSH/backend readiness. Only read-only assertions are
    # retried; a submitted mutation can have an uncertain outcome.
    until action "$machine" mode "$expected"; do
        [[ $SECONDS -lt $deadline ]] || return 1
        printf 'Waiting for %s MFT path to reconnect.\n' "$machine" >&2
        sleep 2
    done
}
firmware() {
    vm shell "$1" -- sudo bash /var/tmp/firmware-guest.sh "${@:2}"
}
assert_configuration() {
    local saved=$1 effective=$2 saved_enabled=$3 effective_enabled=$4 snapshot
    snapshot=$(firmware mlx5-dpu snapshot)
    printf '%s\n' "$snapshot"
    python3 - "$snapshot" "$saved" "$effective" "$saved_enabled" "$effective_enabled" <<'PYCODE'
import json, sys
c = json.loads(sys.argv[1])
assert c['saved'] == {'num_vfs': int(sys.argv[2]), 'sriov_enabled': sys.argv[4] == '1'}, c
assert c['effective'] == {'num_vfs': int(sys.argv[3]), 'sriov_enabled': sys.argv[5] == '1'}, c
PYCODE
}
replace_dpu() {
    local before after previous observed
    before=$(vm device inspect mlx5-standalone/nic)
    previous=$(firmware mlx5-dpu snapshot)
    vm cp mlx5-dpu:/var/tmp/mft-traces "$results/dpu-before-replacement"
    vm stop mlx5-dpu
    vm rm mlx5-dpu
    vm stack up -f "$stack"
    vm shell mlx5-dpu -- test ! -e /usr/local/bin/mlx5-backend
    vm cp "$control" mlx5-dpu:/tmp/mlx5-control
    vm cp "$backend" mlx5-dpu:/tmp/mlx5-backend
    vm cp "$fixture/guest.sh" mlx5-dpu:/tmp/mlx5-standalone
    vm cp "$fixture/../guest/mlx5-backend@.service" mlx5-dpu:/tmp/mlx5-backend@.service
    vm cp "$package" mlx5-dpu:/tmp/mft.deb
    vm cp "$fixture/mft-install.sh" mlx5-dpu:/tmp/mft-install.sh
    vm cp "$fixture/mft-actions.sh" mlx5-dpu:/var/tmp/mft-actions.sh
    vm cp "$fixture/firmware-guest.sh" mlx5-dpu:/var/tmp/firmware-guest.sh
    bash "$fixture/ovs-install.sh"
    vm shell mlx5-dpu -- sudo bash /tmp/mlx5-standalone install dpu
    vm shell mlx5-dpu -- sudo bash /tmp/mft-install.sh /tmp/mft.deb
    after=$(vm device inspect mlx5-standalone/nic)
    observed=$(firmware mlx5-dpu snapshot)
    [[ $previous == "$observed" ]]
    python3 - "$before" "$after" <<'PYCODE'
import json, sys
old, new = map(json.loads, sys.argv[1:])
assert old['id'] == new['id']
assert old['descriptor']['filesystem'] and new['descriptor']['filesystem']
old_ports, new_ports = ({p['name']: p for p in d['ports']} for d in [old, new])
for port in old_ports:
    assert old_ports[port]['binding_id'] == new_ports[port]['binding_id']
assert old_ports['server']['machine_id'] != new_ports['server']['machine_id']
print('MLX5_DPU_OS_REPLACEMENT_STATE_PASSED')
PYCODE
    action mlx5-host mode RESTRICTED
    action mlx5-dpu mode RESTRICTED
    action mlx5-host deny-nv
    action mlx5-host deny-privilege
}
flint_identity() {
    local snapshot expected machine
    snapshot=$(firmware mlx5-dpu snapshot)
    expected=$(python3 -c 'import json,sys; print("02%08x00" % json.loads(sys.argv[1])["device_id"])' "$snapshot")
    [[ $expected == "$factory_mac" ]] || { echo 'Factory MAC changed across reset.' >&2; return 1; }
    for machine in mlx5-host mlx5-dpu; do
        vm shell "$machine" -- sudo python3 /var/tmp/flint-guest.py "$expected" "${1:-query}"
    done
}
acceptance() {
    local factory_mac
    factory_mac=$(firmware mlx5-dpu snapshot | python3 -c 'import json,sys; print("02%08x00" % json.load(sys.stdin)["device_id"])')
    flint_identity override
    for machine in mlx5-host mlx5-dpu; do
        action "$machine" mode RESTRICTED
    done
    action mlx5-host deny-privilege
    action mlx5-host deny-nv
    action mlx5-dpu privilege
    action mlx5-host mode PRIVILEGED
    action mlx5-dpu mode PRIVILEGED
    action mlx5-host set-nv 1
    assert_configuration 1 2 1 1
    firmware mlx5-host capacity 2
    vm shell mlx5-dpu -- sudo systemctl stop mlx5-backend@nic.service
    action mlx5-host mode PRIVILEGED
    action mlx5-host nv 1
    vm shell mlx5-dpu -- sudo systemctl start mlx5-backend@nic.service
    for machine in mlx5-host mlx5-dpu; do
        wait_mode "$machine" PRIVILEGED
        action "$machine" nv 1
    done
    action mlx5-dpu restrict
    action mlx5-host deny-nv
    action mlx5-host deny-privilege
    # Retain the VM disks while recreating both QEMU processes.
    vm stop mlx5-host
    vm start mlx5-host
    wait_mode mlx5-host RESTRICTED
    firmware mlx5-host capacity 1
    assert_configuration 1 1 1 1
    vm stop mlx5-dpu
    vm start mlx5-dpu
    for machine in mlx5-host mlx5-dpu; do
        wait_mode "$machine" RESTRICTED
        action "$machine" nv 1
    done
    action mlx5-dpu set-sriov 0 1
    assert_configuration 1 1 0 1
    vm stop mlx5-host
    vm start mlx5-host
    wait_mode mlx5-host RESTRICTED
    firmware mlx5-host capacity 0
    assert_configuration 1 1 0 0
    action mlx5-dpu set-sriov 1 2
    vm stop mlx5-host
    vm start mlx5-host
    wait_mode mlx5-host RESTRICTED
    firmware mlx5-host capacity 2
    assert_configuration 2 2 1 1
    printf 'MLX5_RESET_CONFIGURATION_PASSED\n'
    flint_identity
    action mlx5-dpu reset-nv
    flint_identity
    bash "$fixture/identity-test.sh" "$serial"
    if [[ ${MLX5_TEST_DPU_REPLACEMENT:-0} == 1 ]]; then
        replace_dpu
    else
        printf 'MLX5_DPU_OS_REPLACEMENT_SKIPPED: stack-aware VM replacement is not available.\n'
    fi
    printf 'MLX5_OFFICIAL_MFT_STATE_PASSED\n'
    bash "$fixture/capacity-test.sh"
    bash "$fixture/identity-test.sh" "$serial"
    bash "$fixture/packet-test.sh"
    bash "$fixture/vf-test.sh"
    vm shell mlx5-dpu -- sudo systemctl restart mlx5-backend@nic.service
    vm shell mlx5-host -- ping -c 4 -W 3 198.18.0.1
    vm shell mlx5-dpu -- sudo journalctl -u mlx5-backend@nic.service --no-pager -n 25
    printf 'MLX5_DPU_RECONCILE_FORWARDING_PASSED\n'
    bash "$fixture/ovs-test.sh"
}
if [[ $failure == 0 ]]; then
    # Run in a separate strict shell: testing a shell function with `if !`
    # would disable errexit inside its body and hide failed assertions.
    export -f action wait_mode firmware assert_configuration replace_dpu flint_identity acceptance
    export fixture stack control backend package results serial
    if ! bash -euo pipefail -c acceptance; then
        failure=1
    fi
    for machine in mlx5-host mlx5-dpu; do
        vm cp "$machine:/var/tmp/mft-traces" "$results/$machine-actions"
    done
fi
printf 'MFT syscall traces: %s\n' "$results"
printf 'MLX5_OFFICIAL_MFT_EXIT=%d\n' "$failure"
exit "$failure"
