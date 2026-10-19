#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Configure management and stable port names on an unenrolled ARM ToR."""
import argparse
import importlib.util
from pathlib import Path
import subprocess

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('demo', HERE / 'run-demo.py')
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


def configure_args(hostname, address):
    if hostname not in ('nico-netris-tor1', 'nico-netris-tor2'):
        raise ValueError('Expected nico-netris-tor1 or nico-netris-tor2')
    number = int(hostname[-1])
    mac = f'52:54:00:6e:0{number}:'
    args = ['/usr/local/sbin/netris-arm-configure', '--hostname', hostname,
            '--loopback', f'10.78.255.{10 + number}/32',
            '--management', mac + '10=' + address]
    for port in range(1, 7 if number == 1 else 4):
        args += ['--port', f'swp{port}={mac}{16 + port:02x}']
    return args


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('machine', 'hostname', 'address', 'public-key', 'known-host'):
        parser.add_argument('--' + name, required=True)
    args = parser.parse_args()
    configure = configure_args(args.hostname, args.address)
    key = Path(args.public_key).read_text().strip()
    if '\n' in key or not key.startswith('ssh-'):
        raise ValueError('Expected one SSH public key')
    demo.wait_shell(args.machine)
    script = '''from pathlib import Path
import subprocess
if Path('/root/netris-switch-probe.conf').exists():
    raise RuntimeError('Refusing to bootstrap an enrolled switch')
subprocess.run(CONFIGURE, check=True, stdout=subprocess.DEVNULL)
subprocess.run(['systemctl', 'stop', 'netris-arm-agent.timer', 'netris-arm-agent.service', 'netris-arm-monitor.service'], check=True)
p = Path('/home/vm/.ssh/authorized_keys')
p.parent.mkdir(mode=0o700, exist_ok=True)
keys = p.read_text().splitlines() if p.exists() else []
if PUBLIC_KEY not in keys:
    p.write_text('\\n'.join(keys + [PUBLIC_KEY]) + '\\n')
p.chmod(0o600)
subprocess.run(['chown', '-R', 'vm:vm', str(p.parent)], check=True)
print(Path('/etc/ssh/ssh_host_ed25519_key.pub').read_text().strip())
'''.replace('CONFIGURE', repr(configure)).replace('PUBLIC_KEY', repr(key))
    result = subprocess.run(['vm', 'shell', args.machine, '--', 'sudo', 'python3', '-'],
                            input=script, text=True, capture_output=True, timeout=180)
    if result.returncode:
        raise RuntimeError('ARM switch management bootstrap failed on ' + args.machine)
    hostkey = result.stdout.strip().splitlines()[-1]
    if not hostkey.startswith('ssh-ed25519 '):
        raise RuntimeError('ARM switch did not return its SSH host key')
    Path(args.known_host).write_text(args.address.split('/')[0] + ' ' + hostkey + '\n')


if __name__ == '__main__':
    main()
