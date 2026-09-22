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
  if [[ $section == images ]]; then
    python3 - "$file" <<'PY'
import sys, yaml
with open(sys.argv[1]) as source:
    stack = yaml.safe_load(source)
tags = set(stack.get("images", {}))
for vm in stack["vms"].values():
    if isinstance(vm["image"], dict):
        tags.add(vm["image"]["tag"])
print("\n".join(sorted(tags)))
PY
    return
  fi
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
done
grep -Fq 'NICO_LOCAL_EXPECTED_MACHINE_PREFIX=nico-local-dpf \' \
  "$dpf_example/enroll.sh"

printf 'NICo PXE and DPF examples use standard vm state with disjoint names.\n'
