#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run after provisioning has configured host VF networking, before any upgrade.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
for number in 1 2; do
    host="rshim-dpf-host-$number"
    vm cp "$fixture/serial-boot-id.py" "$host:/tmp/rshim-serial-boot-id.py"
    vm shell "$host" -- sudo python3 /tmp/rshim-serial-boot-id.py --wait-cloud-init
done
