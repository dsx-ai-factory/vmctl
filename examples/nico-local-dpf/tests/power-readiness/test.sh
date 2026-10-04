#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export FIXTURE=$fixture
mkdir -p "$fixture/bin" "$fixture/etc" "$fixture/run"
cat > "$fixture/bin/vm" <<'VM'
#!/bin/bash
set -eu
shift
machine=$1
shift 2
case "$1" in
 cat) if [[ -f $FIXTURE/reboot ]]; then echo after; else echo before; fi;;
 curl) touch "$FIXTURE/reboot";;
 test) test -f "$FIXTURE$3";;
 sudo)
  shift
  [[ $1 == sh && $2 == -ec ]]
  script=${3//\/etc\//$FIXTURE/etc/}
  script=${script//\/run\//$FIXTURE/run/}
  sh -ec "$script";;
 *) echo "unexpected mock command: $1" >&2; exit 2;;
esac
VM
cat > "$fixture/bin/ovs-vsctl" <<'OVS'
#!/bin/bash
case "${*: -1}" in
 ofport) echo "${TEST_OFPORT:-1}";;
 error) echo '[]';;
 *) exit 2;;
esac
OVS
printf '#!/bin/sh\nexit 0\n' > "$fixture/bin/systemctl"
printf '#!/bin/sh\nexit 0\n' > "$fixture/bin/sleep"
chmod +x "$fixture/bin/"*
export PATH="$fixture/bin:$PATH" VM_BIN="$fixture/bin/vm" NICO_LOCAL_HOST_COUNT=3
check() {
 local expected=$1 label=$2 status=0
 rm -f "$fixture/reboot"
 sh "$example_dir/verify-power-control.sh" 1 dpu >"$fixture/result" 2>&1 || status=$?
 if [[ $expected == pass && $status != 0 || $expected == fail && $status == 0 ]]; then
  cat "$fixture/result" >&2
  echo "unexpected power readiness result: $label ($status)" >&2
  exit 1
 fi
}
touch "$fixture/etc/nico-local-doca-on" "$fixture/run/nico-native-ovs-configured"
check pass native
export TEST_OFPORT=-1
check fail native-failed-port
unset TEST_OFPORT
rm "$fixture/etc/nico-local-doca-on" "$fixture/run/nico-native-ovs-configured"
touch "$fixture/run/nico-local-host-link-ready"
check pass software
rm "$fixture/run/nico-local-host-link-ready"
check fail software-not-ready
echo 'Native and software power recovery readiness checks passed.'
