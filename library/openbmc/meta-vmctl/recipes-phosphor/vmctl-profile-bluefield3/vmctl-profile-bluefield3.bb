# SPDX-License-Identifier: MIT
SUMMARY = "BlueField-3 identity for the vmctl OpenBMC guest"
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/MIT;md5=0835ade698e0bcf8506ecda2f7b4f302"
inherit allarch systemd
SYSTEMD_SERVICE:${PN} = "vmctl-dpu-install.service"
SRC_URI = "file://bluefield3.json file://target-firmware.conf file://install.py file://vmctl-dpu-install.service file://vmctl-dpu-install.conf"
S = "${UNPACKDIR}"
do_install() {
    install -Dm755 ${S}/install.py ${D}${libexecdir}/vmctl-dpu-install
    install -Dm644 ${S}/vmctl-dpu-install.service ${D}${systemd_system_unitdir}/vmctl-dpu-install.service
    install -Dm644 ${S}/vmctl-dpu-install.conf ${D}${datadir}/dbus-1/system.d/vmctl-dpu-install.conf
    install -Dm644 ${S}/bluefield3.json ${D}${datadir}/vmctl/profiles/bluefield3.json
    install -Dm644 ${S}/target-firmware.conf ${D}${datadir}/dbus-1/system.d/vmctl-target-firmware.conf
}
FILES:${PN} = "${libexecdir}/vmctl-dpu-install ${systemd_system_unitdir}/vmctl-dpu-install.service ${datadir}/dbus-1/system.d/vmctl-dpu-install.conf ${datadir}/vmctl/profiles ${datadir}/dbus-1/system.d/vmctl-target-firmware.conf"
RDEPENDS:${PN} += "mtools python3-compression python3-threading python3-io python3-json python3-asyncio python3-dbus-next python3-netclient python3-netserver python3-html python3-mime"
