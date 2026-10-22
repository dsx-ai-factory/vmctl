#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Caller owns stack cleanup. Run against a fresh two-node topology.
set -euo pipefail
runner=${1:?usage: run-core.sh upstream-runner-directory [all|core|services] [reboot-artifacts-directory]}
group=${2:-all}
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
case "$group" in all|core|services) ;; *) echo 'Group must be all, core or services.' >&2; exit 2 ;; esac
[[ $(cat "$runner/version") == v26.4.0 ]]
(cd "$runner" && sha256sum -c SHA256SUMS)
vm cp "$runner/e2e.test" rshim-dpf-management:/tmp/dpf-e2e.test
umask 077
reboot_artifacts=${3:-$(mktemp -d /tmp/rshim-external-reboots.XXXXXX)}
mkdir -p "$reboot_artifacts"
printf 'External reboot evidence: %s\n' "$reboot_artifacts"
python3 -u "$fixture/external-reboot.py" "$reboot_artifacts" >"$reboot_artifacts/watcher.log" 2>&1 &
watcher_pid=$!
runner_pid=
cleanup() {
    for pid in "$watcher_pid" "$runner_pid"; do
        [[ -n $pid ]] || continue
        if kill -0 "$pid" 2>/dev/null; then kill -TERM "$pid"; fi
        if wait "$pid"; then :; else
            status=$?
            case "$status" in 143|127) ;; *) printf 'Test helper %s exited with status %s.\n' "$pid" "$status" >&2 ;; esac
        fi
    done
}
trap cleanup EXIT
vm shell rshim-dpf-management -- sudo bash -se -- "$group" <<'GUEST' &
set -euo pipefail
umask 077
source /usr/share/dpf/versions.env
group=$1
export HELM_REGISTRY=oci://192.168.50.10:5000/rshim-tests TAG="$DPF_VERSION"
export NETUTILS_IMAGE=192.168.50.10:5000/rshim-tests/dpf-e2e-netutils:v26.4.0
export ARTIFACTS_DIR="/var/lib/dpf/reports/rshim-$group"
core_focus='verify node SRIOV device plugin management|verify Kubernetes API related variables are propagated correctly'
services_focus='should validate DPUDeployment becomes ready|should validate DPUDeployment disruptive upgrade of standard DPUServices with bad configuration|should validate DPUDeployment disruptive upgrade of DPUServiceChain with bad configuration'
case "$group" in
    core)
        labels='DPFSystem && RequiresNodes && !SDN && !SNAP && !DPFVPCOVN'
        focus=$core_focus
        ;;
    services)
        # These leaves do not carry RequiresNodes, but their ordered BeforeAll
        # provisions both boards. Include the readiness predecessor explicitly.
        labels='DPFSystem && !SDN && !SNAP && !DPFVPCOVN'
        focus=$services_focus
        ;;
    all)
        labels='DPFSystem && !SDN && !SNAP && !DPFVPCOVN'
        focus="$core_focus|$services_focus"
        ;;
esac
install -d -m 0700 "$ARTIFACTS_DIR"
chmod 0755 /tmp/dpf-e2e.test
cd "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}/test/e2e"
# The combined run installs the stock BFB twice. Set the suite budget below
# Go's process timeout; upstream per-assertion deadlines remain unchanged.
/tmp/dpf-e2e.test -test.v -test.timeout=120m \
    -ginkgo.timeout=110m \
    -e2e.testKubeconfig=/etc/kubernetes/admin.conf \
    -e2e.config=/var/lib/dpf/rshim-profile/config.yaml \
    -e2e.cleanup.stale -e2e.skip-cleanup.suite-after \
    -ginkgo.label-filter="$labels" -ginkgo.focus="$focus" \
    -ginkgo.json-report="$ARTIFACTS_DIR/report.json" -ginkgo.no-color
python3 - "$ARTIFACTS_DIR/report.json" "$focus" <<'PY'
import json, pathlib, sys
reports = json.loads(pathlib.Path(sys.argv[1]).read_text())
expected = set(sys.argv[2].split('|'))
actual = {}
for report in reports:
    assert report['SuiteSucceeded'], report.get('SpecialSuiteFailureReasons')
    for spec in report['SpecReports']:
        name = spec['LeafNodeText']
        if name in expected:
            assert name not in actual, f'duplicate test report: {name}'
            actual[name] = spec['State']
assert set(actual) == expected, (expected, actual)
assert all(state == 'passed' for state in actual.values()), actual
print(f'Confirmed {len(actual)} requested upstream cases passed without skips.')
PY
GUEST
runner_pid=$!
if wait -n -p completed "$watcher_pid" "$runner_pid"; then status=0; else status=$?; fi
if [[ ${completed:-} == "$watcher_pid" ]]; then
    watcher_pid=
    cat "$reboot_artifacts/watcher.log" >&2
    echo 'External reboot handler ended before the upstream test runner.' >&2
    exit 1
fi
runner_pid=
exit "$status"
