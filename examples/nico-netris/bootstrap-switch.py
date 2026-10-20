#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Bootstrap a disposable EOS guest through the installed vm serial console."""
import argparse
import os
from pathlib import Path
import re
import selectors
import subprocess
import time


class Console:
    def __init__(self, machine):
        self.process = subprocess.Popen(['vm', 'machine', 'console', machine],
                                        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                        stderr=subprocess.STDOUT)
        self.selector = selectors.DefaultSelector()
        self.selector.register(self.process.stdout, selectors.EVENT_READ)
        self.buffer = ''

    def send(self, line):
        self.process.stdin.write((line + '\r').encode())
        self.process.stdin.flush()

    def expect(self, pattern, timeout=120):
        deadline = time.monotonic() + timeout
        while True:
            match = re.search(pattern, self.buffer, re.MULTILINE)
            if match:
                output = self.buffer[:match.end()]
                self.buffer = self.buffer[match.end():]
                return output
            if time.monotonic() >= deadline:
                raise RuntimeError('EOS console timed out waiting for ' + pattern)
            for key, _ in self.selector.select(min(2, max(0, deadline - time.monotonic()))):
                data = os.read(key.fileobj.fileno(), 65536)
                if not data:
                    raise RuntimeError('EOS console disconnected unexpectedly')
                self.buffer = (self.buffer + data.decode(errors='replace').replace('\r', ''))[-131072:]

    def command(self, line, timeout=120):
        self.send(line)
        output = self.expect(r'^\S+[#>]\s*$', timeout)
        if re.search(r'^% (?:Invalid|Error|Incomplete|Ambiguous)', output, re.MULTILINE):
            raise RuntimeError('EOS rejected bootstrap command: ' + line.split()[0])
        return output

    def close(self):
        self.selector.close()
        self.process.terminate()
        try:
            self.process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait(timeout=10)
        self.process.stdin.close()
        self.process.stdout.close()


def known_hosts(output, address):
    keys = re.findall(r'^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(?:256|384|521)) '
                      r'([A-Za-z0-9+/=]+)(?: [^\n]*)?$', output, re.MULTILINE)
    if not keys:
        errors = [line for line in output.splitlines() if line.startswith('cat: ')]
        raise RuntimeError('EOS returned no SSH host public key from show management ssh hostkey' +
                           (': ' + '; '.join(errors) if errors else ''))
    by_type = {}
    for kind, key in keys:
        if kind in by_type and by_type[kind] != key:
            raise RuntimeError('EOS returned conflicting SSH host keys of type ' + kind)
        by_type[kind] = key
    return ''.join(f'{address} {kind} {key}\n' for kind, key in by_type.items())


def bootstrap(machine, hostname, address, controller, public_key, oob=False):
    if not re.fullmatch(r'[a-zA-Z0-9-]+', hostname):
        raise ValueError('Invalid EOS hostname')
    import ipaddress
    ipaddress.IPv4Interface(address)
    ipaddress.IPv4Address(controller)
    if not re.fullmatch(r'ssh-ed25519 [A-Za-z0-9+/=]+(?: [^\r\n]+)?', public_key):
        raise ValueError('Expected one Ed25519 public key')
    console = Console(machine)
    try:
        console.send('')
        console.expect(r'login:\s*$', 900)
        console.send('admin')
        console.expect(r'^\S+>\s*$', 120)
        console.command('enable')
        output = console.command('show zerotouch')
        if 'disabled' not in output.lower():
            print('[switch] disabling EOS ZTP and waiting for reboot', flush=True)
            console.send('zerotouch disable')
            console.expect(r'login:\s*$', 900)
            console.send('admin')
            console.expect(r'^\S+>\s*$', 120)
            console.command('enable')
        commands = ['configure terminal', 'hostname ' + hostname,
                    'username admin privilege 15 role network-admin',
                    'aaa authorization exec default local',
                    'username admin ssh-key ' + public_key,
                    'interface Vlan1' if oob else 'interface Management1', 'ip address ' + address, 'no shutdown',
                    'exit', 'ip host netris.nico-netris.test ' + controller,
                    'end', 'write memory']
        if oob:
            # Keep the bootstrap L2 path independent of controller enrollment.
            commands = commands[:-2]
            for port in range(1, 9):
                commands += [f'interface Ethernet{port}', 'switchport',
                             'switchport mode access', 'switchport access vlan 1',
                             'no shutdown', 'exit']
            commands += ['end', 'write memory']
        for line in commands:
            console.command(line)
        output = console.command('show management ssh hostkey rsa public')
        try:
            result = known_hosts(output, address.split('/')[0])
        except RuntimeError as error:
            # This command contains only the public host key, never enrollment credentials.
            directory = Path(__file__).resolve().parent / 'output'
            directory.mkdir(exist_ok=True)
            evidence = directory / f'eos-public-host-key-{os.getpid()}.log'
            fd = os.open(evidence, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(fd, 'w') as log:
                log.write(output)
            raise RuntimeError(f'{error}; public-key response saved to {evidence}') from None
        console.command('disable')
        console.send('exit')
        console.expect(r'login:\s*$', 120)
        return result
    finally:
        console.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--machine', required=True)
    parser.add_argument('--hostname', required=True)
    parser.add_argument('--address', required=True)
    parser.add_argument('--controller', default='192.168.50.2')
    parser.add_argument('--public-key', type=Path, required=True)
    parser.add_argument('--known-host', type=Path, required=True)
    parser.add_argument('--oob', action='store_true', help='Bootstrap eight OOB access ports on VLAN 1')
    args = parser.parse_args()
    key = bootstrap(args.machine, args.hostname, args.address, args.controller,
                    args.public_key.read_text().strip(), oob=args.oob)
    args.known_host.write_text(key)
    print('[switch] management configured; SSH host key verified through console', flush=True)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.TimeoutExpired) as error:
        import sys
        print(f'Switch qualification failed: {error}', file=sys.stderr)
        sys.exit(1)
