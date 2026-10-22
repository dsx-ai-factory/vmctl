#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run on the native ARM64 test host, as with the existing DPF runner builder.
set -euo pipefail
release=${1:?usage: build-upgrade-runner.sh previous-release-directory}
[[ $(uname -m) == aarch64 ]] || { echo 'The upgrade runner requires native ARM64.' >&2; exit 1; }
command -v go >/dev/null
mkdir -p "$release"
release=$(cd "$release" && pwd)
if [[ ! -f $release/v25.10.1.tar.gz ]]; then
    curl -fL --retry 3 https://github.com/NVIDIA/doca-platform/archive/refs/tags/v25.10.1.tar.gz \
        -o "$release/v25.10.1.tar.gz"
fi
(cd "$release" && printf '%s  %s\n' \
    1e1dd5b889733bc81a965b6a75a12c846de6ef16ee13a71dbd0fd5f3408ccf02 v25.10.1.tar.gz | sha256sum -c -)
[[ ! -e $release/runner ]] || { echo "Runner output already exists: $release/runner" >&2; exit 1; }
umask 077
work=$(mktemp -d "$release/runner.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/source"
tar -xzf "$release/v25.10.1.tar.gz" -C "$work/source" --strip-components=1
(
    cd "$work/source"
    CGO_ENABLED=0 GOMAXPROCS=4 go test -p 4 -c -o ../e2e.test ./test/e2e
)
printf 'v25.10.1\n' >"$work/version"
cp "$release/v25.10.1.tar.gz" "$work/source.tar.gz"
(cd "$work" && sha256sum source.tar.gz e2e.test version >SHA256SUMS)
mv "$work" "$release/runner"
trap - EXIT
printf 'Previous-release runner: %s/runner\n' "$release"
