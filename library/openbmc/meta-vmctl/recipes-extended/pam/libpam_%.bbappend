# SPDX-License-Identifier: MIT
# This virtual board has no IPMI password store.
do_install:append() {
    sed -i -e '/pam_ipmicheck.so/d' -e '/pam_ipmisave.so/d' \
        -e '/pam_unix.so/s/success=ok/success=1/' \
        ${D}${sysconfdir}/pam.d/common-password
}
