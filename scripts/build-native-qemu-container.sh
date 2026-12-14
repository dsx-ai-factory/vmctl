#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

# Shared with the L1 helper. Read the build ID produced by vm instead of
# reconstructing it from a second copy of the build recipe.
native_qemu_artifact_id() {
  python3 - "$1" <<'PY'
import json
import os
import pathlib
import re
import sys

output = pathlib.Path(sys.argv[1])
if output.is_symlink() or not output.is_dir():
    raise SystemExit(f"Native QEMU artifacts are unavailable.\n  expected directory: {output}")
manifests = list(output.glob("*/vmctl-runtime.json"))
if len(manifests) != 1:
    raise SystemExit(f"Expected one QEMU runtime manifest.\n  output directory: {output}\n  received count: {len(manifests)}")
manifest = manifests[0]
runtime = manifest.parent
if runtime.is_symlink() or manifest.is_symlink() or not manifest.is_file():
    raise SystemExit(f"QEMU runtime manifest is unavailable.\n  expected path: {manifest}")
try:
    data = json.loads(manifest.read_text())
except (OSError, ValueError) as exc:
    raise SystemExit(f"QEMU runtime manifest cannot be read.\n  manifest: {manifest}\n  system error: {exc}")
if not re.fullmatch("[0-9a-f]{64}", runtime.name) or not isinstance(data, dict) or data.get("build_id") != runtime.name:
    raise SystemExit(f"QEMU runtime manifest and directory must identify the same valid build.\n  manifest: {manifest}")
for name in ("qemu-system-x86_64", "qemu-system-aarch64"):
    binary = runtime / "bin" / name
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise SystemExit(f"QEMU runtime executable is unavailable.\n  expected path: {binary}")
print(runtime.name)
PY
}
if [[ "${BASH_SOURCE[0]}" != "$0" ]]; then return 0; fi

set -euo pipefail

readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly REPOSITORY_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"
readonly SOURCE_DIR="$REPOSITORY_DIR/internal/clients/qemu/native"
readonly PASST_SOURCE_DIR="$REPOSITORY_DIR/internal/clients/passt"

usage() {
  printf 'Usage: %s BASE OUTPUT_DIRECTORY [both|passt-only] [CONFIG_FILE]\n' "${0##*/}" >&2
  printf 'BASE must be debian-13, ubuntu-22.04, ubuntu-24.04, ubuntu-26.04, or rocky-10.2.\n' >&2
}
if [[ ( $# -lt 2 || $# -gt 4 ) || -z "$1" || -z "$2" ]]; then usage; exit 2; fi

base=$1
build_mode=${3:-both}
case "$build_mode" in
  both) build_qemu=1 ;;
  passt-only) build_qemu=0 ;;
  *) usage; exit 2 ;;
esac
case "$base" in
  debian-13) docker_base=debian:13 ;;
  ubuntu-22.04|ubuntu-24.04|ubuntu-26.04) docker_base="ubuntu:${base#ubuntu-}" ;;
  rocky-10.2) docker_base=rockylinux/rockylinux:10.2 ;;
  *) usage; exit 2 ;;
esac
command -v docker >/dev/null || { printf 'docker is required to build native tools in a container.\n' >&2; exit 1; }
vm_binary=${VM_INTEGRATION_VM_BINARY:-vm}
if [[ "$vm_binary" != */* ]]; then
  vm_binary=$(command -v -- "$vm_binary") || {
    printf 'vm is required to build native tools through host setup.\n  command: %s\n' "${VM_INTEGRATION_VM_BINARY:-vm}" >&2
    exit 1
  }
fi
[[ -x "$vm_binary" ]] || { printf 'vm executable is missing or not executable.\n  expected path: %s\n' "$vm_binary" >&2; exit 1; }
command -v python3 >/dev/null || { printf 'python3 is required.\n' >&2; exit 1; }
PASST_VERSION="$(python3 - "$PASST_SOURCE_DIR/install.go" <<'PY'
import pathlib
import re
import sys
source = pathlib.Path(sys.argv[1]).read_text()
match = re.search(r'^const Version = "([^\"]+)"$', source, re.MULTILINE)
if not match:
    raise SystemExit("could not read the pinned passt version")
print(match.group(1))
PY
)"
readonly PASST_VERSION

mkdir -p -- "$(dirname -- "$2")"
output_parent=$(cd -- "$(dirname -- "$2")" && pwd)
output_directory="$output_parent/$(basename -- "$2")"
if [[ -e "$output_directory" || -L "$output_directory" ]]; then
  printf 'Output directory already exists.\n  output directory: %s\n' "$output_directory" >&2
  exit 1
fi
image="vm-native-qemu-build:${base//./-}-$$"
container=
build_context=$(mktemp -d "${TMPDIR:-/tmp}/vm-native-qemu-build.XXXXXXXX")
cleanup() {
  local status=$?
  trap - EXIT
  if [[ -n "$container" ]]; then docker rm --force "$container" >/dev/null || status=1; fi
  if docker image inspect "$image" >/dev/null 2>&1; then
    docker image rm "$image" >/dev/null || status=1
  fi
  rm -rf -- "$build_context" || status=1
  exit "$status"
}
trap cleanup EXIT

cp -- "$SOURCE_DIR/Containerfile" "$build_context/"
cp -- "$vm_binary" "$build_context/vm"
docker build --network=host --build-arg "BASE_IMAGE=$docker_base" \
  --build-arg "BUILD_QEMU=$build_qemu" \
  --build-arg "PASST_VERSION=$PASST_VERSION" \
  --file "$build_context/Containerfile" --tag "$image" "$build_context"
container=$(docker create --network=host "$image" sleep infinity)
docker start "$container" >/dev/null
dependency_args=(--install --accept-all)
if [[ "$build_qemu" == 1 ]]; then dependency_args+=(--native-devices); fi
config_args=()
if [[ -n "${4:-}" ]]; then
  docker exec "$container" mkdir -p /vm-project
  docker cp "$4" "$container:/vm-project/.vm.cfg"
  config_args+=(--workdir /vm-project)
fi
docker exec "${config_args[@]}" "$container" /usr/local/bin/vm host deps "${dependency_args[@]}"
install -d -m 0755 "$output_directory"
if [[ "$build_qemu" == 1 ]]; then
  BUILD_ID=$(docker exec "$container" readlink /usr/local/lib/vm/qemu/current)
  if [[ ! "$BUILD_ID" =~ ^[0-9a-f]{64}$ ]]; then
    printf 'Container selected an invalid QEMU build ID.\n  received build ID: %s\n' "$BUILD_ID" >&2
    exit 1
  fi
  docker cp "$container:/usr/local/lib/vm/qemu/$BUILD_ID" "$output_directory/$BUILD_ID"
  artifact_id=$(native_qemu_artifact_id "$output_directory")
  if [[ "$artifact_id" != "$BUILD_ID" ]]; then
    printf 'Exported QEMU build does not match the installed runtime.\n  expected build ID: %s\n  received build ID: %s\n' \
      "$BUILD_ID" "$artifact_id" >&2
    exit 1
  fi
fi
install -d -m 0755 "$output_directory/passt"
docker cp "$container:/usr/local/lib/vm/passt/$PASST_VERSION" \
  "$output_directory/passt/$PASST_VERSION"
test -x "$output_directory/passt/$PASST_VERSION/passt"
if [[ "$build_qemu" == 1 ]]; then
  printf 'Native QEMU and passt built in Docker and copied out.\n  base: %s\n  QEMU artifact: %s/%s\n  passt artifact: %s/passt/%s/passt\n' \
    "$docker_base" "$output_directory" "$BUILD_ID" "$output_directory" "$PASST_VERSION"
else
  printf 'Passt built in Docker and copied out.\n  base: %s\n  artifact: %s/passt/%s/passt\n' \
    "$docker_base" "$output_directory" "$PASST_VERSION"
fi
