#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

if [ "$#" -ne 0 ]; then
  echo "usage: $0" >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/source.env"

for command_name in curl sha256sum tar patch cargo; do
  command -v "$command_name" >/dev/null 2>&1 || {
    echo "required command is unavailable: $command_name" >&2
    exit 1
  }
done

work_dir=$(mktemp -d /tmp/vm-bmc-mock-test.XXXXXX)
case "$work_dir" in
  /tmp/vm-bmc-mock-test.*) ;;
  *) echo "refusing unsafe bmc-mock test directory: $work_dir" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

archive=$work_dir/infra-controller.tar.gz
curl --fail --location --silent --show-error \
  "$BMC_MOCK_UPSTREAM_ARCHIVE_URL" \
  --output "$archive"
printf '%s  %s\n' "$BMC_MOCK_UPSTREAM_ARCHIVE_SHA256" "$archive" | \
  sha256sum --check --strict
tar -xzf "$archive" -C "$work_dir"

source_dir=$work_dir/infra-controller-$BMC_MOCK_UPSTREAM_COMMIT
[ -f "$source_dir/crates/bmc-mock/Dockerfile" ] || {
  echo "pinned archive is missing crates/bmc-mock/Dockerfile" >&2
  exit 1
}
patch --batch --fuzz=0 --directory "$source_dir" -p1 \
  <"$script_dir/configurable-dpu-firmware.patch"

cd "$source_dir"
cargo test -p bmc-mock --bin bmc-mock \
  reports_configured_dpu_firmware_versions
cargo test -p bmc-mock --lib \
  state_refresh_drives_the_configured_domain
