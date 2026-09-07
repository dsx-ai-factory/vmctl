#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

media_device=/dev/disk/by-label/NICO_DPF
media_root=${NICO_DPF_MEDIA_ROOT:-/run/nico-local-dpf-media}
target_root=${NICO_DPF_TARGET_ROOT:-}
cloud_init_bin=${NICO_DPF_CLOUD_INIT_BIN:-cloud-init}
mounted=false
temporary_path=

cleanup() {
  if [[ -n $temporary_path ]]; then
    if ! rm -f -- "$temporary_path"; then
      printf 'warning: incomplete DPF seed file could not be removed: %s\n' \
        "$temporary_path" >&2
    fi
  fi
  if $mounted && ! umount -- "$media_root"; then
    printf 'warning: DPF firmware media could not be unmounted: %s\n' \
      "$media_root" >&2
  fi
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
  printf 'DPU firmware media is invalid\n  reason: %s\n' "$1" >&2
  exit 1
}

target_path() {
  printf '%s%s\n' "$target_root" "$1"
}

atomic_install() {
  local source=$1
  local destination=$2
  local mode=$3
  local directory
  directory=$(dirname -- "$destination")
  install -d -m 0755 -- "$directory"
  temporary_path=$(mktemp --tmpdir="$directory" .nico-dpf-seed.XXXXXX)
  install -m "$mode" -- "$source" "$temporary_path"
  mv -f -- "$temporary_path" "$destination"
  temporary_path=
  sync -f -- "$directory"
}

atomic_write() {
  local content=$1
  local destination=$2
  local mode=$3
  local directory
  directory=$(dirname -- "$destination")
  install -d -m 0755 -- "$directory"
  temporary_path=$(mktemp --tmpdir="$directory" .nico-dpf-seed.XXXXXX)
  chmod "$mode" -- "$temporary_path"
  printf '%s' "$content" >"$temporary_path"
  mv -f -- "$temporary_path" "$destination"
  temporary_path=
  sync -f -- "$directory"
}

if [[ -z ${NICO_DPF_MEDIA_ROOT:-} ]]; then
  udevadm settle --timeout=10
  # No DPF media is normal before the BMC receives its first SimpleUpdate.
  if [[ ! -b $media_device ]]; then
    exit 0
  fi
  install -d -m 0755 -- "$media_root"
  mount -o ro,nodev,nosuid,noexec -- "$media_device" "$media_root"
  mounted=true
fi

for name in dpf.cfg meta-data user-data SHA256SUMS; do
  [[ -f $media_root/$name && ! -L $media_root/$name ]] || \
    fail "required file $name is missing or is not a regular file"
done

[[ $(stat -c %s -- "$media_root/dpf.cfg") -le 4096 ]] || \
  fail 'dpf.cfg exceeds 4096 bytes'
[[ $(stat -c %s -- "$media_root/meta-data") -le 4096 ]] || \
  fail 'meta-data exceeds 4096 bytes'
[[ $(stat -c %s -- "$media_root/user-data") -le 1048576 ]] || \
  fail 'user-data exceeds 1048576 bytes'
[[ $(stat -c %s -- "$media_root/SHA256SUMS") -le 512 ]] || \
  fail 'SHA256SUMS exceeds 512 bytes'

checksum_names=$(
  awk '
    NF != 2 || length($1) != 64 || $1 !~ /^[0-9a-f]+$/ ||
      $2 !~ /^(dpf[.]cfg|meta-data|user-data)$/ { exit 1 }
    { print $2 }
  ' "$media_root/SHA256SUMS" | sort
) || fail 'SHA256SUMS has an invalid entry'
[[ $checksum_names == $'dpf.cfg\nmeta-data\nuser-data' ]] || \
  fail 'SHA256SUMS must name exactly the three firmware payload files'
(
  cd -- "$media_root"
  sha256sum --check --strict --status SHA256SUMS
) || fail 'firmware payload checksum verification failed'

printf 'network:\n  config: disabled\n' | cmp -s - "$media_root/dpf.cfg" || \
  fail 'dpf.cfg contains an unexpected network configuration'
IFS= read -r first_user_data_line <"$media_root/user-data" || \
  fail 'user-data is empty'
[[ $first_user_data_line == '#cloud-config' ]] || \
  fail 'user-data is not cloud-init YAML'
if od -An -v -t x1 -- "$media_root/user-data" | grep -qw 00; then
  fail 'user-data contains a NUL byte'
fi
[[ $(wc -l <"$media_root/meta-data") -eq 1 ]] && \
  grep -Eq '^instance-id: nico-local-dpf-[0-9a-f]{64}$' \
    "$media_root/meta-data" || fail 'meta-data has an invalid instance ID'

dpf_cfg_path=$(target_path /etc/cloud/cloud.cfg.d/dpf.cfg)
datasource_cfg_path=$(target_path /etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg)
user_data_path=$(target_path /var/lib/cloud/seed/nocloud-net/user-data)
meta_data_path=$(target_path /var/lib/cloud/seed/nocloud-net/meta-data)
state_path=$(target_path /var/lib/nico-local/dpf-firmware-media.sha256)
datasource_cfg=$'datasource:\n  NoCloud:\n    fs_label: null\n'
media_digest=$(sha256sum -- "$media_root/SHA256SUMS")
media_digest=${media_digest%% *}

if [[ -f $state_path && ! -L $state_path && $(stat -c %a -- "$state_path") == 600 ]] && \
  [[ $(<"$state_path") == "$media_digest" ]] && \
  [[ -f $dpf_cfg_path && ! -L $dpf_cfg_path && $(stat -c %a -- "$dpf_cfg_path") == 644 ]] && \
  [[ -f $datasource_cfg_path && ! -L $datasource_cfg_path && $(stat -c %a -- "$datasource_cfg_path") == 644 ]] && \
  [[ -f $user_data_path && ! -L $user_data_path && $(stat -c %a -- "$user_data_path") == 600 ]] && \
  [[ -f $meta_data_path && ! -L $meta_data_path && $(stat -c %a -- "$meta_data_path") == 600 ]] && \
  cmp -s -- "$media_root/dpf.cfg" "$dpf_cfg_path" && \
  printf '%s' "$datasource_cfg" | cmp -s - "$datasource_cfg_path" && \
  cmp -s -- "$media_root/user-data" "$user_data_path" && \
  cmp -s -- "$media_root/meta-data" "$meta_data_path"; then
  exit 0
fi

atomic_install "$media_root/dpf.cfg" "$dpf_cfg_path" 0644
atomic_write "$datasource_cfg" "$datasource_cfg_path" 0644
atomic_install "$media_root/user-data" "$user_data_path" 0600
atomic_install "$media_root/meta-data" "$meta_data_path" 0600
"$cloud_init_bin" clean --logs
atomic_write "$media_digest"$'\n' "$state_path" 0600
