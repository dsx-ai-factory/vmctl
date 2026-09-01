#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
source_script=$repo_root/library/nico/lab/boot-artifacts/disk-imaging.sh
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

bin_dir=$fixture/bin
state_dir=$fixture/state
generated_script=$fixture/disk-imaging.sh
output=$fixture/output
image_disk=$fixture/disk
image_origin=https://nico.test
image_path=images/dpu.qcow2
image_url=$image_origin/$image_path
image_payload=test-image
image_sha=$(printf '%s' "$image_payload" | sha256sum | awk '{print $1}')
mkdir -p "$bin_dir" "$state_dir"

awk -v image_path="$image_path" -v image_sha="$image_sha" -v image_disk="$image_disk" '
  $0 == "image_path=NICO_LOCAL_IMAGE_PATH" { print "image_path=" image_path; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  $0 == "image_disk=/dev/vda" { print "image_disk=" image_disk; next }
  { print }
' "$source_script" >"$generated_script"
chmod 0755 "$generated_script"
printf 'NICO_LOCAL_PXE_DPU_ORIGIN=%s\n' "$image_origin" >"$fixture/environment"

cat >"$bin_dir/curl" <<'EOF'
#!/bin/sh
printf '%s' test-image
EOF
chmod 0755 "$bin_dir/curl"

cat >"$bin_dir/qemu-img" <<'EOF'
#!/bin/sh
set -eu
case "$1" in
  convert)
    count=$(cat "$TEST_STATE/convert-count" 2>/dev/null || printf '0')
    printf '%s\n' "$((count + 1))" >"$TEST_STATE/convert-count"
    ;;
  compare)
    count=$(cat "$TEST_STATE/compare-count" 2>/dev/null || printf '0')
    count=$((count + 1))
    printf '%s\n' "$count" >"$TEST_STATE/compare-count"
    [ "$count" -gt 1 ]
    ;;
  *)
    printf 'unexpected qemu-img command: %s\n' "$1" >&2
    exit 2
    ;;
esac
EOF
chmod 0755 "$bin_dir/qemu-img"

cat >"$bin_dir/success" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod 0755 "$bin_dir/success"
for command in partprobe sgdisk sleep sync systemctl; do
  ln -s success "$bin_dir/$command"
done

cat >"$bin_dir/e2fsck" <<'EOF'
#!/bin/sh
printf '%s\n' 'e2fsck must not mutate a byte-verified installed image' >&2
exit 99
EOF
chmod 0755 "$bin_dir/e2fsck"

cat >"$bin_dir/blockdev" <<'EOF'
#!/bin/sh
set -eu
printf '%s\n' "$*" >"$TEST_STATE/blockdev-args"
EOF
chmod 0755 "$bin_dir/blockdev"

PATH="$bin_dir:$PATH" TEST_STATE="$state_dir" \
VM_NICO_ENVIRONMENT_FILE="$fixture/environment" \
  "$generated_script" >"$output" 2>&1

test "$(cat "$state_dir/convert-count")" -eq 2
test "$(cat "$state_dir/compare-count")" -eq 2
test "$(cat "$state_dir/blockdev-args")" = "--flushbufs $image_disk"
grep -Fq 'Installed image verification failed; retrying the complete image' "$output"
grep -Fq 'Image installed; rebooting' "$output"

printf 'NICo-local DPU disk imaging verifies and flushes the exact copied image without mutating its filesystem.\n'
