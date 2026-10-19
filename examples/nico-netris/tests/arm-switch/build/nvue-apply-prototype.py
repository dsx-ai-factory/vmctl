#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Native Linux projection for the ARM Netris lab.
Supports access VLANs, unnumbered underlay BGP and EVPN. This is a software
switch compatibility layer, not Cumulus or an ASIC implementation.
"""
import argparse, copy, ipaddress, json, os, re, subprocess
from pathlib import Path
STATE = Path('/var/lib/vm-netris-switch')

def run(*a, **kw):
    return subprocess.run(a, check=True, text=True, **kw)

def reconcile_frr(config_changed):
    status = subprocess.run(['systemctl', 'is-active', '--quiet', 'frr'])
    if status.returncode not in (0, 3):
        raise RuntimeError('Cannot determine FRR service state')
    if status.returncode == 3:
        run('systemctl', 'start', 'frr')
    elif config_changed:
        run('systemctl', 'restart', 'frr')
    run('systemctl', 'is-active', '--quiet', 'frr')


def forwarding_enabled(spec, family):
    # Unnumbered routed ports forward transit packets without global addresses.
    return spec.get(family, {}).get('forward', 'on') == 'on'


def name(v):
    if not re.fullmatch('[a-zA-Z0-9_-]+', v):
        raise ValueError('Invalid configuration name')
    return v


def routed_overlay_mtu(interfaces, neighbors):
    transport = min((int(interfaces[p].get('link', {}).get('mtu', 1500))
                     for p in neighbors), default=1500)
    # IPv4 underlay + UDP + VXLAN + inner Ethernet header.
    result = transport - 50
    if result < 576:
        raise ValueError('Underlay MTU is too small for routed VXLAN')
    return result


def render_neighbors(bgp, ports):
    """Translate the observed NVUE unnumbered underlay contract to FRR."""
    lines = []
    af = {'ipv4-unicast': [], 'l2vpn-evpn': []}
    groups = bgp.get('peer-group', {})
    for group, spec in groups.items():
        name(group)
        lines.append(f' neighbor {group} peer-group')
        if spec.get('bfd', {}).get('enable') == 'on':
            lines.append(f' neighbor {group} bfd')
        for family, target in af.items():
            opts = spec.get('address-family', {}).get(family, {})
            if family == 'ipv4-unicast' or opts.get('enable') == 'on':
                target.append(f'  neighbor {group} activate')
            for direction, policy in opts.get('policy', {}).items():
                if policy:
                    route_map = policy.get('route-map')
                    if direction not in ('inbound', 'outbound') or not isinstance(route_map, str):
                        raise ValueError('Unsupported BGP policy: ' + repr(policy))
                    target.append(f"  neighbor {group} route-map {name(route_map)} {'in' if direction == 'inbound' else 'out'}")
    for peer, spec in bgp.get('neighbor', {}).items():
        if peer not in ports or spec.get('type') != 'unnumbered':
            raise ValueError('Only managed switch-port unnumbered BGP neighbors supported')
        remote = spec.get('remote-as')
        if remote not in ('external', 'internal'):
            remote = str(int(remote))
        group = spec.get('peer-group')
        if group not in groups:
            raise ValueError('Unknown neighbor peer group: ' + str(group))
        lines += [f' neighbor {peer} interface remote-as {remote}', f' neighbor {peer} peer-group {name(group)}']
    return lines, af

def normalize_interfaces(raw):
    result = copy.deepcopy(raw)
    def merge(a, b):
        for k, v in b.items():
            if k not in a:
                a[k] = v
            elif isinstance(v, dict) and isinstance(a[k], dict):
                merge(a[k], v)
            elif a[k] != v:
                raise ValueError('Conflicting migrated interface attribute: ' + k)
    for port in list(result):
        if re.fullmatch(r'Ethernet[0-9]+', port):
            target = 'swp' + port[8:]
            if target not in result:
                raise ValueError('Migrated interface has no managed port: ' + port)
            merge(result[target], result.pop(port))
    return result


def prefix_rule(n, seq, rule):
    if rule['action'] not in ('permit', 'deny'):
        raise ValueError('Invalid prefix-list action')
    lines = []
    for prefix, limits in rule['match'].items():
        network = ipaddress.ip_network(prefix)
        line = f"ip prefix-list {name(n)} seq {int(seq)} {rule['action']} {network}"
        for key, keyword in (('min-prefix-len', 'ge'), ('max-prefix-len', 'le')):
            if key in limits:
                value = int(limits[key])
                if not network.prefixlen <= value <= network.max_prefixlen:
                    raise ValueError('Invalid prefix-list length')
                line += f' {keyword} {value}'
        lines.append(line)
    return lines


def route_target(value):
    if not re.fullmatch(r'[0-9]+:[0-9]+', value):
        raise ValueError('Unsupported route target: ' + value)
    asn, local = map(int, value.split(':'))
    if asn > 4294967295 or local > (65535 if asn > 65535 else 4294967295):
        raise ValueError('Route target encoding overflow')
    return value


def evpn_route_policy(bgp):
    result = []
    for direction, path in (('import', 'from-evpn'), ('export', 'to-evpn')):
        for rt in bgp.get('route-' + direction, {}).get(path, {}).get('route-target', {}):
            result.append(f'  route-target {direction} {route_target(rt)}')
    return result


def render_numbered_neighbors(bgp):
    lines, af = [], {'ipv4-unicast': [], 'ipv6-unicast': []}
    for peer, spec in bgp.get('neighbor', {}).items():
        ipaddress.ip_address(peer)
        if spec.get('type') != 'numbered':
            raise ValueError('Tenant peers must be numbered')
        remote = spec['remote-as']
        remote = remote if remote in ('external', 'internal') else str(int(remote))
        lines.append(f' neighbor {peer} remote-as {remote}')
        timers = spec.get('timers', {})
        if 'keepalive' in timers and 'hold' in timers:
            lines.append(f" neighbor {peer} timers {int(timers['keepalive'])} {int(timers['hold'])}")
        if 'connection-retry' in timers:
            lines.append(f" neighbor {peer} timers connect {int(timers['connection-retry'])}")
        for family, opts in spec.get('address-family', {}).items():
            if family not in af:
                raise ValueError('Unsupported numbered BGP address family: ' + family)
            af[family].append(f'  neighbor {peer} activate')
            for direction, policy in opts.get('policy', {}).items():
                if policy:
                    if direction not in ('inbound', 'outbound') or set(policy) != {'route-map'}:
                        raise ValueError('Unsupported numbered BGP policy')
                    af[family].append(f"  neighbor {peer} route-map {name(policy['route-map'])} {'in' if direction == 'inbound' else 'out'}")
            maximum = opts.get('prefix-limits', {}).get('inbound', {}).get('maximum')
            if maximum is not None:
                af[family].append(f'  neighbor {peer} maximum-prefix {int(maximum)}')
            if opts.get('aspath'):
                raise ValueError('Unsupported numbered BGP aspath options')
    return lines, af


def control_plane_rules(vrfs):
    lines = ['flush table inet vm_netris',
             'add chain inet vm_netris input { type filter hook input priority -5; policy accept; }']
    for vrf in vrfs.values():
        for peer, attrs in vrf.get('router', {}).get('bgp', {}).get('neighbor', {}).items():
            if attrs.get('type') == 'numbered':
                addr = ipaddress.ip_address(peer)
                lines.append(f"add rule inet vm_netris input {'ip' if addr.version == 4 else 'ip6'} saddr {addr} tcp dport 179 accept")
    lines += ['add rule inet vm_netris input meta nfproto ipv4 tcp dport 179 drop',
              'add rule inet vm_netris input ip6 saddr fe80::/64 tcp dport 179 accept',
              'add rule inet vm_netris input meta nfproto ipv6 tcp dport 179 drop']
    return '\n'.join(lines) + '\n'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--restore', action='store_true')
    parser.add_argument('--validate-only', action='store_true')
    args = parser.parse_args()
    doc = json.loads((STATE / ('applied.json' if args.restore else 'candidate.json')).read_text())
    if len(doc) != 1 or set(doc[0]) != {'set'}:
        raise ValueError('Only a complete set document is supported')
    c = doc[0]['set']
    interfaces = normalize_interfaces(c.get('interface', {}))
    ports = sorted(n for n in interfaces if re.fullmatch(r'swp[0-9]+', n))
    for n, attrs in interfaces.items():
        if n != 'lo' and n not in ports and (not re.fullmatch('vlan[0-9]+', n) or attrs.get('type') != 'svi'):
            raise ValueError('Only managed switch ports and VLAN SVIs supported')
        for address in attrs.get('ip', {}).get('address', {}):
            ipaddress.ip_interface(address)
        vrf = attrs.get('ip', {}).get('vrf')
        if vrf and vrf not in c.get('vrf', {}):
            raise ValueError('SVI references an unknown VRF: ' + vrf)
    tenant_vrfs = {n: v for n, v in c.get('vrf', {}).items() if n != 'default'}
    for n, v in tenant_vrfs.items():
        if not re.fullmatch('Vrf_[0-9]+', n):
            raise ValueError('Unsupported tenant VRF name')
        for route, attrs in v.get('router', {}).get('static', {}).items():
            ipaddress.ip_network(route)
            for distance, paths in attrs.get('distance', {}).items():
                if set(paths.get('via', {})) != {'blackhole'}:
                    raise ValueError('Only blackhole static routes supported')
    bgp = c.get('vrf', {}).get('default', {}).get('router', {}).get('bgp', {})
    neighbor_lines, af_lines = render_neighbors(bgp, ports)
    l3_mtu = routed_overlay_mtu(interfaces, bgp.get('neighbor', {}))
    domains = c.get('bridge', {}).get('domain', {})
    if set(domains) - {'br_default'}:
        raise ValueError('Only br_default supported')
    vlans = domains.get('br_default', {}).get('vlan', {})
    for vid, attrs in vlans.items():
        if not 1 <= int(vid) <= 4094:
            raise ValueError('Invalid VLAN')
        if attrs.get('vni'):
            if len(attrs['vni']) != 1 or not 1 <= int(next(iter(attrs['vni']))) <= 16777215:
                raise ValueError('Invalid VNI')
    for p in ports:
        membership = interfaces.get(p, {}).get('bridge', {}).get('domain', {}).get('br_default')
        if membership is not None:
            vid = membership.get('untagged', membership.get('access'))
            if vid is None or str(vid) not in vlans or set(membership.get('vlan', {})) != {str(vid)}:
                raise ValueError('Only single untagged VLAN supported')
    asn = int(bgp['autonomous-system'])
    rid = str(ipaddress.IPv4Address(bgp['router-id']))
    lines = ['frr defaults datacenter', 'hostname ' + name(c.get('system', {}).get('hostname', 'arm-switch')), 'service integrated-vtysh-config']
    policy = c.get('router', {}).get('policy', {})
    for n, pl in policy.get('prefix-list', {}).items():
        for seq, r in pl.get('rule', {}).items():
            lines.extend(prefix_rule(n, seq, r))
    for n, cl in policy.get('community-list', {}).items():
        for seq, r in cl.get('rule', {}).items():
            for comm in r['community']:
                if not re.fullmatch('\\d+:\\d+', comm):
                    raise ValueError('Invalid community')
                lines.append(f'bgp community-list standard {name(n)} {r['action']} {comm}')
    for n, rm in policy.get('route-map', {}).items():
        for seq, r in rm.get('rule', {}).items():
            action = next(iter(r['action']))
            assert action in ('permit', 'deny')
            lines.append(f'route-map {name(n)} {action} {int(seq)}')
            match = r.get('match', {})
            setters = r.get('set', {})
            if 'ip-prefix-list' in match:
                lines.append(' match ip address prefix-list ' + name(match['ip-prefix-list']))
            if 'community-list' in match:
                lines.append(' match community ' + name(match['community-list']))
            if 'as-path-prepend' in setters:
                lines.append(' set as-path prepend ' + ' '.join((str(int(x)) for x in setters['as-path-prepend']['as'].split(','))))
            for key in ('local-preference', 'weight'):
                if key in setters:
                    lines.append(f' set {key} {int(setters[key])}')
            if setters.get('origin') == 'incomplete':
                lines.append(' set origin incomplete')
            lines.append('exit')
    for port in bgp.get('neighbor', {}):
        lines += [f'interface {name(port)}', ' ipv6 nd ra-interval 5', ' no ipv6 nd suppress-ra', 'exit']
    lines += [f'router bgp {asn}', f' bgp router-id {rid}', ' bgp bestpath as-path multipath-relax', ' bgp graceful-restart'] + neighbor_lines
    lines += [' address-family ipv4 unicast', '  redistribute connected route-map redistribute'] + af_lines['ipv4-unicast'] + [' exit-address-family']
    lines += [' address-family l2vpn evpn', '  advertise-all-vni'] + af_lines['l2vpn-evpn']
    for vni, spec in c.get('evpn', {}).get('vni', {}).items():
        lines += [f'  vni {int(vni)}']
        if spec.get('route-distinguisher'):
            lines.append('   rd ' + route_target(spec['route-distinguisher']))
        for direction, targets in spec.get('route-target', {}).items():
            if direction not in ('import', 'export'):
                raise ValueError('Unsupported EVPN target direction')
            for target in targets:
                lines.append(f'   route-target {direction} {route_target(target)}')
        lines.append('  exit-vni')
    lines += [' exit-address-family', 'exit']
    for n, v in tenant_vrfs.items():
        vni = int(next(iter(v['evpn']['vni'])))
        lines += [f'vrf {n}', f' vni {vni}', 'exit-vrf']
        b = v['router']['bgp']
        lines += [f'router bgp {int(b['autonomous-system'])} vrf {n}', f' bgp router-id {rid}']
        peer_lines, peer_af = render_numbered_neighbors(b)
        lines += peer_lines
        for af in ('ipv4', 'ipv6'):
            spec = b.get('address-family', {}).get(af + '-unicast', {})
            lines += [f' address-family {af} unicast'] + peer_af[af + '-unicast']
            for prefix in spec.get('network', {}):
                lines.append('  network ' + str(ipaddress.ip_network(prefix)))
            for protocol in spec.get('redistribute', {}):
                if protocol not in ('connected', 'static'):
                    raise ValueError('Unsupported redistribution')
                lines.append('  redistribute ' + protocol)
            lines.append(' exit-address-family')
        lines += [' address-family l2vpn evpn', '  advertise ipv4 unicast', '  advertise ipv6 unicast']
        if b.get('route-distinguisher'):
            lines.append('  rd ' + route_target(b['route-distinguisher']))
        lines += evpn_route_policy(b) + [' exit-address-family', 'exit']
    rendered = '\n'.join(lines) + '\n'
    (STATE / 'frr.conf').write_text(rendered)
    run('vtysh', '-C', '-f', str(STATE / 'frr.conf'), stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if args.validate_only:
        print('Validated native FRR configuration; no forwarding state changed')
        return
    run('modprobe', 'vrf')
    run('sysctl', '-w', 'net.ipv4.ip_forward=1', 'net.ipv6.conf.all.forwarding=1', stdout=subprocess.PIPE)
    current = {x['ifname'] for x in json.loads(subprocess.check_output(['ip', '-j', 'link']))}
    for n, v in tenant_vrfs.items():
        table = 10000 + int(n.split('_')[1])
        vni = int(next(iter(v['evpn']['vni'])))
        br = 'brv' + str(table)
        vx = 'vxv' + str(table)
        if n not in current:
            run('ip', 'link', 'add', n, 'type', 'vrf', 'table', str(table))
        run('ip', 'link', 'set', n, 'up')
        if br not in current:
            run('ip', 'link', 'add', br, 'type', 'bridge')
        run('ip', 'link', 'set', br, 'master', n)
        run('ip', 'link', 'set', br, 'up')
        if vx not in current:
            run('ip', 'link', 'add', vx, 'type', 'vxlan', 'id', str(vni), 'local', rid, 'dstport', '4789', 'nolearning')
        run('ip', 'link', 'set', vx, 'mtu', str(l3_mtu))
        run('ip', 'link', 'set', br, 'mtu', str(l3_mtu))
        run('ip', 'link', 'set', vx, 'master', br)
        run('ip', 'link', 'set', vx, 'up')
        for route, attrs in v.get('router', {}).get('static', {}).items():
            for distance in attrs.get('distance', {}):
                run('ip', 'route', 'replace', 'blackhole', route, 'table', str(table), 'metric', str(int(distance)))
    for addr in interfaces.get('lo', {}).get('ip', {}).get('address', {}):
        addr = str(ipaddress.ip_interface(addr))
        run('ip', 'address', 'replace', addr, 'dev', 'lo')
    links = {x['ifname']: x for x in json.loads(subprocess.check_output(['ip', '-j', 'link']))}
    if 'br_default' not in links:
        run('ip', 'link', 'add', 'br_default', 'type', 'bridge', 'vlan_filtering', '1', 'vlan_default_pvid', '0')
    run('ip', 'link', 'set', 'br_default', 'up')
    for p in ports:
        attrs = interfaces.get(p, {})
        run('ip', 'link', 'set', p, 'nomaster')
        link = attrs.get('link', {})
        mtu = int(link.get('mtu', 1500))
        run('ip', 'link', 'set', p, 'mtu', str(mtu))
        state = link.get('state', {'up': {}})
        run('ip', 'link', 'set', p, 'down' if 'down' in state else 'up')
        membership = attrs.get('bridge', {}).get('domain', {}).get('br_default')
        if membership is not None:
            access = membership.get('untagged', membership.get('access'))
            if access is None:
                raise ValueError('Only access mode is implemented')
            vid = str(int(access))
            assert vid in vlans
            run('ip', 'link', 'set', p, 'master', 'br_default')
            run('bridge', 'vlan', 'add', 'dev', p, 'vid', vid, 'pvid', 'untagged')
    for vid in vlans:
        run('bridge', 'vlan', 'add', 'dev', 'br_default', 'vid', str(int(vid)), 'self')
    for n, attrs in interfaces.items():
        if n not in ports and attrs.get('type') != 'svi':
            continue
        if attrs.get('bridge', {}).get('domain'):
            if attrs.get('ip', {}).get('address'):
                raise ValueError('Bridged ports cannot carry routed addresses')
            continue
        if n not in links:
            run('ip', 'link', 'add', 'link', 'br_default', 'name', n, 'type', 'vlan', 'id', str(int(attrs['vlan'])))
        spec = attrs.get('ip', {})
        if attrs.get('type') == 'svi':
            run('ip', 'link', 'set', n, 'mtu', str(int(attrs.get('link', {}).get('mtu', l3_mtu))))
        if spec.get('vrf'):
            run('ip', 'link', 'set', n, 'master', name(spec['vrf']))
        else:
            run('ip', 'link', 'set', n, 'nomaster')
        wanted_addresses = {str(ipaddress.ip_interface(x)) for x in spec.get('address', {})}
        addresses = json.loads(subprocess.check_output(['ip', '-j', 'address', 'show', 'dev', n]))
        for entry in addresses[0].get('addr_info', []):
            old_address = f"{entry['local']}/{entry['prefixlen']}"
            if entry['scope'] == 'global' and old_address not in wanted_addresses:
                run('ip', 'address', 'del', old_address, 'dev', n)
        for address in wanted_addresses:
            run('ip', 'address', 'replace', address, 'dev', n)
        run('ip', 'link', 'set', n, 'up')
        for family in ('ipv4', 'ipv6'):
            enabled = forwarding_enabled(spec, family)
            run('sysctl', '-w', f'net.{family}.conf.{n}.forwarding={int(enabled)}', stdout=subprocess.PIPE)
    for n in links:
        if re.fullmatch('vlan[0-9]+', n) and n not in interfaces:
            run('ip', 'link', 'del', n)
    existing = {n for n in links if n.startswith('vxprobe')}
    wanted = set()
    for vid, attrs in vlans.items():
        vnis = attrs.get('vni')
        if not vnis:
            continue
        vni = int(next(iter(vnis)))
        dev = 'vxprobe' + str(int(vid))
        wanted.add(dev)
        if dev not in links:
            run('ip', 'link', 'add', dev, 'type', 'vxlan', 'id', str(int(vni)), 'local', rid, 'dstport', '4789', 'nolearning')
        run('ip', 'link', 'set', dev, 'mtu', str(l3_mtu))
        run('ip', 'link', 'set', dev, 'master', 'br_default')
        run('ip', 'link', 'set', dev, 'up')
        run('bridge', 'vlan', 'add', 'dev', dev, 'vid', str(int(vid)), 'pvid', 'untagged')
        run('bridge', 'link', 'set', 'dev', dev, 'neigh_suppress', 'on')
    for dev in existing - wanted:
        run('ip', 'link', 'del', dev)
    config_path = Path('/etc/frr/frr.conf')
    config_changed = not config_path.exists() or config_path.read_text() != rendered
    config_path.write_text(rendered)
    os.chmod('/etc/frr/frr.conf', 416)
    run('chown', 'frr:frr', '/etc/frr/frr.conf')
    daemons = Path('/etc/frr/daemons')
    daemons.write_text(daemons.read_text().replace('bgpd=no', 'bgpd=yes').replace('bfdd=no', 'bfdd=yes'))
    reconcile_frr(config_changed)
    run('nft', 'add', 'table', 'inet', 'vm_netris')
    rules = control_plane_rules(c.get('vrf', {}))
    run('nft', '-f', '-', input=rules)
    staged = STATE / 'applied.json.new'
    staged.write_text(json.dumps(doc, indent=2))
    staged.replace(STATE / 'applied.json')
    print('Applied native Linux switching and FRR configuration')
if __name__ == '__main__':
    main()
