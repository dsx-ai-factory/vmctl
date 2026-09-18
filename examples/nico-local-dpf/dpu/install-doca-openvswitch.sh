#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

repository=https://linux.mellanox.com/public/repo/doca/3.4.0/ubuntu26.04/arm64-sbsa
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
  06e99473736d4114a67c8a090e92311170ac7f27d68720ee35fa5a1c59c74ba4
download \
  doca-openvswitch-switch_3.4.0040-1.2604086_arm64.deb \
  29f523274788bf349a7275460de917254c781e63cfe2e389aeb3bc1888587dcc
download \
  python3-doca-openvswitch_3.4.0040-1.2604086_arm64.deb \
  fd8f2ef7585f455b163798dc4ab94bfa403769f50577f77a6fe02f5eac2350d6
download \
  ibverbs-providers_2604.0.7-1_arm64.deb \
  84ee6052e91ee51116a7ff85f2a0e67c50f8196858ab18eacacb2b27023cc57e
download \
  libibverbs1_2604.0.7-1_arm64.deb \
  df6591070b59aefb6265558d6d632bd11a5a96c5983a5c23c621e8138c4adc30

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
