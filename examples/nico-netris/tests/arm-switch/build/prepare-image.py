#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Clean a disposable image builder; refuses an enrolled switch."""
from pathlib import Path
import shutil
import subprocess

if Path('/root/netris-switch-probe.conf').exists():
    raise SystemExit('Refusing to prepare an enrolled switch as an image')
for service in ('netris-arm-agent.timer', 'netris-arm-monitor.service', 'frr.service'):
    subprocess.run(['systemctl', 'stop', service], check=True)
for directory in ('/var/lib/vm-netris-switch', '/opt/netris/etc/nvue'):
    path = Path(directory)
    shutil.rmtree(path)
    path.mkdir(mode=0o700)
Path('/etc/vm-netris-switch.json').unlink(missing_ok=True)
Path('/etc/frr/frr.conf').write_text('frr defaults datacenter\nservice integrated-vtysh-config\n')
subprocess.run(['chown', 'frr:frr', '/etc/frr/frr.conf'], check=True)
Path('/opt/netris/etc/netris.conf').unlink(missing_ok=True)
Path('/opt/netris/etc/netris.conf').symlink_to('/root/netris-switch-probe.conf')
subprocess.run(['cloud-init', 'clean', '--logs'], check=True)
Path('/var/lib/dbus/machine-id').unlink(missing_ok=True)
Path('/etc/machine-id').write_text('')
for key in Path('/etc/ssh').glob('ssh_host_*'):
    key.unlink()
for key in (Path('/home/vm/.ssh/authorized_keys'), Path('/root/.ssh/authorized_keys')):
    key.unlink(missing_ok=True)
Path('/var/log/netris-nv-probe.jsonl').unlink(missing_ok=True)
subprocess.run(['sync'], check=True)
print('Prepared unenrolled ARM switch image')
