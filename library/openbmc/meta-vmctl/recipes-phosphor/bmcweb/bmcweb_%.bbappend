# SPDX-License-Identifier: MIT
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI += "file://vmctl-dpu-profile.patch file://vmctl-secure-boot.patch file://vmctl-board-manager.patch file://vmctl-rshim-control.patch file://vmctl-dpu-install.patch"
SRC_URI += "file://vmctl-bluefield-bios.patch"
SRC_URI += "file://vmctl-hpe-bios.patch"
SRC_URI += "file://vmctl-hpe-boot-order.patch"
SRC_URI += "file://vmctl-host-boot-options.patch"
