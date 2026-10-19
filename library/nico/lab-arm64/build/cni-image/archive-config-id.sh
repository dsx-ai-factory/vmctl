#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 && -f $1 ]] || { echo 'usage: archive-config-id.sh DOCKER_ARCHIVE_GZIP' >&2; exit 2; }
# Docker's containerd-backed store can report a manifest ID where Podman
# reports a config ID. Derive the latter from bytes, not engine display fields.
config=$(tar -xzOf "$1" manifest.json | jq -er 'if length == 1 then .[0].Config else error("expected one image") end')
if [[ $config =~ ^blobs/sha256/([0-9a-f]{64})$ || $config =~ ^([0-9a-f]{64})\.json$ ]]; then
  expected=${BASH_REMATCH[1]}
else
  echo 'invalid image config path in archive manifest' >&2
  exit 1
fi
actual=$(tar -xzOf "$1" "$config" | sha256sum)
[[ ${actual%% *} == "$expected" ]] || { echo 'image config digest mismatch' >&2; exit 1; }
printf 'sha256:%s\n' "$expected"
