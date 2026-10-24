#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly SOURCE_DIR="$REPOSITORY_DIR/internal/clients/qemu/native"

usage() {
  printf 'Usage: %s BASE OUTPUT_DIRECTORY\n' "${0##*/}" >&2
  printf 'BASE must be debian-13, ubuntu-22.04, ubuntu-24.04, ubuntu-26.04, or rocky-10.2.\n' >&2
}
if [[ $# != 2 || -z "$1" || -z "$2" ]]; then usage; exit 2; fi

base=$1
case "$base" in
  debian-13) docker_base=debian:13 ;;
  ubuntu-22.04|ubuntu-24.04|ubuntu-26.04) docker_base="ubuntu:${base#ubuntu-}" ;;
  rocky-10.2) docker_base=rockylinux/rockylinux:10.2 ;;
  *) usage; exit 2 ;;
esac
command -v docker >/dev/null || { printf 'docker is required to build native QEMU in a container.\n' >&2; exit 1; }
command -v go >/dev/null || { printf 'go is required to calculate the native QEMU BuildID.\n' >&2; exit 1; }
command -v python3 >/dev/null || { printf 'python3 is required to calculate the native QEMU BuildID.\n' >&2; exit 1; }
readonly BUILD_ID="$(python3 - "$REPOSITORY_DIR" <<'PY'
import hashlib
import pathlib
import subprocess
import sys
root = pathlib.Path(sys.argv[1])
arch = subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()
parts = [arch.encode()]
for name in ("prepare.sh", "build.sh", "vmctl-pci.c"):
    parts.append((root / "internal/clients/qemu/native" / name).read_bytes())
print(hashlib.sha256(b"\0".join(parts)).hexdigest())
PY
)"

mkdir -p -- "$(dirname -- "$2")"
output_parent=$(cd -- "$(dirname -- "$2")" && pwd)
output_directory="$output_parent/$(basename -- "$2")"
if [[ -e "$output_directory" || -L "$output_directory" ]]; then
  printf 'Output directory already exists.\n  output directory: %s\n' "$output_directory" >&2
  exit 1
fi
image="vm-native-qemu-build:${base//./-}-$$"
container=
cleanup() {
  local status=$?
  trap - EXIT
  if [[ -n "$container" ]]; then docker rm "$container" >/dev/null || status=1; fi
  if docker image inspect "$image" >/dev/null 2>&1; then
    docker image rm "$image" >/dev/null || status=1
  fi
  exit "$status"
}
trap cleanup EXIT

docker build --build-arg "BASE_IMAGE=$docker_base" --build-arg "BUILD_ID=$BUILD_ID" \
  --file "$SOURCE_DIR/Containerfile" --tag "$image" "$SOURCE_DIR"
container=$(docker create "$image")
install -d -m 0755 "$output_directory"
docker cp "$container:/out/usr/local/lib/vm/qemu/$BUILD_ID" "$output_directory/$BUILD_ID"
test -x "$output_directory/$BUILD_ID/bin/qemu-system-x86_64"
test -x "$output_directory/$BUILD_ID/bin/qemu-system-aarch64"
printf 'Native QEMU built in Docker and copied out.\n  base: %s\n  artifact: %s/%s\n' \
  "$docker_base" "$output_directory" "$BUILD_ID"
