#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$test_dir/../../../.." && pwd)
source_script=$repo_root/library/nico/lab/boot-artifacts/disk-imaging.sh
fixture=$(mktemp -d "${TMPDIR:-/tmp}/vm-nico-pxe-integrity.XXXXXX")
case "$fixture" in
  "${TMPDIR:-/tmp}"/vm-nico-pxe-integrity.*) ;;
  *) echo "refusing unsafe PXE integrity fixture: $fixture" >&2; exit 1 ;;
esac
trap 'rm -rf -- "$fixture"' EXIT HUP INT TERM

mkdir -p "$fixture/bin"
sed \
  -e 's|^image_url=NICO_LOCAL_IMAGE_URL$|image_url=http://pxe.example.test/dpu.qcow2|' \
  -e 's|^image_sha=NICO_LOCAL_IMAGE_SHA256$|image_sha=test-image-sha|' \
  "$source_script" >"$fixture/disk-imaging.sh"
chmod 0755 "$fixture/disk-imaging.sh"

cat >"$fixture/bin/curl" <<'SCRIPT'
#!/bin/sh
printf 'verified source bytes\n'
SCRIPT
cat >"$fixture/bin/sha256sum" <<'SCRIPT'
#!/bin/sh
/bin/cat >/dev/null
printf 'test-image-sha  -\n'
SCRIPT
cat >"$fixture/bin/qemu-img" <<'SCRIPT'
#!/bin/sh
set -eu
printf '%s\n' "$1" >>"$NICO_PXE_TEST_EVENTS"
case "$1" in
  convert) exit 0 ;;
  compare)
    attempts=0
    test ! -f "$NICO_PXE_TEST_COMPARE_COUNT" || attempts=$(cat "$NICO_PXE_TEST_COMPARE_COUNT")
    attempts=$((attempts + 1))
    printf '%s\n' "$attempts" >"$NICO_PXE_TEST_COMPARE_COUNT"
    test "$attempts" -gt 1
    ;;
  *) exit 2 ;;
esac
SCRIPT
for command_name in sync sgdisk partprobe udevadm systemctl; do
  cat >"$fixture/bin/$command_name" <<'SCRIPT'
#!/bin/sh
printf '%s%s\n' "$(basename "$0")" "${1:+ $1}" >>"$NICO_PXE_TEST_EVENTS"
SCRIPT
done
cat >"$fixture/bin/sleep" <<'SCRIPT'
#!/bin/sh
exit 0
SCRIPT
chmod 0755 "$fixture/bin"/*

mkdir -p "$fixture/payload-fsck/lib"
cat >"$fixture/payload-fsck/ld-linux-aarch64.so.1" <<'SCRIPT'
#!/bin/sh
set -eu
test "$1" = --library-path
shift 2
exec "$@"
SCRIPT
cat >"$fixture/payload-fsck/e2fsck" <<'SCRIPT'
#!/bin/sh
printf 'e2fsck %s\n' "$*" >>"$NICO_PXE_TEST_EVENTS"
case "$*" in
  '-f -y /dev/vda1') exit 1 ;;
  '-f -n /dev/vda1') exit 0 ;;
  *) exit 2 ;;
esac
SCRIPT
: >"$fixture/payload-fsck/e2fsck.conf"
chmod 0755 \
  "$fixture/payload-fsck/ld-linux-aarch64.so.1" \
  "$fixture/payload-fsck/e2fsck"

NICO_PXE_TEST_EVENTS="$fixture/events" \
NICO_PXE_TEST_COMPARE_COUNT="$fixture/compare-count" \
NICO_LOCAL_PAYLOAD_FSCK_ROOT="$fixture/payload-fsck" \
PATH="$fixture/bin:/usr/bin:/bin" \
  "$fixture/disk-imaging.sh" >/dev/null

expected=$(cat <<'EVENTS'
convert
compare
convert
compare
sync
e2fsck -f -y /dev/vda1
e2fsck -f -n /dev/vda1
sgdisk -epv
partprobe /dev/vda
udevadm settle
sync
systemctl reboot
EVENTS
)
actual=$(cat "$fixture/events")
[ "$actual" = "$expected" ] || {
  echo "PXE disk imaging did not retry a successful-but-mismatched conversion" >&2
  printf 'expected:\n%s\nactual:\n%s\n' "$expected" "$actual" >&2
  exit 1
}

echo "NICo-local PXE disk imaging verifies each complete conversion before rebooting."
