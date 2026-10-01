#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Run only in the image builder. The external, unmodified runtime packages are
# downloaded into the guest; no vendor kernel source is part of this checkout.
# DOCA 3.2.3 supports Noble ARM64 with the 6.8 generic kernel.
. /etc/os-release
if [[ ${ID:-} != ubuntu || ${VERSION_ID:-} != 24.04 || $(dpkg --print-architecture) != arm64 ]]; then
  echo 'The DPU mlx5 driver requires Ubuntu 24.04 ARM64.' >&2
  exit 1
fi
export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y --no-install-recommends curl ca-certificates linux-image-generic linux-headers-generic mstflint

# MFT (mft + kernel-mft-dkms) provides the real mlxprivhost, mlxconfig,
# mlxfwreset and flint CLIs, plus the mst_pci/mst_pciconf kernel modules that
# `mst start` needs to create a working /dev/mst/<name> device node.
# DPF's own dpuagent calls mlxprivhost against that node directly to set DPU
# zero-trust mode. Pulled from the same DOCA repo as the MLNX_OFED driver
# below so the MFT userspace tools and kernel module stay version-matched.
driver_dir=$(mktemp -d /var/tmp/vm-dpu-driver.XXXXXX)
trap 'rm -rf -- "$driver_dir"' EXIT
repo=https://linux.mellanox.com/public/repo/doca/3.2.3/ubuntu24.04/arm64-sbsa
while read -r checksum filename; do
  curl --fail --silent --show-error --location --retry 3 "$repo/$filename" -o "$driver_dir/$filename"
  printf '%s  %s\n' "$checksum" "$driver_dir/$filename" | sha256sum --check --status
done <<'PACKAGES'
2a0e3a70b4b96d3977ce15b8e6883e04bc94721e14302e535410da58fb57fe5c mlnx-ofed-kernel-dkms_25.10.OFED.25.10.3.1.8.1-1_all.deb
2cfe8a86e5c8d9b2aa6a74d37725373b480f20abe780d333b2d4892dba77f9aa mlnx-ofed-kernel-utils_25.10.OFED.25.10.3.1.8.1-1_arm64.deb
2454ce98caa6a56ae3edcc9fd1adb4a1171259f08ca412da0b629e860e7e8517 mlnx-tools_2510.0.24-1_arm64.deb
e7ce7d699ea4efc3fa74a541657b19e3603fe7a3d1f6885eeb6190b079dd594e kernel-mft-dkms_4.34.1.25-1_all.deb
5a42f6e47957c2c80b4c08b0087da2aa088d958d1a72eda1fb29275d979f8afe mft_4.34.1-25_arm64.deb
1ddfae79191d66ce2ca11e7f61ddf15075b51a0d24685ca5c8071dfe654156f0 mlnx-iproute2_2510.0.11-1_arm64.deb
PACKAGES
apt-get install -y --no-install-recommends "$driver_dir/"*.deb

# mlnx-sf and dpu-agent invoke mlxdevm by name from a system service.
# Expose only that vendor CLI without replacing the system iproute2 tools.
ln -sfn /opt/mellanox/iproute2/sbin/mlxdevm /usr/sbin/mlxdevm
mlxdevm -V

# Select the installed GA kernel, not the running builder kernel. Refuse a
# successful build if DKMS left the stock mlx5 module as the selected driver.
kernel=$(find /lib/modules -mindepth 1 -maxdepth 1 -type d -name '6.8.*-generic' -printf '%f\n' | sort -V | tail -n 1)
if [[ -z $kernel ]]; then
  echo 'The DPU image has no installed 6.8 generic kernel.' >&2
  exit 1
fi
dkms autoinstall -k "$kernel"
depmod -a "$kernel"
module=$(modinfo -k "$kernel" -F filename mlx5_core)
case "$module" in
  */updates/dkms/*) ;;
  *) echo "The vendor mlx5 driver was not selected for kernel $kernel: $module" >&2; exit 1 ;;
esac
modinfo -k "$kernel" fwctl >/dev/null
modinfo -k "$kernel" mst_pci >/dev/null
modinfo -k "$kernel" mst_pciconf >/dev/null
install -d -m 0755 /etc/modprobe.d /etc/default/grub.d
# openibd explicitly loads mlx5_ib, bypassing a module blacklist. Keep its
# mlx5 loader disabled and let modules-load/udev load the Ethernet driver.
sed -i '/^[[:space:]]*MLX5_LOAD=/d' /etc/infiniband/openib.conf
printf '%s\n' 'MLX5_LOAD=no' >>/etc/infiniband/openib.conf
printf '%s\n' 'blacklist mlx5_ib' 'install mlx5_ib /bin/false' >/etc/modprobe.d/mlx5-ethernet-only.conf
# Match the kernel checked above even if the base image contains another ABI.
printf 'GRUB_DEFAULT="Advanced options for Ubuntu>Ubuntu, with Linux %s"\n' "$kernel" >/etc/default/grub.d/60-vm-dpu-kernel.cfg
update-initramfs -u -k "$kernel"
update-grub
install -d -m 0755 /usr/share/vm
printf '%s\n' "kernel=$kernel" 'driver=25.10.OFED.25.10.3.1.8.1-1' > /usr/share/vm/dpu-driver
