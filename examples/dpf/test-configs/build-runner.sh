#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
source "$example/versions.env"
[[ $# == 1 ]] || { echo 'Usage: build-runner.sh OUTPUT_DIRECTORY' >&2; exit 2; }
[[ $(uname -m) == aarch64 ]] || { echo 'Build the DPF test runner on a native ARM64 host.' >&2; exit 1; }
command -v go >/dev/null || { echo 'The DPF test runner requires Go in PATH.' >&2; exit 1; }
output=$1
[[ ! -e $output ]] || { printf 'Output already exists: %s\n' "$output" >&2; exit 1; }
mkdir -p -- "$(dirname -- "$output")"
work=$(mktemp -d "${output}.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
curl -fL --retry 3 "https://github.com/NVIDIA/doca-platform/archive/refs/tags/$DPF_VERSION.tar.gz" -o "$work/source.tar.gz"
mkdir "$work/source"
tar -xzf "$work/source.tar.gz" -C "$work/source" --strip-components=1
(
  cd "$work/source"
  CGO_ENABLED=0 GOMAXPROCS=4 go test -p 4 -c -o ../e2e.test ./test/e2e
)
printf '%s\n' "$DPF_VERSION" >"$work/version"
(cd "$work" && sha256sum source.tar.gz e2e.test >SHA256SUMS)
mv -- "$work" "$output"
trap - EXIT
printf 'DPF source and native test runner: %s\n' "$output"
