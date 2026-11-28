# SPDX-License-Identifier: MIT
# Each BMC initializes its own key. PAM creates the store on first password set.
do_install:append() {
    rm -f ${D}${sysconfdir}/key_file ${D}${sysconfdir}/ipmi_pass
}
