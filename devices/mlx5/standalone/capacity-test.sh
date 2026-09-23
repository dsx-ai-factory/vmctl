#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# mft-test.sh owns the stack and supplies the installed official MFT tools.
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# Ubuntu clears /tmp at reboot; these payloads must survive host resets.
for machine in mlx5-host mlx5-dpu; do
    vm cp "$fixture/capacity-guest.sh" "$machine:/var/tmp/mlx5-capacity"
    vm cp "$fixture/traffic.py" "$machine:/var/tmp/mlx5-capacity-traffic.py"
done

vm shell mlx5-dpu -- sudo bash /var/tmp/mft-actions.sh set-nv 16
vm shell mlx5-host -- sudo bash /var/tmp/firmware-guest.sh capacity 2
vm stop mlx5-host
vm start mlx5-host
deadline=$((SECONDS+180))
until vm shell mlx5-host -- sudo bash /var/tmp/mft-actions.sh nv 16; do
    [[ $SECONDS -lt $deadline ]] || exit 1
    sleep 2
done
vm shell mlx5-host -- sudo bash /var/tmp/firmware-guest.sh capacity 16
vm shell mlx5-host -- sudo bash /var/tmp/mlx5-capacity host
vm shell mlx5-dpu -- sudo bash /var/tmp/mlx5-capacity dpu
for function in 1 16; do
    vm shell mlx5-host -- sudo ip netns exec "capacity-host-$function" ping -c 3 -W 3 198.18.16.1
    vm shell mlx5-dpu -- sudo ip netns exec "capacity-dpu-$function" ping -c 3 -W 3 198.18.16.2
    vm shell mlx5-dpu -- sudo systemd-run --unit "mlx5-capacity-dpu-$function" --collect \
        ip netns exec "capacity-dpu-$function" python3 /var/tmp/mlx5-capacity-traffic.py serve 198.18.16.1
    vm shell mlx5-host -- sudo ip netns exec "capacity-host-$function" python3 /var/tmp/mlx5-capacity-traffic.py test 198.18.16.1
    vm shell mlx5-host -- sudo systemd-run --unit "mlx5-capacity-host-$function" --collect \
        ip netns exec "capacity-host-$function" python3 /var/tmp/mlx5-capacity-traffic.py serve 198.18.16.2
    vm shell mlx5-dpu -- sudo ip netns exec "capacity-dpu-$function" python3 /var/tmp/mlx5-capacity-traffic.py test 198.18.16.2
done
# Both paths use the same IP addresses. Removing VF15's path must leave VF0 up.
vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 16 nomaster
if vm shell mlx5-host -- sudo ip netns exec capacity-host-16 ping -c 2 -W 2 198.18.16.1; then
    echo 'VF15 traffic escaped its DPU forwarding path.' >&2
    exit 1
fi
vm shell mlx5-host -- sudo ip netns exec capacity-host-1 ping -c 3 -W 3 198.18.16.1
vm shell mlx5-dpu -- sudo /usr/local/libexec/mlx5-standalone native-link 16 master br-mlx5-16
vm shell mlx5-host -- sudo ip netns exec capacity-host-16 ping -c 3 -W 3 198.18.16.1

vm shell mlx5-dpu -- sudo bash /var/tmp/mft-actions.sh set-nv 2
vm stop mlx5-host
vm start mlx5-host
deadline=$((SECONDS+180))
until vm shell mlx5-host -- sudo bash /var/tmp/mft-actions.sh nv 2; do
    [[ $SECONDS -lt $deadline ]] || exit 1
    sleep 2
done
vm shell mlx5-host -- sudo bash /var/tmp/firmware-guest.sh capacity 2
vm shell mlx5-dpu -- sudo bash /var/tmp/mlx5-capacity cleanup
printf 'MLX5_SIXTEEN_VF_CAPACITY_FORWARDING_PASSED\n'
