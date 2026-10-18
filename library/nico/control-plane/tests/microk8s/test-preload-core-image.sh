#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../../build" && pwd)
fixture_dir=$(mktemp -d)
trap 'rm -rf -- "$fixture_dir"' EXIT HUP INT TERM

cat >"$fixture_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VM_NICO_PRELOAD_TEST_LOG"
if [ "${VM_NICO_PRELOAD_FAIL:-}" = pull ] && [ "$1" = ctr ]; then
  exit 1
fi
case "$*" in
  'ctr images pull --plain-http --platform linux/amd64 localhost:32000/nico/nvmetal-carbide:nico-local'|\
  'ctr images pull --plain-http --platform linux/arm64 localhost:32000/nico/nvmetal-carbide:nico-local'|\
  'status --wait-ready') ;;
  *) exit 1 ;;
esac
SCRIPT
chmod +x "$fixture_dir/microk8s"
cat >"$fixture_dir/cleanup" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'cleanup %s\n' "$*" >>"$VM_NICO_PRELOAD_TEST_LOG"
test "${VM_NICO_PRELOAD_FAIL:-}" != cleanup
SCRIPT
chmod +x "$fixture_dir/cleanup"
export VM_NICO_CLEANUP_CONTAINERD_IMAGE_COMMAND="$fixture_dir/cleanup"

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
cleanup localhost:32000/nico/nvmetal-carbide:nico-local amd64
status --wait-ready
ctr images pull --plain-http --platform linux/arm64 localhost:32000/nico/nvmetal-carbide:nico-local
cleanup localhost:32000/nico/nvmetal-carbide:nico-local arm64
status --wait-ready
EOF
cmp "$fixture_dir/expected" "$actual"

for failure in pull cleanup; do
  : >"$actual"
  if VM_NICO_MICROK8S_COMMAND="$fixture_dir/microk8s" \
      VM_NICO_PRELOAD_TEST_LOG="$actual" VM_NICO_PRELOAD_FAIL="$failure" \
        sh "$nico_dir/preload-core-image.sh" \
          localhost:32000/nico nico-local amd64; then
    echo "NICo core preload unexpectedly continued after failed $failure" >&2
    exit 1
  fi
  printf '%s\n' 'ctr images pull --plain-http --platform linux/amd64 localhost:32000/nico/nvmetal-carbide:nico-local' >"$fixture_dir/expected"
  if [ "$failure" = cleanup ]; then
    printf '%s\n' 'cleanup localhost:32000/nico/nvmetal-carbide:nico-local amd64' >>"$fixture_dir/expected"
  fi
  cmp "$fixture_dir/expected" "$actual"
done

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
