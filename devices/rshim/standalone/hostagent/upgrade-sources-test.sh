#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Exercise staging with the real pinned source archives; no VM is required.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
old=${1:?usage: upgrade-sources-test.sh old-archive current-archive}
current=${2:?current-archive is required}
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
bash "$fixture/stage-upgrade-sources.sh" "$old" "$current" "$work"
for version in 25.10.1 26.4.0; do
    for file in deploy/charts/dpf-operator/Chart.yaml test/e2e/config-provisioning-upgrade.yaml test/objects/upgrade/dpudeployment.yaml; do
        path="$work/doca-platform-$version/$file"
        [[ -f $path ]] || { echo "Missing required upgrade source: $path" >&2; exit 1; }
    done
done
for file in kube-state-metrics.yaml loki.yaml opentelemetry-collector.yaml; do
    [[ -f $work/doca-platform-26.4.0/deploy/helmfiles/values/$file ]]
done
printf 'Both pinned release trees and current monitoring inputs are available.\n'
