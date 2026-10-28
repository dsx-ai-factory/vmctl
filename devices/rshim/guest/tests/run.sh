#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
"${CC:-cc}" -std=c11 -Wall -Wextra -Werror -g \
  -fsanitize=address,undefined -I"$here/src" \
  "$here/src/rshim_dma.c" "$here/tests/transport-test.c" -o "$work/transport-test"
"$work/transport-test"
if [[ $(uname -s) == Linux ]]; then
  "${CC:-cc}" -std=c11 -Wall -Wextra -Werror -g \
    -fsanitize=address,undefined -I"$here/src" \
    "$here/src/rshim_dma.c" "$here/tests/vfio-test.c" -o "$work/vfio-test"
  "$work/vfio-test"
fi
if [[ -n ${RSHIM_SOURCE_ARCHIVE:-} ]]; then
  python3 "$here/tests/test-upstream.py"
fi
