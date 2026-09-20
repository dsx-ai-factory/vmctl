#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ "$*" == "--side dpu --wire host0 --pf $PF --vf 3" ]]
if ! mkdir "$VF_STARTUP_TEST_DIR/critical"; then
  echo 'Concurrent VF initialization raced on the shared wire' >&2
  exit 1
fi
trap 'rmdir "$VF_STARTUP_TEST_DIR/critical"' EXIT
for attempt in {1..200}; do
  if [[ -f $VF_STARTUP_TEST_DIR/release ]]; then
    printf '%s\n' "$PF" >> "$VF_STARTUP_TEST_DIR/completed"
    exit 0
  fi
  sleep 0.01
done
echo 'Test did not release the first hardware initialization' >&2
exit 1
