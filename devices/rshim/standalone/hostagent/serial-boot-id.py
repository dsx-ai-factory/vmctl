#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Read the installed DPU boot ID through the fixture's real RShim login."""
import os
import re
import select
import shlex
import sys
import time
import uuid


def main():
    wait_cloud_init = '--wait-cloud-init' in sys.argv[1:]
    check_bootstrap = '--check-bootstrap' in sys.argv[1:]
    deadline = time.monotonic() + 180
    transcript = bytearray()
    offset = 0
    fd = os.open('/dev/rshim0/console', os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)

    def send(text):
        data = text.encode()
        while data:
            if time.monotonic() >= deadline:
                raise TimeoutError('RShim console write deadline')
            if select.select([], [fd], [], 1)[1]:
                try:
                    count = os.write(fd, data)
                except BlockingIOError:
                    continue
                if count <= 0:
                    raise OSError('RShim console write made no progress')
                data = data[count:]

    def expect(pattern):
        nonlocal offset
        while time.monotonic() < deadline:
            match = re.search(pattern, transcript[offset:])
            if match:
                offset += match.end()
                return match
            if select.select([fd], [], [], 1)[0]:
                try:
                    data = os.read(fd, 65536)
                except BlockingIOError:
                    continue
                if not data:
                    raise EOFError('RShim console closed')
                transcript.extend(data)
        raise TimeoutError(f'RShim console missing {pattern!r}')

    try:
        send('\r')
        expect(rb'login: ')
        send('rshimdebug\n')
        expect(rb'Password: ')
        send('rshim-disposable-test\n')
        expect(rb'\$ ')
        # A nonce and split printf marker prevent terminal echo or stale UART
        # output from being accepted as evidence of this command's result.
        nonce = uuid.uuid4().hex
        if check_bootstrap:
            preparation = '''set -eu
cloud-init schema --config-file /var/lib/cloud/seed/nocloud-net/user-data
for unit in bootstrap-dpf.service kubeadm-join.service netplan-apply.service vfmac.service; do
  systemctl is-enabled --quiet "$unit"
done
test -x /opt/dpf/configure-sfs.sh
test -x /opt/dpf/join_k8s_cluster.sh
test "$(systemctl show bootstrap-dpf.service --property=ActiveState --value)" != failed
'''
            send('sudo -n timeout 30 sh -c ' + shlex.quote(preparation)
                 + "; printf '\\nRSHIM_PREP_%s_%s\\n' " + nonce + ' "$?"\n')
            status = expect(rb'[\r\n]RSHIM_PREP_' + nonce.encode() + rb'_(\d+)[\r\n]')
            if status.group(1) != b'0':
                raise RuntimeError('installed DPU bootstrap is not configured; exit code: '
                                   + status.group(1).decode())
        if wait_cloud_init:
            # Bound the guest wait so a stalled service still leaves time to
            # collect useful diagnostics through this authenticated session.
            send("sudo -n timeout 120 cloud-init status --wait; printf '\\nRSHIM_CLOUD_%s_%s\\n' "
                 + nonce + " \"$?\"\n")
            status = expect(rb'[\r\n]RSHIM_CLOUD_' + nonce.encode() + rb'_(\d+)[\r\n]')
            if status.group(1) != b'0':
                # Keep the detailed guest diagnostic in the private serial
                # evidence before closing this session.
                send("sudo -n cloud-init status --long; "
                     "sudo -n systemctl --no-pager --failed; "
                     "sudo -n systemctl list-jobs --no-pager; "
                     "sudo -n systemctl show bootstrap-dpf.service -p ActiveState -p SubState -p Result; "
                     "sudo -n ip -br address; printf '\\nRSHIM_DETAIL_%s_DONE\\n' "
                     + nonce + "\n")
                expect(rb'[\r\n]RSHIM_DETAIL_' + nonce.encode() + rb'_DONE[\r\n]')
                raise RuntimeError('installed DPU cloud-init did not finish successfully; exit code: '
                                   + status.group(1).decode())
        send("printf '\\nRSHIM_BOOT_%s_%s\\n' " + nonce
             + " \"$(cat /proc/sys/kernel/random/boot_id)\"\n")
        match = expect(rb'[\r\n]RSHIM_BOOT_' + nonce.encode()
                       + rb'_([0-9a-f-]{36})[\r\n]')
        boot_id = str(uuid.UUID(match.group(1).decode()))
        send('exit\n')
        expect(rb'login: ')
        print(boot_id)
    finally:
        os.close(fd)


if __name__ == '__main__':
    main()
