#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Ubuntu 22.04 predates the distro passt package. Build the pinned Ubuntu
# source release on the host so its libc and CPU architecture match.
curl --fail --location --retry 3 --connect-timeout 15 --max-time 60 --output source.tar.xz \
  https://archive.ubuntu.com/ubuntu/pool/universe/p/passt/passt_0.0~git20260120.386b5f5.orig.tar.xz
expected=cc0a86b0ac28e1e5b2a4243bcf7fa84b14dd91c7dc883a78896060111e12d105
actual=$(sha256sum source.tar.xz)
actual=${actual%% *}
if [[ "$actual" != "$expected" ]]; then
  printf 'passt source checksum did not match\n  expected SHA-256: %s\n  actual SHA-256: %s\n' "$expected" "$actual" >&2
  exit 1
fi
mkdir source
tar -xJf source.tar.xz --strip-components=1 -C source
make -C source VERSION=2026_01_20.386b5f5 passt
install -m 0755 source/passt passt
