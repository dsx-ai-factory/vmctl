#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
source "$example/versions.env"
[[ $# == 2 ]] || { echo 'Usage: build-images.sh RUNNER_DIRECTORY OUTPUT_DIRECTORY' >&2; exit 2; }
[[ $(uname -m) == aarch64 ]] || { echo 'Build the test images on a native ARM64 host.' >&2; exit 1; }
runner=$(cd -- "$1" && pwd)
[[ $(cat "$runner/version") == "$DPF_VERSION" ]] || { echo 'Runner version does not match versions.env.' >&2; exit 1; }
[[ ! -e $2 ]] || { printf 'Output already exists: %s\n' "$2" >&2; exit 1; }
mkdir -p -- "$2/dummy"
output=$(cd -- "$2" && pwd)
namespace=${DPF_IMAGE_NAMESPACE:-nvcr.io/0494871591892252/devtech-core}
dummy="$namespace/dpf-e2e-dummydpuservice:$DPF_VERSION"
netutils="$namespace/dpf-e2e-netutils:$DPF_VERSION"
cd "$runner/source"
CGO_ENABLED=0 GOMAXPROCS=4 go build -p 4 -o "$output/dummy/dummydpuservice" ./cmd/dummydpuservice
cat >"$output/dummy/Dockerfile" <<'DOCKER'
FROM scratch
COPY dummydpuservice /dummydpuservice
ENTRYPOINT ["/dummydpuservice"]
DOCKER
docker build --platform linux/arm64 -t "$dummy" "$output/dummy"
docker build --platform linux/arm64 -t "$netutils" -f Dockerfile.netutils .
docker save -o "$output/images.tar" "$dummy" "$netutils"
printf '%s\n%s\n' "$dummy" "$netutils" >"$output/references"
(cd "$output" && sha256sum images.tar >SHA256SUMS)
printf 'Native DPF test images: %s\n' "$output"
