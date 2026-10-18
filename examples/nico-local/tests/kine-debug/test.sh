#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
lab=$repo_root/library/nico/lab/build
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT

# Preserve the datastore endpoints, including a file without a final newline.
printf '%s\n' '--storage-dir=${SNAP_DATA}/var/kubernetes/backend/' >"$fixture/args"
printf '%s' '--listen=unix://${SNAP_DATA}/var/kubernetes/backend/kine.sock:12379' >>"$fixture/args"
cp "$fixture/args" "$fixture/expected"
printf '\n%s\n' '--log-level=debug' >>"$fixture/expected"
bash "$lab/enable-kine-debug.sh" "$fixture/args"
cmp "$fixture/expected" "$fixture/args"
bash "$lab/enable-kine-debug.sh" "$fixture/args"
cmp "$fixture/expected" "$fixture/args"

# Replace a configured level rather than retaining a conflicting argument.
for option in '--log-level=info' '--log-level info'; do
  printf '%s\n' "$option" '--listen=unix:///test/kine.sock' >"$fixture/args"
  printf '%s\n' '--log-level=debug' '--listen=unix:///test/kine.sock' >"$fixture/expected"
  bash "$lab/enable-kine-debug.sh" "$fixture/args"
  cmp "$fixture/expected" "$fixture/args"
done

if bash "$lab/enable-kine-debug.sh" "$fixture/missing" >"$fixture/error" 2>&1; then
  echo 'debug configuration silently created missing datastore arguments' >&2
  exit 1
fi
test ! -e "$fixture/missing"

# The final lab layer must actually apply the setting during image construction.
grep -Fq 'source      = "enable-kine-debug.sh"' "$lab/Image.pkr.hcl"
grep -Fxq 'bash /tmp/nico-local-enable-kine-debug' "$lab/provision.sh"
echo 'Final lab image enables Kine debug logging without changing datastore endpoints.'
