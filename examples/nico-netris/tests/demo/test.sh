#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
export PYTHONDONTWRITEBYTECODE=1
python3 -m unittest discover -s "$example/tests/demo" -v
python3 -m unittest discover -s "$example/tests/arm-switch" -v
python3 -m unittest discover -s "$example/netris-controller" -v
python3 -m unittest discover -s "$example/tests/netris-offline" -v
python3 "$example/nico-controller/test-inputs.py"
python3 "$example/veos-disk/test-package.py"
python3 "$example/tests/sonic-emulation/test-package.py"
python3 "$example/tests/netris-bootstrap/test-ordering.py"
python3 "$example/../../library/nico/lab/tests/api-attachments/test.py"
python3 "$example/../../library/dpu/tests/mst-ordering/test.py"

python3 "$example/../nico-local/tests/controller-startup/test.py"
python3 "$example/../nico-local/tests/cp-uplink/test-oob.py"
