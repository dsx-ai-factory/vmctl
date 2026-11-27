# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
SUMMARY = "Set up Redfish access and vmctl SSH over vsock"
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/MIT;md5=0835ade698e0bcf8506ecda2f7b4f302"
inherit systemd
SRC_URI = "file://seed.py file://vmctl-seed.service file://vsock.conf file://hpe_proliant_dl380a_gen11.json"
RDEPENDS:${PN} = "openssh-sshd python3-pyyaml python3-json python3-shell shadow"
SYSTEMD_SERVICE:${PN} = "vmctl-seed.service"
do_install() {
    install -Dm644 ${UNPACKDIR}/hpe_proliant_dl380a_gen11.json ${D}${datadir}/vmctl/profiles/hpe_proliant_dl380a_gen11.json
    install -Dm755 ${UNPACKDIR}/seed.py ${D}${libexecdir}/vmctl-seed
    install -Dm644 ${UNPACKDIR}/vmctl-seed.service ${D}${systemd_system_unitdir}/vmctl-seed.service
    install -Dm644 ${UNPACKDIR}/vsock.conf ${D}${systemd_system_unitdir}/sshd.socket.d/vsock.conf
}
FILES:${PN} += "${systemd_system_unitdir}/sshd.socket.d ${datadir}/vmctl/profiles/hpe_proliant_dl380a_gen11.json"
