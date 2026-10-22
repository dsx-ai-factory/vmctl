#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Prepare virtual platform inputs and settings needed before first boot."""
import base64
import json
import pathlib
import shlex
import time


def wait_for_reboot_configuration(read_nodes, timeout=180):
    deadline = time.monotonic() + timeout
    while True:
        nodes = read_nodes()
        names = {node['metadata']['name'] for node in nodes['items']}
        missing = {'worker1', 'worker2'} - names
        if not missing:
            validate_reboot_configuration(nodes)
            return
        if time.monotonic() >= deadline:
            raise TimeoutError('DPU node registration timed out; missing: '
                               + ', '.join(sorted(missing)))
        time.sleep(2)


def validate_reboot_configuration(nodes):
    items = nodes['items']
    names = [node['metadata']['name'] for node in items]
    if len(names) != 2 or set(names) != {'worker1', 'worker2'}:
        raise ValueError('external reboot fixture requires exactly worker1 and worker2; '
                         f'found: {sorted(names)}')
    for node in items:
        name = node['metadata']['name']
        namespace = node['metadata'].get('namespace')
        if namespace != 'dpf-operator-system':
            raise ValueError(f'{name}: expected namespace dpf-operator-system, found {namespace!r}')
        method = node.get('spec', {}).get('nodeRebootMethod')
        if method != {'external': {}}:
            raise ValueError(f'{name}: expected external node reboot, found '
                             + json.dumps(method, sort_keys=True))


def prepare_networking_chart(values):
    config = values['flannel'].setdefault('flannel', {})
    args = config.setdefault('args', ['--ip-masq', '--kube-subnet-mgr'])
    choice = '--iface-can-reach=192.168.50.11'
    if choice not in args:
        args.append(choice)
    return values


def prepare_multus_chart(values):
    config = json.loads(values['multusDaemonConfig']['daemonConfigJson'])
    config['binDir'] = '/usr/local/libexec/rshim-cni'
    values['multusDaemonConfig']['daemonConfigJson'] = json.dumps(config)
    return values


def prepare_upgrade_workload(template):
    # The generic hello-world Deployment ignores DPF's serviceDaemonSet
    # labels, node placement, and network attachments. Use the same upstream
    # test DaemonSet chart published for this fixture, preserving the old
    # profile's nginx workload image throughout the operator/DMS upgrade.
    template['spec']['helmChart']['source'] = {
        'chart': 'dummydpuservice-chart', 'version': 'v26.4.0',
        'repoURL': 'oci://192.168.50.10:5000/rshim-tests',
    }
    return template


def upgrade_uplink(namespace):
    return {
        'apiVersion': 'svc.dpu.nvidia.com/v1alpha1',
        'kind': 'DPUServiceInterface',
        'metadata': {'name': 'rshim-upgrade-uplink', 'namespace': namespace},
        'spec': {'template': {'spec': {'template': {
            'metadata': {'labels': {'uplink': 'p0'},
                         'annotations': {'svc.dpu.nvidia.com/noop-physical-removal': ''}},
            'spec': {'interfaceType': 'physical', 'physical': {'interfaceName': 'p0'}},
        }}}},
    }


def prepare_operator(operator, baseline):
    if baseline == 'v25.10.1':
        # These components did not exist in the previous release's CRD.
        del operator['spec']['monitoring']
        del operator['spec']['nodeSRIOVDevicePluginController']
        # This release's registry uses host networking. NFD's metrics listener
        # already owns 8080 on the management node, so use the supported registry
        # port override for both the listener and its service.
        operator['spec']['provisioningController']['registry'] = {'port': 18080}
    elif baseline != 'v26.4.0':
        raise ValueError(f'unsupported operator baseline: {baseline}')
    return operator


def install_hook(files):
    # DPF also writes these files through cloud-init, which is too late for
    # initial interface naming and openibd's module-install hook.
    commands = ['rshim_install_platform() {', '  local root=${1:-/mnt}']
    for entry in files:
        path = pathlib.PurePosixPath(entry['path'])
        mode = entry['permissions']
        if entry['operation'] != 'override' or not path.is_absolute() or '..' in path.parts:
            raise ValueError(f'early platform file must override an absolute path: {path}')
        if len(mode) != 4 or any(char not in '01234567' for char in mode):
            raise ValueError(f'invalid permissions for {path}: {mode}')
        encoded = base64.b64encode(entry['raw'].encode()).decode()
        target = '"$root"' + shlex.quote(str(path))
        directory = '"$root"' + shlex.quote(str(path.parent))
        commands.extend([
            f'  mkdir -p {directory} || return',
            f'  printf %s {shlex.quote(encoded)} | base64 -d >{target} || return',
            f'  chmod {mode} {target} || return',
        ])
    commands.extend([
        '  chroot "$root" systemctl enable rshim-platform-network.service',
        '}',
    ])
    return '\n'.join(commands)


def prepare_flavor(flavor, network_script, kubelet_script, guest_log_script, ovs_cni_script,
                   sf_query_script=None, legacy_cloud_config_script=None, baseline='v26.4.0',
                   *, multus_config):
    multus = json.loads(multus_config)
    kubeconfig = '/etc/cni/net.d/multus.d/multus.kubeconfig'
    if multus.get('type') != 'multus' or multus.get('kubeconfig') != kubeconfig:
        raise ValueError('first-boot CNI configuration requires type multus and kubeconfig '
                         f'{kubeconfig}; found type {multus.get("type")!r} and '
                         f'kubeconfig {multus.get("kubeconfig")!r}')
    files = flavor['spec']['configFiles']
    additions = [
        # Reserve the default CNI before kubelet starts. Otherwise Flannel can
        # become the default while Multus is still downloading, and existing
        # pods never receive their requested secondary interfaces. The released
        # Multus DaemonSet installs its binary and kubeconfig via host networking
        # and replaces this file with the same published chart configuration.
        ('/etc/cni/net.d/00-multus.conf', '0644', multus_config),
        ('/usr/local/libexec/rshim-platform-network', '0755', network_script),
        ('/etc/systemd/system/kubelet.service.d/30-rshim-node-ip.conf', '0644', '''[Service]
EnvironmentFile=/etc/rshim-kubelet.env
'''),
        ('/usr/local/libexec/rshim-bfrshlog', '0755', guest_log_script),
        ('/usr/local/libexec/rshim-cni/ovs', '0755', ovs_cni_script),
        # Preserve the installed bfup script and its ordering. Its own calls to
        # bfrshlog reach the virtual UART through this service-local binding;
        # the original physical-platform utility remains unchanged on disk.
        ('/etc/systemd/system/bfup.service.d/10-rshim-log.conf', '0644', '''[Service]
BindReadOnlyPaths=/usr/local/libexec/rshim-bfrshlog:/usr/bin/bfrshlog
StandardOutput=tty
TTYPath=/dev/ttyAMA0
'''),
        # Load the real module without the physical-board configuration hook,
        # which unconditionally changes DMFS to SMFS/HMFS before switchdev.
        ('/etc/modprobe.d/mlnx-bf.conf', '0644',
         'install ib_umad /sbin/modprobe --ignore-install ib_umad $CMDLINE_OPTS\n'),
        ('/etc/systemd/system/rshim-platform-network.service', '0644', '''[Unit]
Description=Configure emulated DPU uplinks and DMFS switchdev
DefaultDependencies=no
Wants=systemd-udev-settle.service
After=local-fs.target systemd-modules-load.service systemd-udev-settle.service openibd.service
Before=cloud-init-local.service network-pre.target dpu-agent.service

[Service]
Type=oneshot
ExecStart=/usr/local/libexec/rshim-platform-network
RemainAfterExit=yes

[Install]
WantedBy=sysinit.target
'''),
        ('/etc/systemd/system/dpu-agent.service.d/10-rshim-network.conf', '0644', '''[Unit]
Requires=rshim-platform-network.service
After=rshim-platform-network.service

[Service]
ExecStart=
ExecStart=/bin/bash -c '/opt/dpf/dpuagent $(cat /opt/dpf/dpuagent.conf) --skip-reboot-method-discovery'
'''),
    ]
    if baseline == 'v25.10.1':
        if not sf_query_script:
            raise ValueError('the v25.10.1 profile requires the SF query helper')
        if not legacy_cloud_config_script:
            raise ValueError('the v25.10.1 profile requires the cloud-config helper')
        # The supported override avoids DPF's deprecated chpasswd.list output.
        # Supply a disabled password value in that template branch. The separate
        # debug login is installed by bfb_custom_action1, outside cloud-init.
        flavor['spec']['bfcfgParameters'].append("ubuntu_PASSWORD='!'")
        additions.extend([
            ('/usr/local/libexec/rshim-legacy-cloud-config', '0755', legacy_cloud_config_script),
            ('/usr/local/libexec/rshim-sf-tools/mlnx-sf', '0755', sf_query_script),
            ('/etc/systemd/system/bootstrap-dpf.service.d/10-rshim-sf-query.conf', '0644', '''[Service]
Environment="PATH=/usr/local/libexec/rshim-sf-tools:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
'''),
        ])
    elif baseline != 'v26.4.0':
        raise ValueError(f'unsupported flavor baseline: {baseline}')
    for path, mode, raw in additions:
        files.append({'operation': 'override', 'path': path, 'permissions': mode, 'raw': raw})
    flavor['spec']['bfcfgParameters'].append(install_hook(files))
    flavor['spec']['bfcfgParameters'].append(kubelet_script)
    if baseline == 'v25.10.1':
        # This release interpolates config-file permissions into cloud-config
        # without YAML quoting. Keep the early shell hook's octal modes, then
        # quote the values for that renderer so cloud-init receives strings.
        for entry in files:
            entry['permissions'] = json.dumps(entry['permissions'])
        flavor['spec']['bfcfgParameters'].append('''rshim_install_legacy_cloud_config() {
  chroot "${1:-/mnt}" /usr/local/libexec/rshim-legacy-cloud-config
}''')
    return flavor
