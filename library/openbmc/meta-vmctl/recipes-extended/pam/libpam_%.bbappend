# SPDX-License-Identifier: MIT
# Keep the upstream IPMI stack available for boards with a management LAN.
do_install:append() {
    dir=${D}${datadir}/vmctl
    install -d "$dir"
    install -m644 ${D}${sysconfdir}/pam.d/common-password "$dir/password-ipmi"
    sed -e '/pam_ipmicheck.so/d' -e '/pam_ipmisave.so/d' \
        -e '/pam_unix.so/s/success=ok/success=1/' \
        "$dir/password-ipmi" > "$dir/password-local"
    ln -sf ${datadir}/vmctl/password-local ${D}${sysconfdir}/pam.d/common-password
}
FILES:${PN}:append = " ${datadir}/vmctl/password-*"
