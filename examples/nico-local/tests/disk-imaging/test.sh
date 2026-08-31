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
image_url=https://nico.test/dpu.qcow2
image_payload=test-image
image_sha=$(printf '%s' "$image_payload" | sha256sum | awk '{print $1}')
mkdir -p "$bin_dir" "$state_dir"

awk -v image_url="$image_url" -v image_sha="$image_sha" -v image_disk="$image_disk" '
  $0 == "image_url=NICO_LOCAL_IMAGE_URL" { print "image_url=" image_url; next }
  $0 == "image_sha=NICO_LOCAL_IMAGE_SHA256" { print "image_sha=" image_sha; next }
  $0 == "image_disk=/dev/vda" { print "image_disk=" image_disk; next }
  { print }
' "$source_script" >"$generated_script"
chmod 0755 "$generated_script"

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
set -eu
count=$(cat "$TEST_STATE/e2fsck-count" 2>/dev/null || printf '0')
count=$((count + 1))
printf '%s\n' "$count" >"$TEST_STATE/e2fsck-count"
printf '%s\n' "$*" >>"$TEST_STATE/e2fsck-args"
if [ "$count" -eq 1 ]; then
  exit "${TEST_E2FSCK_STATUS:-0}"
fi
exit "${TEST_E2FSCK_VERIFY_STATUS:-0}"
EOF
chmod 0755 "$bin_dir/e2fsck"

cat >"$bin_dir/blockdev" <<'EOF'
#!/bin/sh
set -eu
printf '%s\n' "$*" >"$TEST_STATE/blockdev-args"
EOF
chmod 0755 "$bin_dir/blockdev"

PATH="$bin_dir:$PATH" TEST_STATE="$state_dir" TEST_E2FSCK_STATUS=1 \
  "$generated_script" >"$output" 2>&1

test "$(cat "$state_dir/convert-count")" -eq 2
test "$(cat "$state_dir/compare-count")" -eq 2
test "$(cat "$state_dir/e2fsck-count")" -eq 2
test "$(sed -n '1p' "$state_dir/e2fsck-args")" = "-f -y ${image_disk}1"
test "$(sed -n '2p' "$state_dir/e2fsck-args")" = "-f -n ${image_disk}1"
test "$(cat "$state_dir/blockdev-args")" = "--flushbufs $image_disk"
grep -Fq 'Installed image verification failed; retrying the complete image' "$output"
grep -Fq "Repairing the installed root filesystem on ${image_disk}1" "$output"
grep -Fq "Verifying the repaired root filesystem on ${image_disk}1" "$output"
grep -Fq 'Image installed; rebooting' "$output"

fatal_state_dir=$fixture/fatal-state
fatal_output=$fixture/fatal-output
mkdir -p "$fatal_state_dir"
if PATH="$bin_dir:$PATH" TEST_STATE="$fatal_state_dir" TEST_E2FSCK_STATUS=4 \
    "$generated_script" >"$fatal_output" 2>&1; then
  printf 'disk imaging unexpectedly accepted an uncorrected filesystem\n' >&2
  exit 1
fi
grep -Fq 'Installed root filesystem repair failed with status 4' "$fatal_output"

verify_state_dir=$fixture/verify-state
verify_output=$fixture/verify-output
mkdir -p "$verify_state_dir"
if PATH="$bin_dir:$PATH" TEST_STATE="$verify_state_dir" \
    TEST_E2FSCK_STATUS=1 TEST_E2FSCK_VERIFY_STATUS=4 \
    "$generated_script" >"$verify_output" 2>&1; then
  printf 'disk imaging unexpectedly accepted a filesystem that failed verification\n' >&2
  exit 1
fi
grep -Fq 'Installed root filesystem verification failed with status 4' "$verify_output"

printf 'NICo-local DPU disk imaging verifies the copy and repairs its offline root filesystem.\n'
