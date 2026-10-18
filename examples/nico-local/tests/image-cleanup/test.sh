#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
quiesce=${NICO_LOCAL_QUIESCE_TEST_COMMAND:-$repo_root/library/nico/lab/build/quiesce-deployment.sh}
finalize=${NICO_LOCAL_FINALIZE_TEST_COMMAND:-$repo_root/library/nico/lab/build/finalize.sh}

# The BFB publisher still uses the PXE builder for build-time disk conversion.
# Its cleanup belongs to the finalizer, after both artifact consumers finish.
if grep -Eq '^docker (system|image) prune' "$repo_root/library/nico/lab/build/build-pxe-artifacts.sh"; then
  echo 'PXE artifact build prunes the builder before BFB publication' >&2
  exit 1
fi
publish_line=$(grep -n 'nico-local-publish-dpu-image "${publish_arguments\[@\]}"' "$finalize" | tail -n 1 | cut -d: -f1)
prune_line=$(grep -n '^docker system prune' "$finalize" | cut -d: -f1)
test "$publish_line" -lt "$prune_line"

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/bin" "$work/pods"
export FAKE_WORK=$work
export FAKE_UID=11111111-1111-4111-8111-111111111111
export NICO_LOCAL_KUBECTL_BIN=$work/bin/kubectl
export NICO_LOCAL_KUBECONFIG=$work/kubeconfig
export NICO_LOCAL_KUBELET_POD_ROOT=$work/pods

cat >"$work/bin/kubectl" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
[[ $1 == --kubeconfig ]]
shift 2
case "$*" in
  'get deployment/nico-api -n nico-system -o json')
    printf '{"spec":{"replicas":1,"selector":{"matchLabels":{"app":"nico-api"}},"template":{"spec":{"terminationGracePeriodSeconds":240}}}}\n'
    ;;
  'get deployment/nico-api -n nico-system -o jsonpath={.spec.replicas}')
    printf '1'
    ;;
  'get pods -n nico-system -l app=nico-api,pod-template-hash -o json')
    if [[ -f "$FAKE_WORK/deleted" && ${FAKE_POD_REMAINS:-false} != true ]]; then
      printf '{"items":[]}\n'
    else
      printf '{"items":[{"metadata":{"uid":"%s"},"spec":{"terminationGracePeriodSeconds":360}}]}\n' "$FAKE_UID"
    fi
    ;;
  'scale deployment/nico-api -n nico-system --replicas=0')
    printf 'scale\n' >>"$FAKE_WORK/operations"
    ;;
  'scale deployment/nico-api -n nico-system --replicas=1')
    test -f "$FAKE_WORK/deleted"
    test ! -e "$FAKE_WORK/pods/$FAKE_UID"
    printf 'start\n' >>"$FAKE_WORK/operations"
    ;;
  'rollout status deployment/nico-api -n nico-system --timeout=15m')
    test "$(tail -n 1 "$FAKE_WORK/operations")" = start
    printf 'ready\n' >>"$FAKE_WORK/operations"
    ;;
  'delete pods -n nico-system -l app=nico-api,pod-template-hash --ignore-not-found --grace-period=1 --wait=true --timeout=420s')
    printf 'delete\n' >>"$FAKE_WORK/operations"
    if [[ ${FAKE_STOP_FAIL:-false} == true ]]; then
      echo 'simulated pod termination failure' >&2
      exit 9
    fi
    touch "$FAKE_WORK/deleted"
    ;;
  *) printf 'unexpected kubectl request: %s\n' "$*" >&2; exit 2 ;;
esac
SCRIPT
cat >"$work/bin/sleep" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
[[ $* == 1 && -f "$FAKE_WORK/deleted" ]]
printf 'storage-cleanup\n' >>"$FAKE_WORK/operations"
rm -rf -- "$FAKE_WORK/pods/$FAKE_UID"
SCRIPT
chmod +x "$work/bin/kubectl" "$work/bin/sleep"

reset_fixture() {
  rm -f "$work/deleted" "$work/operations"
  mkdir -p "$work/pods/$FAKE_UID/volumes/empty-dir"
  printf 'copied install image\n' >"$work/pods/$FAKE_UID/volumes/empty-dir/disk.qcow2"
}
reset_fixture
PATH="$work/bin:$PATH" bash "$quiesce" nico-system nico-api >"$work/success.log"
test ! -e "$work/pods/$FAKE_UID"
printf 'scale\ndelete\nstorage-cleanup\n' >"$work/expected"
cmp "$work/expected" "$work/operations"
grep -Fxq 'Stopped nico-system/nico-api and reclaimed its pod storage.' "$work/success.log"

reset_fixture
if PATH="$work/bin:$PATH" FAKE_STOP_FAIL=true \
    bash "$quiesce" nico-system nico-api >"$work/stop-failure.log" 2>&1; then
  echo 'Pod termination failure was ignored' >&2; exit 1
fi
test -d "$work/pods/$FAKE_UID"
grep -Fxq 'simulated pod termination failure' "$work/stop-failure.log"

reset_fixture
if PATH="$work/bin:$PATH" FAKE_POD_REMAINS=true \
    bash "$quiesce" nico-system nico-api >"$work/pod-remains.log" 2>&1; then
  echo 'A surviving pod was accepted' >&2; exit 1
fi
printf 'NICo deployment still has pods after shutdown\n  deployment: nico-system/nico-api\n' \
  >"$work/expected"
cmp "$work/expected" "$work/pod-remains.log"

reset_fixture
if PATH="$work/bin:$PATH" NICO_LOCAL_POD_STORAGE_WAIT_SECONDS=0 \
    bash "$quiesce" nico-system nico-api >"$work/storage-remains.log" 2>&1; then
  echo 'Image capture accepted leftover pod storage' >&2; exit 1
fi
printf 'NICo pod storage did not finish cleanup before image capture\n  deployment: nico-system/nico-api\n  remaining directory: %s/pods/%s\n' \
  "$work" "$FAKE_UID" >"$work/expected"
cmp "$work/expected" "$work/storage-remains.log"
test -d "$work/pods/$FAKE_UID"

# Exercise the actual finalizer restart, including the real quiesce helper.
# Pod replacement must not leave the old API process serving stale connections.
export QUIESCE_SCRIPT=$quiesce
sed -n '/^# NICo reads \[dpf\]/,/^# Do not capture/p' "$finalize" |
  sed 's@/snap/bin/microk8s kubectl@"$NICO_LOCAL_KUBECTL_BIN" --kubeconfig "$NICO_LOCAL_KUBECONFIG"@g;
       s@bash /tmp/nico-local-quiesce-deployment@bash "$QUIESCE_SCRIPT"@g' \
  >"$work/restart.sh"
test -s "$work/restart.sh"
reset_fixture
if PATH="$work/bin:$PATH" bash -euo pipefail "$work/restart.sh" >"$work/restart.log" 2>&1; then
  :
else
  cat "$work/restart.log" >&2
  exit 1
fi
printf 'scale\ndelete\nstorage-cleanup\nstart\nready\n' >"$work/expected"
cmp "$work/expected" "$work/operations"

reset_fixture
if PATH="$work/bin:$PATH" FAKE_STOP_FAIL=true \
    bash -euo pipefail "$work/restart.sh" >"$work/restart-failure.log" 2>&1; then
  echo 'Finalizer restarted the API after shutdown failed' >&2; exit 1
fi
printf 'scale\ndelete\n' >"$work/expected"
cmp "$work/expected" "$work/operations"
grep -Fxq 'simulated pod termination failure' "$work/restart-failure.log"

# Exercise the actual final cleanup commands against an isolated filesystem.
# The trim boundary refuses to run while either export archive still exists.
python3 - "$finalize" "$work" <<'PY'
import sys
from pathlib import Path
source, work = Path(sys.argv[1]), Path(sys.argv[2])
tail = source.read_text().split('# Booting this child during construction', 1)[1]
tail = '# Booting this child during construction' + tail
tail = tail.replace('/usr/local/libexec/vm-nico-prepare-certificate-refresh', 'true')
for directory in ['/tmp/', '/var/lib/dbus/', '/etc/']:
    tail = tail.replace(directory, str(work / 'root') + directory)
(work / 'cleanup-tail.sh').write_text('set -eu\n' + tail)
for name in ['tmp/nico-local-dpu-image.vmi', 'tmp/nico-local-host-image.vmi',
             'tmp/nico-local-quiesce-deployment', 'var/lib/dbus/machine-id', 'etc/machine-id']:
    path = work / 'root' / name
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text('temporary bytes\n')
PY
cat >"$work/bin/fstrim" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
test ! -e "$FAKE_WORK/root/tmp/nico-local-dpu-image.vmi"
test ! -e "$FAKE_WORK/root/tmp/nico-local-host-image.vmi"
test ! -e "$FAKE_WORK/root/var/lib/dbus/machine-id"
test ! -s "$FAKE_WORK/root/etc/machine-id"
printf 'trim\n' >>"$FAKE_WORK/cleanup-operations"
SCRIPT
printf '#!/bin/sh\nexit 0\n' >"$work/bin/cloud-init"
printf '#!/bin/sh\nexit 0\n' >"$work/bin/sync"
chmod +x "$work/bin/fstrim" "$work/bin/cloud-init" "$work/bin/sync"
PATH="$work/bin:$PATH" bash "$work/cleanup-tail.sh"
grep -Fxq trim "$work/cleanup-operations"
printf 'Image cleanup waits for pod storage and trims after removing temporary archives.\n'
