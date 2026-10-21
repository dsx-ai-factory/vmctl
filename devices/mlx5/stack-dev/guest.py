#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Configure only the disposable mlx5 stack-development guests."""
import argparse
import importlib.util
import json
import pathlib
import subprocess

ROOT = pathlib.Path('/var/lib/mlx5-stack-dev')
NS = 'mlx5-dev'


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def ip(*args):
    return run('ip', *args)


def ns(*args):
    return run('ip', 'netns', 'exec', NS, *args)


def pfs():
    return sorted(p for p in pathlib.Path('/sys/bus/pci/devices').iterdir()
                  if (p/'vendor').read_text().strip() == '0x15b3'
                  and (p/'device').read_text().strip() == '0xa2dc')


def native_port(pf, port):
    run('udevadm', 'settle', '--timeout=30')
    matches = []
    for p in pathlib.Path('/sys/class/net').iterdir():
        parent = (p/'device').resolve()
        if pf.resolve() not in parent.parents and parent != pf.resolve():
            continue
        if (p/'phys_port_name').read_text().strip() == port:
            matches.append(p.name)
    if len(matches) != 1:
        raise RuntimeError(f'Expected one {port} under {pf.name}, found {matches}')
    return matches[0]


def unmanaged(names):
    path = pathlib.Path('/etc/systemd/network/00-mlx5-dev.network')
    path.write_text('[Match]\nName='+' '.join(names)+'\n\n[Link]\nUnmanaged=yes\n')
    run('networkctl', 'reload')
    for name in names:
        run('networkctl', 'reconfigure', name)


def forwarding(namespace=False):
    command = ns if namespace else run
    command('sysctl', '-w', 'net.ipv4.ip_forward=1')
    # Set every existing interface as well as defaults; all=0 alone is insufficient.
    code = "from pathlib import Path\nfor p in Path('/proc/sys/net/ipv4/conf').glob('*/rp_filter'): p.write_text('0')"
    command('python3', '-c', code)


def server(address, port):
    unit = f'mlx5-dev-iperf-{port}.service'
    pathlib.Path('/etc/systemd/system', unit).write_text(
        '[Unit]\nDescription=mlx5 development throughput endpoint\nAfter=network.target\n'
        '[Service]\nExecStart=/usr/bin/iperf3 -s -B '+address+' -p '+str(port)+'\n')
    run('systemctl', 'daemon-reload')
    run('systemctl', 'start', unit)


def configure_host(index):
    devices = pfs()
    if len(devices) != 1:
        raise RuntimeError('Expected one host PF')
    net = list((devices[0]/'net').iterdir())
    if len(net) != 1:
        raise RuntimeError('Expected one host netdev')
    name = net[0].name
    unmanaged([name])
    ip('link', 'set', name, 'mtu', '9100', 'up')
    ip('address', 'add', f'10.80.{index}.2/24', 'dev', name)
    for dest in ('10.80.0.0/16', '10.83.0.1/32'):
        ip('route', 'replace', dest, 'via', f'10.80.{index}.1', 'dev', name)
    server(f'10.80.{index}.2', 5201)


def configure_tor(pairs=2):
    links = json.loads(ip('-j', 'link'))
    names = {}
    for index in range(1, pairs+1):
        for side in (1, 2):
            mac = f'02:00:00:55:0{index}:0{side}'
            matches = [x['ifname'] for x in links if x.get('address') == mac]
            if len(matches) != 1:
                raise RuntimeError(f'Expected ToR interface with MAC {mac}')
            names[index, side] = matches[0]
    unmanaged(list(names.values()))
    for (index, side), name in names.items():
        ip('link', 'set', name, 'mtu', '9100', 'up')
        ip('address', 'add', f'10.{80+side}.{index}.1/30', 'dev', name)
    ip('address', 'add', '10.83.0.1/32', 'dev', 'lo')
    forwarding()
    set_routes('tor', 0, 'symmetric', pairs)
    for port in range(5201, 5201+pairs):
        server('10.83.0.1', port)


def configure_dpu(index, count):
    devices = pfs()
    if len(devices) != 2:
        raise RuntimeError(f'Expected two DPU PCI functions, found {devices}')
    pathlib.Path('/etc/modprobe.d/mlx5-dev.conf').write_text('blacklist mlx5_ib\n')
    if pathlib.Path('/sys/module/mlx5_ib').exists():
        run('rmmod', 'mlx5_ib')
    for pf in devices:
        # New kernels may default to HMFS; this fixture uses DMFS software OVS.
        run('devlink', 'dev', 'param', 'set', 'pci/'+pf.name,
            'name', 'flow_steering_mode', 'value', 'dmfs', 'cmode', 'runtime')
        run('devlink', 'dev', 'eswitch', 'set', 'pci/'+pf.name, 'mode', 'switchdev')
    uplinks = [native_port(p, 'p0') for p in devices]
    hostrep = native_port(devices[0], 'c1pf0')
    unmanaged(uplinks+[hostrep])
    (ROOT/'physical.json').write_text(json.dumps({'hostrep': hostrep, 'uplinks': uplinks}))
    spec = importlib.util.spec_from_file_location('sf', '/tmp/mlx5-dev-sf.py')
    sf = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(sf)
    ip('netns', 'add', NS)
    ip('-n', NS, 'link', 'set', 'lo', 'up')
    run('ovs-vsctl', 'set', 'Open_vSwitch', '.', 'other_config:hw-offload=false')
    allocated = []
    for number in range(1, count+1):
        port = sf.add_sf('pci/'+devices[0].name, number)
        net, rep = sf.activate(port, number)
        run('udevadm', 'settle', '--timeout=30')
        # Discovery may precede udev's final rename.
        net = next(sf.sf_aux(number).glob('net/*')).name
        rep = sf.ports()[port]['netdev']
        run('ethtool', '-L', net, 'combined', '1')
        ip('link', 'set', rep, 'mtu', '9100', 'up')
        allocated.append({'number': number, 'port': port, 'net': net, 'representor': rep})
        if number <= 3:
            ip('link', 'set', net, 'netns', NS)
            name = ['host', 'uplink-a', 'uplink-b'][number-1]
            ip('-n', NS, 'link', 'set', net, 'name', name)
            ip('-n', NS, 'link', 'set', name, 'mtu', '9100', 'up')
            address = f'10.80.{index}.1/24' if number == 1 else f'10.{79+number}.{index}.2/30'
            ip('-n', NS, 'address', 'add', address, 'dev', name)
            ns('ethtool', '-K', name, 'tso', 'on', 'gso', 'on', 'gro', 'off')
            bridge = 'dev-'+name
            run('ovs-vsctl', 'add-br', bridge)
            physical = ([hostrep]+uplinks)[number-1]
            for member in (rep, physical):
                run('ovs-vsctl', 'add-port', bridge, member)
                ip('link', 'set', member, 'mtu', '9100', 'up')
            ip('link', 'set', bridge, 'up')
        else:
            ip('link', 'set', net, 'mtu', '9100', 'up')
        print(f'SF {number}/{count} ready', flush=True)
    (ROOT/'sfs.json').write_text(json.dumps(allocated, indent=2))
    forwarding(True)
    set_routes('dpu', index, 'symmetric')


def set_routes(role, index, mode, pairs=2):
    # Forward traffic always uses A; asymmetric mode changes only ToR return paths.
    if role == 'dpu':
        ns('ip', 'route', 'replace', 'default', 'via', f'10.81.{index}.1', 'dev', 'uplink-a')
    elif role == 'tor':
        subnet = 82 if mode == 'asymmetric' else 81
        for pair in range(1, pairs+1):
            ip('route', 'replace', f'10.80.{pair}.0/24', 'via', f'10.{subnet}.{pair}.2')
    else:
        raise ValueError('Routing mode applies only to DPU and ToR')


def set_path(role, path):
    # Simple profile only: same endpoints and uplink, with or without the SF router.
    if role == 'dpu':
        physical = json.loads((ROOT/'physical.json').read_text())
        rep = physical['hostrep']
        current = run('ovs-vsctl', 'port-to-br', rep)
        if current not in ('dev-host', 'dev-uplink-a'):
            raise RuntimeError(f'Unexpected host representor bridge: {current}')
        target = 'dev-host' if path == 'router' else 'dev-uplink-a'
        sfs = json.loads((ROOT/'sfs.json').read_text())
        sf_rep = next(s['representor'] for s in sfs if s['number'] == 2)
        if path == 'bypass':
            # An attached SF could answer ARP for its namespace's host-side IP.
            run('ovs-vsctl', '--if-exists', 'del-port', 'dev-uplink-a', sf_rep)
        if current != target:
            run('ovs-vsctl', 'del-port', current, rep, '--', 'add-port', target, rep)
        if path == 'router':
            run('ovs-vsctl', '--may-exist', 'add-port', 'dev-uplink-a', sf_rep)
    elif role == 'tor':
        links = json.loads(ip('-j', 'link'))
        matches = [p['ifname'] for p in links if p.get('address') == '02:00:00:55:01:01']
        if len(matches) != 1:
            raise RuntimeError('Expected one ToR A interface')
        interface = matches[0]
        if path == 'bypass':
            ip('address', 'replace', '10.80.1.1/24', 'dev', interface)
            ip('route', 'replace', '10.80.1.0/24', 'dev', interface, 'src', '10.80.1.1')
        else:
            addresses = json.loads(ip('-j', 'address', 'show', 'dev', interface))[0]['addr_info']
            if any(a.get('local') == '10.80.1.1' for a in addresses):
                ip('address', 'del', '10.80.1.1/24', 'dev', interface)
            set_routes('tor', 0, 'symmetric', 1)
    elif role == 'host':
        ip('neigh', 'flush', 'to', '10.80.1.1')
    else:
        raise ValueError('Unknown path role')


def main():
    p = argparse.ArgumentParser()
    p.add_argument('action', choices=['configure', 'route', 'path'])
    p.add_argument('role', choices=['host', 'dpu', 'tor'])
    p.add_argument('--index', type=int, choices=[0, 1, 2], default=0)
    p.add_argument('--sf-count', type=int, default=3)
    p.add_argument('--path', choices=['router', 'bypass'], default='router')
    p.add_argument('--pairs', type=int, choices=[1, 2], default=2)
    p.add_argument('--mode', choices=['symmetric', 'asymmetric'], default='symmetric')
    a = p.parse_args()
    if not 3 <= a.sf_count <= 63:
        p.error('SF count must be between 3 and 63')
    if a.role != 'tor' and a.index == 0:
        p.error('Host and DPU require index 1 or 2')
    ROOT.mkdir(exist_ok=True)
    if a.action == 'path':
        set_path(a.role, a.path)
    elif a.action == 'route':
        set_routes(a.role, a.index, a.mode, a.pairs)
    else:
        marker = ROOT/'configured'
        if marker.exists():
            raise RuntimeError('Guest already configured; use down/up to rebuild')
        if a.role == 'host': configure_host(a.index)
        elif a.role == 'tor': configure_tor(a.pairs)
        else: configure_dpu(a.index, a.sf_count)
        marker.write_text(a.role+'\n')


if __name__ == '__main__':
    main()
