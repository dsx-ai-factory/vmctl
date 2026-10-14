#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
"$example/scripts/check-host.sh"
for role in dpu host; do
  case "$role" in dpu) product='DPU BMC' ;; host) product='Host BMC' ;; esac
  for index in 1 2; do
    vm shell "dpf-$role-bmc-$index" -- sudo bash -ceu '
      test "$(cat /sys/class/dmi/id/product_name)" = "$1"
      test "$(cat /sys/class/dmi/id/product_serial)" = "$2"
      systemctl is-active --quiet vm-bmc-mock.service
      curl --fail --silent --show-error --insecure https://127.0.0.1/redfish/v1/ >/dev/null
    ' bash "$product" "$index"
  done
done
vm shell dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf \
  wait --for=condition=Ready node/management node/worker1 node/worker2 --timeout=5m
vm shell dpf-dpu-cp -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get --raw=/readyz
printf '\nBMC and Kubernetes bootstrap checks passed.\n'
