#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 1 ]] || { echo 'usage: prepare.sh DOWNLOADED_SONIC_VS_IMG_GZ' >&2; exit 2; }
directory=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
archive=$(realpath "$1")
disk=${archive%.gz}
[[ $disk != "$archive" && ! -e $disk ]] || { echo 'Expected .gz archive and a new output disk path.' >&2; exit 1; }
gzip -dc "$archive" > "$disk.partial"
mv "$disk.partial" "$disk"
sha256sum "$archive" "$disk" > "$disk.sha256"
digest=$(sha256sum "$disk")
PKR_VAR_source_disk=$disk bash "$directory/../../build-image.sh" \
  nico-netris/sonic-upstream-probe "$directory/../../sonic-disk/build" \
  --arg "source_disk_sha256=${digest%% *}"
echo 'Upstream SONiC packaged for emulation testing; this is not a Dell image.'
