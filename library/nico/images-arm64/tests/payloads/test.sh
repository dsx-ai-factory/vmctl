#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"
# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

library_test_task 'run shared ARM64 NICo payload checks' \
  env NICO_LIBRARY_IMAGE=library/nico-images-arm64:latest \
      NICO_LIBRARY_ARCH=aarch64 \
      NICO_LIBRARY_HOST_ARCH=aarch64 \
      "$test_dir/../../../images/tests/payloads/test.sh"
