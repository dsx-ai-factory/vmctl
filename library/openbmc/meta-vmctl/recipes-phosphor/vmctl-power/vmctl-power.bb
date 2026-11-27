# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
SUMMARY = "OpenBMC state provider for a vmctl-bound virtual machine"
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/MIT;md5=0835ade698e0bcf8506ecda2f7b4f302"
inherit systemd
FILESEXTRAPATHS:prepend := "${TOPDIR}/../:"
SRC_URI = "file://power.py file://require-target.conf file://vmctl-power.service file://vmctl-power.conf file://vm-bmc-virsh"
RDEPENDS:${PN} = "python3-core python3-json python3-asyncio python3-dbus-next"
SYSTEMD_SERVICE:${PN} = "vmctl-power.service"
do_install() {
    install -Dm755 ${UNPACKDIR}/vm-bmc-virsh ${D}${libexecdir}/vm-bmc-virsh
    install -Dm755 ${UNPACKDIR}/power.py ${D}${libexecdir}/vmctl-power
    install -Dm644 ${UNPACKDIR}/vmctl-power.service ${D}${systemd_system_unitdir}/vmctl-power.service
    install -Dm644 ${UNPACKDIR}/vmctl-power.conf ${D}${datadir}/dbus-1/system.d/vmctl-power.conf
    install -Dm644 ${UNPACKDIR}/require-target.conf ${D}${systemd_system_unitdir}/bmcweb.service.d/require-target.conf
}

FILES:${PN} += "${systemd_system_unitdir}/bmcweb.service.d ${datadir}/dbus-1/system.d/vmctl-power.conf"
