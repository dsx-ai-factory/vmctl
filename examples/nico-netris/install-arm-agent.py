#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run inside the controller: enroll the preinstalled agent over verified SSH."""
import argparse
import configparser
import io
import json
from pathlib import Path
import shlex
import subprocess


def configuration(command, switch):
    words = shlex.split(command)
    values = words[words.index('--') + 1:]
    if len(values) % 2:
        raise ValueError('Malformed switch enrollment arguments')
    options = dict(zip(values[::2], values[1::2]))
    if options.get('--hostname') != 'nico-netris-' + switch or not options.get('--auth'):
        raise ValueError('Enrollment identity or authentication missing')
    config = configparser.ConfigParser(interpolation=None)
    config['general'] = dict(mode='production', dir='/opt/netris', tmpdir='/run', nos='cumulus', api='grpc')
    config['grpc'] = dict(auth_key=options['--auth'], address='192.168.50.2', port='50051',
                          timeout='10', tls='yes', tls_cert='/opt/netris/cert/service.pem',
                          tls_skip_verify='no', tls_common_name='xcloudnetworks.com')
    config['telescope'] = dict(log_level='info', auth_key=options['--auth'],
                               server_address='192.168.50.2', server_port='3033')
    output = io.StringIO()
    config.write(output)
    return output.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--switch', choices=('tor1', 'tor2'), required=True)
    parser.add_argument('--management', required=True)
    parser.add_argument('--loopback', required=True)
    args = parser.parse_args()
    state = Path('/var/lib/netris-enrollment')
    response = json.loads((state / (args.switch + '-install.json')).read_text())
    content = configuration(response['data'], args.switch)
    script = '''import os
from pathlib import Path
import subprocess
os.umask(0o077)
p = Path('/root/netris-switch-probe.conf')
p.write_text(CONTENT)
p.chmod(0o600)
subprocess.run(['systemctl', 'enable', '--now', 'netris-arm-monitor.service', 'netris-arm-agent.timer'], check=True)
subprocess.run(['systemctl', 'restart', '--no-block', 'netris-arm-agent.service'], check=True)
'''.replace('CONTENT', repr(content))
    ssh = ['ssh', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes',
           '-o', 'UserKnownHostsFile=' + str(state / 'known_hosts'), '-o', 'ConnectTimeout=30',
           '-i', str(state / 'switch-key'), 'vm@' + args.management, 'sudo python3 -']
    result = subprocess.run(ssh, input=script, text=True, capture_output=True, timeout=300)
    if result.returncode:
        raise RuntimeError('ARM agent enrollment failed; inspect the switch service journal')
    print('ARM switch agent enrollment started: ' + args.switch)


if __name__ == '__main__':
    main()
