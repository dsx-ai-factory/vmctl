#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
. /etc/vm/environment

bmc_ip=${RMS_LOCAL_BMC_ADDRESS%/*}
nvos_ip=${RMS_LOCAL_NVOS_ADDRESS%/*}

retry() {
  local description=$1
  shift
  local attempt
  for attempt in $(seq 1 120); do
    if "$@" >/dev/null 2>&1; then
      echo "$description ready"
      return 0
    fi
    sleep 2
  done
  echo "$description did not become ready" >&2
  return 1
}

/usr/local/libexec/rms-local-verify-inventory
retry "StratumSim API" curl -fsS --max-time 5 http://127.0.0.1:8080/api/v1/health
curl -fsS -X POST http://127.0.0.1:8080/api/v1/simulators/start-all >/tmp/rms-local-start-all.json
retry "switch BMC Redfish" curl -kfsS --max-time 5 -u root:0penBmc "https://$bmc_ip/redfish/v1/"
retry "switch NVUE" curl -kfsS --max-time 5 -u nvosadmin:nvos-password "https://$nvos_ip/nvue_v1/system/image"
retry "switch SSH" timeout 3 bash -c "</dev/tcp/$nvos_ip/22"
retry "switch NMX-C" timeout 3 bash -c "</dev/tcp/$nvos_ip/9370"
retry "switch gNMI" timeout 3 bash -c "</dev/tcp/$nvos_ip/9339"
install -d -m 0755 /run/rms-local
touch /run/rms-local/ready
