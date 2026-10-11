#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Exercise upstream admission against the configured management cluster.
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
runner=${1:?Usage: run-core-smoke.sh RUNNER_DIRECTORY}
"$example/scripts/check-host.sh"
source "$example/versions.env"
[[ $(cat "$runner/version") == "$DPF_VERSION" ]]
(cd "$runner" && sha256sum -c SHA256SUMS)
vm cp "$runner/e2e.test" dpf-management:/tmp/dpf-e2e.test
vm shell dpf-management -- sudo bash -ceu '
  source /usr/share/dpf/versions.env
  export HELM_REGISTRY=oci://nvcr.io/nvidia/doca TAG="$DPF_VERSION"
  export NETUTILS_IMAGE=192.168.50.250:32000/0494871591892252/devtech-core/dpf-e2e-netutils:v26.4.0
  export ARTIFACTS_DIR=/var/lib/dpf/reports
  install -d -m 0700 /var/lib/dpf/reports
  cd "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}/test/e2e"
  chmod 755 /tmp/dpf-e2e.test
  /tmp/dpf-e2e.test -test.v -test.timeout=20m \
    -e2e.testKubeconfig=/etc/kubernetes/admin.conf -e2e.config=config-quick.yaml \
    -e2e.skip-cleanup.suite \
    -ginkgo.label-filter="DPFSystem && !RequiresNodes && !Provisioning && !SDN && !SNAP && !DPFVPCOVN" \
    -ginkgo.focus="create an invalid DPUServiceIPAM|NodeSRIOVDevicePluginController " \
    -ginkgo.json-report=/var/lib/dpf/reports/core-smoke.json -ginkgo.no-color
'
