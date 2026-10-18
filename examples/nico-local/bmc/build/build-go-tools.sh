#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
case "$(uname -m)" in x86_64) arch=amd64;; aarch64) arch=arm64;; *) exit 1;; esac
bash /tmp/go-source/image-build-go.sh /tmp/go-source "$arch" /tmp/nico-local-bmc-proxy ./examples/nico-local/src/bmc-proxy
bash /tmp/go-source/image-build-go.sh /tmp/go-source arm64 /tmp/nico-local-firmware-installer ./library/dpu/build/cmd/firmware-installer
bash /tmp/go-source/image-build-go.sh /tmp/go-source "$arch" /tmp/nico-local-installer-media ./examples/nico-local/src/installer-media
