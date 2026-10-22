#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Caller owns stack cleanup. Requires bootstrap/configure with the old baseline.
set -euo pipefail
old_runner=${1:?usage: run-upgrade.sh old-runner current-runner artifacts-directory}
new_runner=${2:?current-runner-directory is required}
artifacts=${3:?artifacts-directory is required}
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
[[ $(cat "$old_runner/version") == v25.10.1 ]]
[[ $(cat "$new_runner/version") == v26.4.0 ]]
(cd "$old_runner" && sha256sum -c SHA256SUMS)
(cd "$new_runner" && sha256sum -c SHA256SUMS)
umask 077
mkdir -p "$artifacts"
vm cp "$old_runner/e2e.test" rshim-dpf-management:/tmp/dpf-e2e-old.test
vm cp "$new_runner/e2e.test" rshim-dpf-management:/tmp/dpf-e2e.test
vm cp "$fixture/assert-report.py" rshim-dpf-management:/tmp/rshim-assert-report.py
watcher_pid=
runner_pid=
cleanup() {
    for pid in "$watcher_pid" "$runner_pid"; do
        [[ -n $pid ]] || continue
        if kill -0 "$pid" 2>/dev/null; then kill -TERM "$pid"; fi
        if wait "$pid"; then :; else
            status=$?
            case "$status" in 143|127) ;; *) printf 'Upgrade helper %s exited with status %s.\n' "$pid" "$status" >&2 ;; esac
        fi
    done
}
trap cleanup EXIT
python3 -u "$fixture/external-reboot.py" "$artifacts/external-reboots" --legacy-serial \
    >"$artifacts/reboots.log" 2>&1 &
watcher_pid=$!
vm shell rshim-dpf-management -- sudo bash -se >"$artifacts/baseline-run.log" 2>&1 <<'GUEST' &
set -euo pipefail
umask 077
export HELM_REGISTRY=oci://192.168.50.10:5000/rshim-tests TAG=v25.10.1 E2E_SKIP_CLEANUP=true
export ARTIFACTS_DIR=/var/lib/dpf/reports/rshim-upgrade-before
install -d -m 0700 "$ARTIFACTS_DIR"
focus='create DPFOperatorConfig|create DPUDeployments dependencies|create DPUDeployment objects|get DPUCluster client|wait for DPUs to be provisioned|capture DPU and DPUService generations before upgrade'
chmod 0755 /tmp/dpf-e2e-old.test
cd /usr/share/dpf/source/doca-platform-25.10.1/test/e2e
/tmp/dpf-e2e-old.test -test.v -test.timeout=120m \
    -e2e.testKubeconfig=/etc/kubernetes/admin.conf \
    -e2e.config=/var/lib/dpf/rshim-profile/config-v25.10.1.yaml \
    -ginkgo.label-filter='DPFUpgrade && !SDN && !SNAP && !DPFVPCOVN' -ginkgo.focus="$focus" \
    -ginkgo.json-report="$ARTIFACTS_DIR/report.json" -ginkgo.no-color
python3 /tmp/rshim-assert-report.py "$ARTIFACTS_DIR/report.json" "$focus"
GUEST
runner_pid=$!
if wait -n -p completed "$watcher_pid" "$runner_pid"; then status=0; else status=$?; fi
if [[ ${completed:-} == "$watcher_pid" ]]; then
    watcher_pid=
    cat "$artifacts/reboots.log" >&2
    echo 'External reboot handler ended before baseline provisioning.' >&2
    exit 1
fi
runner_pid=
[[ $status == 0 ]] || exit "$status"
cleanup
watcher_pid=
# Only now has v25.10 configured the VF network that its bootstrap service
# requires. Cloud-init success on both installed guests is mandatory before
# taking the healthy baseline snapshot or changing the operator version.
bash "$fixture/validate-installed.sh" >"$artifacts/cloud-init-verified.log" 2>&1
vm shell rshim-dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf \
    -n dpf-operator-system get pods -l provisioning.dpu.nvidia.com/component=hostagent -o json >"$artifacts/dms-before.json"
# Reject empty or unhealthy baselines before making any upgrade change.
python3 - "$fixture" "$artifacts/dms-before.json" <<'PY'
import importlib.util, json, pathlib, sys
spec = importlib.util.spec_from_file_location('verify', pathlib.Path(sys.argv[1]) / 'verify-dms-upgrade.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
module.snapshot(json.loads(pathlib.Path(sys.argv[2]).read_text()), 'v25.10.1')
PY
vm shell rshim-dpf-management -- sudo bash -se >"$artifacts/upgrade-run.log" 2>&1 <<'GUEST'
set -euo pipefail
umask 077
source /usr/share/dpf/versions.env
export KUBECONFIG=/etc/kubernetes/admin.conf
cd "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}"
helm upgrade dpf-operator ./deploy/charts/dpf-operator -n dpf-operator-system \
    --reset-then-reuse-values --set controllerManager.image.tag="$DPF_VERSION" --wait --timeout 10m
python3 /tmp/rshim-configure.py "$PWD" v26.4.0
kubectl apply -f /var/lib/dpf/rshim-profile/prerequisites.yaml
bash /tmp/rshim-install-controller-trust.sh
export HELM_REGISTRY=oci://192.168.50.10:5000/rshim-tests TAG="$DPF_VERSION"
export NETUTILS_IMAGE=192.168.50.10:5000/rshim-tests/dpf-e2e-netutils:v26.4.0
export ARTIFACTS_DIR=/var/lib/dpf/reports/rshim-upgrade-after
install -d -m 0700 "$ARTIFACTS_DIR"
focus='validate rollout is done and pre-upgrade validation successful|get DPUCluster client|validate DPUCluster|validate the DPF version is upgraded|validate that DMS Pods are upgraded'
chmod 0755 /tmp/dpf-e2e.test
cd test/e2e
/tmp/dpf-e2e.test -test.v -test.timeout=120m \
    -e2e.testKubeconfig=/etc/kubernetes/admin.conf \
    -e2e.config=/var/lib/dpf/rshim-profile/config.yaml \
    -e2e.skip-cleanup.suite-after \
    -ginkgo.label-filter=DPFUpgradeValidation -ginkgo.focus="$focus" \
    -ginkgo.json-report="$ARTIFACTS_DIR/report.json" -ginkgo.no-color
python3 /tmp/rshim-assert-report.py "$ARTIFACTS_DIR/report.json" "$focus"
kubectl -n dpf-operator-system wait pod -l provisioning.dpu.nvidia.com/component=hostagent --for=condition=Ready --timeout=180s
GUEST
vm shell rshim-dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf \
    -n dpf-operator-system get pods -l provisioning.dpu.nvidia.com/component=hostagent -o json >"$artifacts/dms-after.json"
python3 "$fixture/verify-dms-upgrade.py" "$artifacts/dms-before.json" "$artifacts/dms-after.json" >"$artifacts/verified-images.json"
cat "$artifacts/verified-images.json"
