#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../.." && pwd)
fixture_dir=$(mktemp -d)
trap 'rm -rf -- "$fixture_dir"' EXIT HUP INT TERM

cat >"$fixture_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VM_NICO_PRELOAD_TEST_LOG"
case "$*" in
  'ctr images pull --plain-http --platform linux/amd64 localhost:32000/nico/nvmetal-carbide:nico-local'|\
  'ctr images pull --plain-http --platform linux/arm64 localhost:32000/nico/nvmetal-carbide:nico-local'|\
  'status --wait-ready') ;;
  *) exit 1 ;;
esac
SCRIPT
chmod +x "$fixture_dir/microk8s"

actual=$fixture_dir/actual
VM_NICO_MICROK8S_COMMAND="$fixture_dir/microk8s" \
VM_NICO_PRELOAD_TEST_LOG="$actual" \
  sh "$nico_dir/preload-core-image.sh" \
    localhost:32000/nico nico-local amd64
VM_NICO_MICROK8S_COMMAND="$fixture_dir/microk8s" \
VM_NICO_PRELOAD_TEST_LOG="$actual" \
  sh "$nico_dir/preload-core-image.sh" \
    localhost:32000/nico nico-local arm64

cat >"$fixture_dir/expected" <<'EOF'
ctr images pull --plain-http --platform linux/amd64 localhost:32000/nico/nvmetal-carbide:nico-local
status --wait-ready
ctr images pull --plain-http --platform linux/arm64 localhost:32000/nico/nvmetal-carbide:nico-local
status --wait-ready
EOF
cmp "$fixture_dir/expected" "$actual"

if VM_NICO_MICROK8S_COMMAND="$fixture_dir/microk8s" \
    VM_NICO_PRELOAD_TEST_LOG="$actual" \
      sh "$nico_dir/preload-core-image.sh" localhost:32000/nico; then
  echo "NICo core image preload unexpectedly accepted a missing image tag" >&2
  exit 1
fi

if VM_NICO_MICROK8S_COMMAND="$fixture_dir/microk8s" \
    VM_NICO_PRELOAD_TEST_LOG="$actual" \
      sh "$nico_dir/preload-core-image.sh" \
        localhost:32000/nico nico-local s390x; then
  echo "NICo core image preload unexpectedly accepted an unsupported architecture" >&2
  exit 1
fi
