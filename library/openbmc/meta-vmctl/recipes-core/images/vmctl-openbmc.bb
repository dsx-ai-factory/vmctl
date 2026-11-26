# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
SUMMARY = "OpenBMC Redfish guest for the vmctl ARM64 virtual machine"
LICENSE = "MIT"

inherit core-image

IMAGE_INSTALL:append = " bmcweb phosphor-objmgr phosphor-user-manager phosphor-settings-manager phosphor-logging vmctl-power vmctl-seed curl"
IMAGE_FSTYPES = "wic"
WKS_FILE = "vmctl-arm64.wks"
EFI_PROVIDER = "systemd-boot"
WKS_FILE_DEPENDS:append = " systemd-boot"
