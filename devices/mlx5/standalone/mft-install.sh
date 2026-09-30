#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Install the vendor package unchanged in a disposable guest.
set -euo pipefail
readonly package=${1:?usage: mft-install.sh /path/to/mft_4.34.1-25_ARCH.deb}
architecture=$(dpkg --print-architecture)
[[ $(dpkg-deb -f "$package" Architecture) == "$architecture" ]]
case "$architecture" in
    arm64) checksum=5a42f6e47957c2c80b4c08b0087da2aa088d958d1a72eda1fb29275d979f8afe ;;
    amd64) checksum=a46ba562edc274fc3f6a6d817bc43edec89d93cbf9a6cb5a6a870fa5a0655627 ;;
    *) echo 'MFT acceptance supports Arm64 and AMD64 guests.' >&2; exit 1 ;;
esac
printf '%s  %s\n' "$checksum" "$package" | sha256sum -c -
export DEBIAN_FRONTEND=noninteractive
missing=()
for dependency in kmod python3 pciutils strace; do
    if status=$(dpkg-query -W -f='${db:Status-Status}' "$dependency" 2>/dev/null) && [[ $status == installed ]]; then
        continue
    fi
    missing+=("$dependency")
done
if [[ ${#missing[@]} -gt 0 ]]; then
    apt-get update -qq
    apt-get -o DPkg::Lock::Timeout=120 install -y "${missing[@]}"
fi
apt-get -o DPkg::Lock::Timeout=120 install -y "$(realpath "$package")"
[[ $(dpkg-query -W -f='${Version}' mft) == 4.34.1-25 ]]
mlxconfig --version
mlxprivhost --version
