# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
SUMMARY = "OpenBMC Redfish guest for the vmctl ARM64 virtual machine"
LICENSE = "MIT"

inherit core-image

IMAGE_INSTALL:append = " bmcweb phosphor-certificate-manager phosphor-network phosphor-state-manager-bmc phosphor-objmgr phosphor-user-manager phosphor-settings-manager phosphor-logging vmctl-power vmctl-seed vmctl-profile-bluefield3 curl"
# The network IPMI daemon pulls in srvcfg-manager for Redfish service control.
IMAGE_INSTALL:append = " phosphor-ipmi-net phosphor-ipmi-host pam-ipmi"
IMAGE_FSTYPES = "wic wic.qcow2"
WKS_FILE = "vmctl-arm64.wks"
EFI_PROVIDER = "systemd-boot"
WKS_FILE_DEPENDS:append = " systemd-boot"
