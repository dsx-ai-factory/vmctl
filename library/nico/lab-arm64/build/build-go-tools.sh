#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
case "$(uname -m)" in x86_64) arch=amd64;; aarch64) arch=arm64;; *) exit 1;; esac
build() { bash /tmp/go-source/image-build-go.sh /tmp/go-source "$@"; }
for command in dhcp-relay registry-proxy installer-media; do
  build "$arch" "/tmp/nico-local-$command" "./examples/nico-local/src/$command"
done
# These run inside the ARM64 DPU installer environment, even on an x86 lab.
build arm64 /tmp/nico-local-host-firmware-installer ./examples/nico-local/src/host-firmware-installer
build arm64 /tmp/nico-local-firmware-installer ./library/dpu/build/cmd/firmware-installer
build "$arch" /usr/share/nico-local/boot-artifacts/nico-local-tftpd ./library/nico/lab-arm64/build/cmd/nico-local-tftpd
build "$arch" /usr/local/libexec/nico-local-oci-append ./library/nico/lab-arm64/build/cmd/nico-local-oci-append
rm -rf /tmp/go-source /tmp/vmctl-go-cache
