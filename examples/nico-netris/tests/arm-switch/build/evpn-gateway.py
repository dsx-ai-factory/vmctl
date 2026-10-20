#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Reconcile NICo service reachability from remote EVPN type-5 advertisements.

Imported from examples/nico-local/fabric/build/evpn-gateway.py; adapted for
the Netris service VRF and ARM switch port layout.

FRR owns prefixes, router MACs, VTEPs, neighbors and FDB entries. This service
creates the Linux L3VNI contexts that FRR cannot instantiate itself. The lab
uses non-overlapping IPv4 prefixes; ambiguity is rejected before mutation.
"""
import fcntl
import ipaddress
import json
import logging
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import time

STATE = Path('/run/netris-evpn-gateway/state.json')
VTEP = None
# HBN shares the VTEP neighbor across imported service routes. Every L3VNI
# on this VTEP must therefore advertise the same router MAC.
ROUTER_MAC = None
ASN = None
SERVICE_VRF = 'Vrf_1'
GRACE = 60


def paths(value):
    if isinstance(value, list):
        for item in value:
            yield from paths(item)
    elif isinstance(value, dict):
        yield value
    else:
        raise ValueError('invalid FRR path list')


def discover(rib):
    if not isinstance(rib, dict):
        raise ValueError('expected FRR EVPN RIB object')
    result = {}
    import_candidates = {}
    for rd in rib.values():
        if not isinstance(rd, dict):
            continue
        for route in rd.values():
            if not isinstance(route, dict) or route.get('routeType') != 5:
                continue
            for path in paths(route.get('paths', [])):
                if not path.get('valid') or not re.fullmatch(r'swp[1-4]', path.get('peer', {}).get('interface', '')):
                    continue
                targets = re.findall(r'\bRT:(\d+:\d+)\b', path.get('extendedCommunity', {}).get('string', ''))
                roles = [rt for rt in targets if rt.split(':')[1] in ('50400', '50200')]
                if not roles:
                    continue
                if len(roles) != 1:
                    raise ValueError('ambiguous NICo route role')
                vni = int(path['vni'])
                if not 1 <= vni <= 16777215:
                    raise ValueError('invalid advertised L3VNI')
                network = ipaddress.ip_network(f"{route['ip']}/{route['ipLen']}")
                if network.version != 4:
                    continue
                # A tenant-specific RT prevents importing every tenant sharing
                # NICo's global :50200 service-return policy community.
                specific = [rt for rt in targets if rt not in roles and int(rt.split(':')[1]) == vni]
                if roles[0].endswith(':50200') and not specific:
                    raise ValueError(f'tenant VNI {vni} lacks an unambiguous VNI-specific route target')
                # RT communities are an unordered set. Different peers may
                # add auto-derived RTs while sharing the explicit VNI target.
                candidates = set(specific or [roles[0]])
                key = str(vni)
                service_rt = roles[0].split(':')[0] + ':50100'
                entry = result.setdefault(key, {'service_rt': service_rt, 'prefixes': []})
                common = import_candidates.setdefault(key, candidates.copy())
                common.intersection_update(candidates)
                if not common or entry['service_rt'] != service_rt:
                    raise ValueError(f'inconsistent route targets for VNI {vni}')
                entry['prefixes'].append(str(network))
    if len(result) > 64:
        raise ValueError('more than 64 service-connected VNIs in this lab')
    for key, entry in result.items():
        entry['import_rt'] = min(import_candidates[key])
        entry['prefixes'] = sorted(set(entry['prefixes']), key=ipaddress.ip_network)
    validate_prefixes(result)
    return result


def validate_prefixes(contexts):
    seen = []
    for vni, entry in contexts.items():
        for prefix in entry['prefixes']:
            network = ipaddress.ip_network(prefix)
            if any(other_vni != vni and network.overlaps(other) for other_vni, other in seen):
                raise ValueError('overlapping tenant prefixes require an isolated or translated service return path')
            seen.append((vni, network))


def retain_missing(desired, previous, now):
    result = json.loads(json.dumps(desired))
    for vni, entry in previous.items():
        if vni in result:
            continue
        since = entry.get('missing_since', now)
        if now - since < GRACE:
            result[vni] = dict(entry, missing_since=since)
    validate_prefixes(result)
    return result


def names(vni):
    return f'nvr{vni}', f'nbr{vni}', f'nvx{vni}'


def command_detail(command, stdout='', stderr='', status=None):
    lines = ['  command: ' + (command if isinstance(command, str) else shlex.join(command))]
    if status is not None:
        lines.append(f'  exit status: {status}')
    for label, output in (('stdout', stdout), ('stderr', stderr)):
        if output:
            if isinstance(output, bytes):
                output = output.decode(errors='replace')
            lines.append(f'  {label}: ' + output.strip().replace('\n', '\n    '))
    return '\n'.join(lines)


def failure_detail(error):
    if isinstance(error, subprocess.CalledProcessError):
        return 'command failed\n' + command_detail(error.cmd, error.stdout, error.stderr, error.returncode)
    if isinstance(error, subprocess.TimeoutExpired):
        return f'command timed out after {error.timeout}s\n' + command_detail(error.cmd, error.stdout, error.stderr)
    return str(error)


def run(*args):
    result = subprocess.run(args, check=True, text=True, capture_output=True, timeout=30)
    if args[0] == 'vtysh' and any(re.search(r'^%|^line \d+: %', output, re.M)
                                  for output in (result.stdout, result.stderr)):
        raise ValueError('FRR rejected configuration\n' + command_detail(args, result.stdout, result.stderr))
    return result.stdout


def ensure_links(vni, links):
    vrf, bridge, vxlan = names(vni)
    number = int(vni)
    specs = [(vrf, ['vrf', 'table', str(100000 + number)]),
             (bridge, ['bridge']),
             (vxlan, ['vxlan', 'id', vni, 'local', VTEP, 'dstport', '4789', 'nolearning'])]
    for name, spec in specs:
        if name not in links:
            run('ip', 'link', 'add', name, 'type', *spec)
        elif links[name].get('linkinfo', {}).get('info_kind') != spec[0]:
            raise ValueError(f'interface {name} has unexpected type')
    if vxlan in links and links[vxlan]['linkinfo']['info_data']['id'] != number:
        raise ValueError(f'interface {vxlan} has unexpected VNI')
    if vrf in links and links[vrf]['linkinfo']['info_data']['table'] != 100000 + number:
        raise ValueError(f'interface {vrf} has unexpected routing table')
    mac = ROUTER_MAC
    run('ip', 'link', 'set', bridge, 'master', vrf, 'address', mac, 'addrgenmode', 'none')
    run('ip', 'link', 'set', vxlan, 'master', bridge, 'addrgenmode', 'none')
    run('ip', 'link', 'set', vxlan, 'type', 'bridge_slave', 'neigh_suppress', 'on', 'learning', 'off')
    for name in (vrf, bridge, vxlan):
        run('ip', 'link', 'set', name, 'mtu', '1500', 'up')
    for name in (bridge, vxlan):
        run('sysctl', '-qw', f'net.ipv4.conf.{name}.rp_filter=0', f'net.ipv4.conf.{name}.forwarding=1')


def configured_targets(running, vrf):
    block = re.search(r'^router bgp ' + str(ASN) + r' vrf ' + re.escape(vrf) +
                      r'\n(.*?)(?=^router |^!|\Z)', running, re.M | re.S)
    return set(re.findall(r'^\s+route-target (import|export) (\d+:\d+)\s*$',
                          block.group(1) if block else '', re.M))


def config(contexts, removed=(), running=''):
    lines = ['no ip prefix-list NICO-EVPN-RETURN',
             'ip prefix-list NICO-METALLB seq 10 permit 192.168.51.0/24 ge 32 le 32']
    prefixes = sorted({p for e in contexts.values() for p in e['prefixes']}, key=ipaddress.ip_network)
    for index, prefix in enumerate(prefixes, 1):
        lines.append(f'ip prefix-list NICO-EVPN-RETURN seq {index * 10} permit {prefix}')
    lines += ['route-map NICO-EVPN-RETURN permit 10', ' match ip address prefix-list NICO-EVPN-RETURN', 'exit',
              'route-map NICO-EVPN-SERVICES permit 10', ' match ip address prefix-list NICO-METALLB', 'exit',
              f'router bgp {ASN} vrf {SERVICE_VRF}', ' address-family ipv4 unicast',
              '  import vrf route-map NICO-EVPN-RETURN']
    for vni in sorted(removed, key=int):
        lines.append(f'  no import vrf {names(vni)[0]}')
    for vni in sorted(contexts, key=int):
        lines.append(f'  import vrf {names(vni)[0]}')
    lines += [' exit-address-family', ' address-family l2vpn evpn']
    # Return traffic must traverse the destination's Linux L3VNI context.
    # Direct EVPN imports into VNI 4 otherwise select the wrong encapsulation.
    for direction, target in sorted(configured_targets(running, SERVICE_VRF)):
        if direction == 'import' and target.split(':')[1] in ('50400', '50200'):
            lines.append(f'  no route-target import {target}')
    lines += ['  advertise ipv4 unicast route-map NICO-EVPN-SERVICES', ' exit-address-family', 'exit']
    for vni, entry in sorted(contexts.items(), key=lambda pair: int(pair[0])):
        vrf = names(vni)[0]
        lines += [f'vrf {vrf}', f' vni {vni}', 'exit-vrf',
                  f'router bgp {ASN} vrf {vrf}', f' bgp router-id {VTEP}',
                  ' address-family ipv4 unicast', '  import vrf route-map NICO-EVPN-SERVICES',
                  f'  import vrf {SERVICE_VRF}', ' exit-address-family',
                  ' address-family l2vpn evpn']
        existing = configured_targets(running, vrf)
        wanted = {('import', entry['import_rt']), ('export', entry['service_rt'])}
        for direction, target in sorted(existing - wanted):
            lines.append(f'  no route-target {direction} {target}')
        for direction, target in sorted(wanted - existing):
            lines.append(f'  route-target {direction} {target}')
        lines += ['  advertise ipv4 unicast route-map NICO-EVPN-SERVICES', ' exit-address-family', 'exit']
    return '\n'.join(lines + [''])


def switch_settings(running, links):
    match = re.search(r'^router bgp (\d+)\n bgp router-id ([0-9.]+)$', running, re.M)
    if not match or not re.search(r'^vrf Vrf_1\n vni 4$', running, re.M):
        raise ValueError('Expected Netris BGP identity and service VRF Vrf_1 with VNI 4')
    address = str(ipaddress.IPv4Address(match[2]))
    mac = links.get('brv10001', {}).get('address', '')
    if not re.fullmatch(r'(?:[0-9a-f]{2}:){5}[0-9a-f]{2}', mac):
        raise ValueError('Expected service bridge brv10001 router MAC')
    return int(match[1]), address, mac


def ensure_service_forwarding():
    # Linux validates the reverse path across VRF devices before forwarding.
    # These shared service paths intentionally return through another L3VNI.
    for interface in ('all', SERVICE_VRF, 'brv10001', 'vxv10001'):
        key = f'net.ipv4.conf.{interface}.rp_filter'
        if run('sysctl', '-n', key).strip() != '0':
            run('sysctl', '-qw', key + '=0')


def reconcile():
    global ASN, VTEP, ROUTER_MAC
    running = run('vtysh', '-c', 'show running-config')
    if not re.search(r'^vrf Vrf_1$', running, re.M):
        logging.info('Waiting for Netris service VRF Vrf_1')
        return
    desired = discover(json.loads(run('vtysh', '-c', 'show bgp l2vpn evpn route detail json')))
    previous = json.loads(STATE.read_text()) if STATE.exists() else {}
    contexts = retain_missing(desired, previous, time.time())
    # A failed discovery never reaches here, so it cannot withdraw live state.
    links = {link['ifname']: link for link in json.loads(run('ip', '-d', '-j', 'link', 'show'))}
    running = run('vtysh', '-c', 'show running-config')
    ASN, VTEP, ROUTER_MAC = switch_settings(running, links)
    ensure_service_forwarding()
    missing_imports = any(f'  import vrf {names(v)[0]}' not in running for v in contexts)
    direct_imports = any(direction == 'import' and target.split(':')[1] in ('50400', '50200')
                         for direction, target in configured_targets(running, SERVICE_VRF))
    missing_contexts = any(
        any(name not in links for name in names(vni)) or
        links.get(names(vni)[1], {}).get('address') != ROUTER_MAC or
        f'vrf {names(vni)[0]}\n' not in running for vni in contexts)
    changed = contexts != previous or missing_imports or direct_imports or missing_contexts or 'advertise ipv4 unicast route-map NICO-EVPN-SERVICES' not in running.split(f'router bgp {ASN} vrf {SERVICE_VRF}\n', 1)[-1].split('\nexit', 1)[0]
    if changed:
        removed = set(previous) - set(contexts)
        with tempfile.NamedTemporaryFile(mode='w', suffix='.conf') as candidate:
            candidate.write(config(contexts, removed, running))
            candidate.flush()
            run('vtysh', '-C', '-f', candidate.name)
            for vni in contexts:
                ensure_links(vni, links)
            run('vtysh', '-f', candidate.name)
        for vni in sorted(removed, key=int):
            for name in reversed(names(vni)):
                if name in links:
                    run('ip', 'link', 'delete', name)
            # Teardown is separate from the bulk update: first withdraw the
            # imports, then remove Linux links, then remove FRR objects. Check
            # current configuration so a retry can finish a partial removal.
            vrf = names(vni)[0]
            current = run('vtysh', '-c', 'show running-config')
            if re.search(r'^router bgp ' + str(ASN) + r' vrf ' + re.escape(vrf) + r'$', current, re.M):
                run('vtysh', '-c', 'configure terminal', '-c', f'no router bgp {ASN} vrf {vrf}')
            current = run('vtysh', '-c', 'show running-config')
            if re.search(r'^vrf ' + re.escape(vrf) + r'$', current, re.M):
                run('vtysh', '-c', 'configure terminal', '-c', f'no vrf {vrf}')
        tmp = STATE.with_suffix('.tmp')
        tmp.write_text(json.dumps(contexts, sort_keys=True) + '\n')
        tmp.replace(STATE)
        logging.info('reconciled EVPN gateway VNIs=%s removed=%s', sorted(contexts), sorted(removed))


def main():
    STATE.parent.mkdir(parents=True, exist_ok=True)
    with (STATE.parent / 'lock').open('w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        reconcile()


if __name__ == '__main__':
    logging.basicConfig(level=logging.INFO, format='%(levelname)s %(message)s')
    try:
        main()
    except (OSError, ValueError, KeyError, subprocess.SubprocessError) as error:
        logging.error('EVPN gateway reconciliation failed: %s', failure_detail(error))
        sys.exit(1)
