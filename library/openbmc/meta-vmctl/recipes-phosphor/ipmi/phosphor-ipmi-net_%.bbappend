# SPDX-License-Identifier: MIT
# Select the management LAN after the instance has read its board profile.
do_install:append() {
    for unit in service socket; do
        dir=${D}${systemd_system_unitdir}/phosphor-ipmi-net@.$unit.d
        install -d "$dir"
        printf '%s\n' '[Unit]' 'Requires=vmctl-seed.service' 'After=vmctl-seed.service' 'ConditionPathExists=/run/vmctl/ipmi-lan' > "$dir/profile.conf"
    done
    # A normal socket precedes basic.target. Profile selection needs basic.target.
    sock=${D}${systemd_system_unitdir}/phosphor-ipmi-net@.socket
    sed -i 's/WantedBy=sockets.target/WantedBy=multi-user.target/' "$sock"
    printf '%s\n' '[Unit]' 'DefaultDependencies=no' 'Before=shutdown.target' 'Conflicts=shutdown.target' >> "$sock"
}
FILES:${PN}:append = " ${systemd_system_unitdir}/phosphor-ipmi-net@.service.d ${systemd_system_unitdir}/phosphor-ipmi-net@.socket.d"
