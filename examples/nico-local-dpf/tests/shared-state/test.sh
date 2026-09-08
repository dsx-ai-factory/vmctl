#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
dpf_example=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$dpf_example/../.." && pwd)
pxe_example=$repo_root/examples/nico-local

section_keys() {
  section=$1
  file=$2
  awk -v section="$section:" '
    $0 == section { inside = 1; next }
    inside && /^[^ ]/ { exit }
    inside && /^  [^ ].*:$/ {
      key = $0
      sub(/^  /, "", key)
      sub(/:$/, "", key)
      print key
    }
  ' "$file"
}

assert_disjoint_section() {
  section=$1
  pxe_keys=$(section_keys "$section" "$pxe_example/vm.yaml")
  dpf_keys=$(section_keys "$section" "$dpf_example/vm.yaml")
  for key in $pxe_keys; do
    if printf '%s\n' "$dpf_keys" | grep -Fxq "$key"; then
      echo "nico-local and nico-local-dpf share a $section key: $key" >&2
      exit 1
    fi
  done
}

for section in images networks vms; do
  assert_disjoint_section "$section"
done

grep -Fqx 'name: nico-local' "$pxe_example/vm.yaml"
grep -Fqx 'name: nico-local-dpf' "$dpf_example/vm.yaml"
for example in "$pxe_example" "$dpf_example"; do
  if rg -n '\$repo_root/\.state|--state-dir[[:space:]]+.*\.state' "$example"; then
    echo "NICo example overrides the standard vm state directory: $example" >&2
    exit 1
  fi
  grep -Fq 'input_dir=${NICO_LOCAL_INPUT_DIR:-}' "$example/prepare.sh"
  grep -Fq 'input_dir=$(mktemp -d)' "$example/prepare.sh"
done
grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \' \
  "$dpf_example/enroll.sh"

# vm image export requires an absent destination. Reserve a private temporary
# directory, not the destination files themselves.
grep -Fq 'image_archive_dir=$(mktemp -d "$input_dir/.image-archives.XXXXXX")' \
  "$dpf_example/prepare.sh"
grep -Fq 'dpu_image_archive=$image_archive_dir/dpu-image.vmi' \
  "$dpf_example/prepare.sh"
grep -Fq 'host_image_archive=$image_archive_dir/host-image.vmi' \
  "$dpf_example/prepare.sh"
if rg -n '(dpu|host)_image_archive=\$\(mktemp' "$dpf_example/prepare.sh"; then
  echo 'NICo DPF pre-creates a vm image export destination' >&2
  exit 1
fi

printf 'NICo PXE and DPF examples use standard vm state with disjoint names.\n'
