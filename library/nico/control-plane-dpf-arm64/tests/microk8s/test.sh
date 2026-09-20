#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"
# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

library_test_task 'run shared ARM64 NICo DPF control-plane checks' \
  env NICO_LIBRARY_IMAGE=library/nico-dpf-arm64:latest \
      NICO_LIBRARY_ARCH=aarch64 \
      NICO_LIBRARY_PROVISIONING_MODE=dpf \
      "$test_dir/../../../control-plane/tests/microk8s/test.sh"
