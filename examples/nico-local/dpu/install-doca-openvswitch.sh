#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

repository=https://linux.mellanox.com/public/repo/doca/3.4.0/ubuntu24.04/arm64-sbsa
work=$(mktemp -d /tmp/nico-local-doca-openvswitch.XXXXXX)
trap 'rm -rf -- "$work"' EXIT HUP INT TERM

[ "$(dpkg --print-architecture)" = arm64 ] || {
  echo "DOCA Open vSwitch packages require an arm64 DPU image" >&2
  exit 1
}

download() {
  filename=$1
  checksum=$2
  curl --fail --silent --show-error --location --max-time 300 \
    --retry 6 --retry-all-errors --retry-delay 2 \
    "$repository/pool/$filename" -o "$work/$filename"
  printf '%s  %s\n' "$checksum" "$work/$filename" | sha256sum -c -
}

download \
  doca-openvswitch-common_3.4.0040-1.2604086_arm64.deb \
  11bd21639a51813520c814016d798c11ef82bba8dcdf90ec4778740c94a18836
download \
  doca-openvswitch-switch_3.4.0040-1.2604086_arm64.deb \
  195ec6df3da20e19e163e2a7c313926d4fead4eff6678dc62a493f19f0bed68d
download \
  python3-doca-openvswitch_3.4.0040-1.2604086_arm64.deb \
  5a9e3248caf19cd4662a64ee90003f7127661ea35f7cd8479689f4b9cdd13369
download \
  ibverbs-providers_2604.0.7-1_arm64.deb \
  b5e106da298712f95dee88b9065745de74d840dcf78fe26c9c119a7ddb68f23b
download \
  libibverbs1_2604.0.7-1_arm64.deb \
  57e28b8d0eb73fbe026257141e27259b1ae122b8f597e8549baa435d686ff226
download \
  collectx_1.25.3-49320315-ubuntu24.04-aarch64-clxapi.deb \
  de93ca0b25e1a952942ce3517ff5a7efb5e637c25e25c17aba91754ab0ee94c5

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confold install -y "$work"/*.deb

for package in doca-openvswitch-common doca-openvswitch-switch \
  python3-doca-openvswitch; do
  [ "$(dpkg-query -W -f='${Version}' "$package")" = 3.4.0040-1.2604086 ] || {
    echo "unexpected installed version for $package" >&2
    exit 1
  }
done

apt-get clean
rm -rf /var/lib/apt/lists/*
