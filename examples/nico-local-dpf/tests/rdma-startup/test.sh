#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d /tmp/nico-switchdev-startup.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
export FIXTURE=$fixture
mkdir -p "$fixture/bin" "$fixture/sys" "$fixture/drivers/mlx5_core"
for port in 0 1; do
  pci=$fixture/sys/0000:03:00.$port
  mkdir -p "$pci/net/p$port"
  printf 'p0\n' > "$pci/net/p$port/phys_port_name"
  ln -s "$fixture/drivers/mlx5_core" "$pci/driver"
done
# Substitute only the sysfs mount in the actual script; all startup commands
# execute against command doubles below, with a real two-PF filesystem fixture.
sed "s@/sys/bus/pci/devices@$fixture/sys@g" \
  "$example/dpu/nico-local-native-network" > "$fixture/startup"
cat > "$fixture/bin/modprobe" <<'SH'
#!/bin/sh
set -eu
test "$*" = '--ignore-install mlx5_ib'
printf 'modprobe\n' >> "$FIXTURE/calls"
test "${FAIL_MODPROBE:-0}" = 0
touch "$FIXTURE/rdma-loaded"
SH
cat > "$fixture/bin/devlink" <<'SH'
#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$FIXTURE/calls"
test -f "$FIXTURE/rdma-loaded" || {
  echo 'switchdev entered without the RDMA driver' >&2
  exit 1
}
SH
cat > "$fixture/bin/ip" <<'SH'
#!/bin/sh
set -eu
printf 'ip %s\n' "$*" >> "$FIXTURE/calls"
SH
chmod +x "$fixture/bin/"*
export PATH="$fixture/bin:$PATH"
sh "$fixture/startup"
test "$(grep -c '^dev eswitch set .* mode switchdev$' "$fixture/calls")" = 2
test "$(head -1 "$fixture/calls")" = modprobe
rm "$fixture/calls" "$fixture/rdma-loaded"
if FAIL_MODPROBE=1 sh "$fixture/startup"; then
  echo 'startup accepted a failed RDMA driver load' >&2
  exit 1
fi
test "$(cat "$fixture/calls")" = modprobe
rm "$fixture/calls"
mv "$fixture/sys" "$fixture/no-native-device"
sh "$fixture/startup"
test ! -e "$fixture/calls"
echo NATIVE_SWITCHDEV_RDMA_ORDER_PASSED
