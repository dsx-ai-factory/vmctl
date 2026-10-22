#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import copy
import json
import os
import pathlib
import subprocess
import tempfile
import unittest
from unittest import mock

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location('platform_config', HERE / 'platform-config.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
MULTUS_CONFIG = json.dumps({
    'cniVersion': '0.3.1', 'name': 'multus-cni-network', 'type': 'multus',
    'binDir': '/usr/local/libexec/rshim-cni',
    'kubeconfig': '/etc/cni/net.d/multus.d/multus.kubeconfig',
    'delegates': [{'cniVersion': '0.3.1', 'name': 'default-cni-network',
                   'type': 'flannel'}],
}) + '\n'


class OperatorConfigTest(unittest.TestCase):
    def setUp(self):
        self.operator = {'spec': {
            'monitoring': {'disable': False},
            'nodeSRIOVDevicePluginController': {'disable': False},
            'provisioningController': {
                'bfbPVCName': 'bfb-pvc', 'installInterface': {'installViaHostAgent': {}},
            },
        }}

    def test_old_registry_does_not_collide_with_nfd_host_metrics_listener(self):
        result = module.prepare_operator(self.operator, 'v25.10.1')
        provisioning = result['spec']['provisioningController']
        port = provisioning.get('registry', {}).get('port', 8080)
        self.assertNotEqual(port, 8080, 'NFD already binds host port 8080')
        self.assertGreaterEqual(port, 1)
        self.assertLessEqual(port, 65535)
        self.assertEqual(provisioning['bfbPVCName'], 'bfb-pvc')
        self.assertEqual(provisioning['installInterface'], {'installViaHostAgent': {}})
        self.assertNotIn('monitoring', result['spec'])
        self.assertNotIn('nodeSRIOVDevicePluginController', result['spec'])

    def test_current_profile_is_preserved(self):
        original = copy.deepcopy(self.operator)
        self.assertEqual(module.prepare_operator(self.operator, 'v26.4.0'), original)

    def test_unsupported_baseline_is_rejected(self):
        with self.assertRaisesRegex(ValueError, 'unsupported operator baseline: v0.0.0'):
            module.prepare_operator(self.operator, 'v0.0.0')

    def test_upgrade_workload_uses_chart_that_consumes_service_daemonset_values(self):
        template = {'metadata': {'name': 'example'}, 'spec': {
            'deploymentServiceName': 'example',
            'helmChart': {'source': {'chart': 'hello-world', 'version': '0.1.0'},
                          'values': {'image': {'repository': 'mirror.gcr.io/nginx',
                                              'tag': '1.27.4-alpine3.21-slim'}}},
        }}
        original = copy.deepcopy(template)
        result = module.prepare_upgrade_workload(template)
        self.assertEqual(result['metadata'], original['metadata'])
        self.assertEqual(result['spec']['deploymentServiceName'], 'example')
        self.assertEqual(result['spec']['helmChart']['values'],
                         original['spec']['helmChart']['values'])
        self.assertEqual(result['spec']['helmChart']['source'], {
            'chart': 'dummydpuservice-chart', 'version': 'v26.4.0',
            'repoURL': 'oci://192.168.50.10:5000/rshim-tests',
        })

    def test_upgrade_uplink_supplies_the_real_interface_selected_by_its_chain(self):
        resource = module.upgrade_uplink('dpf-operator-system')
        self.assertEqual(resource['kind'], 'DPUServiceInterface')
        self.assertEqual(resource['metadata']['namespace'], 'dpf-operator-system')
        interface = resource['spec']['template']['spec']['template']
        self.assertEqual(interface['metadata']['labels']['uplink'], 'p0')
        self.assertEqual(interface['spec'], {
            'interfaceType': 'physical', 'physical': {'interfaceName': 'p0'},
        })
        self.assertNotIn('status', resource)

    def test_reboot_preflight_rejects_default_firmware_reset_and_incomplete_inventory(self):
        nodes = {'items': [
            {'metadata': {'name': name, 'namespace': 'dpf-operator-system'},
             'spec': {'nodeRebootMethod': {'external': {}}}}
            for name in ('worker1', 'worker2')
        ]}
        module.validate_reboot_configuration(nodes)
        for method in ({'hostAgent': {}}, {'gNOI': {}}, {}, None):
            broken = copy.deepcopy(nodes)
            broken['items'][0]['spec']['nodeRebootMethod'] = method
            with self.subTest(method=method), self.assertRaisesRegex(
                    ValueError, 'worker1: expected external node reboot'):
                module.validate_reboot_configuration(broken)
        for items in ([], nodes['items'][:1], [nodes['items'][0], nodes['items'][0]]):
            with self.subTest(items=items), self.assertRaisesRegex(
                    ValueError, 'requires exactly worker1 and worker2'):
                module.validate_reboot_configuration({'items': items})

    def test_reboot_preflight_waits_for_both_host_agents_to_register(self):
        nodes = [
            {'metadata': {'name': name, 'namespace': 'dpf-operator-system'},
             'spec': {'nodeRebootMethod': {'external': {}}}}
            for name in ('worker1', 'worker2')
        ]
        read = mock.Mock(side_effect=[{'items': []}, {'items': nodes[:1]}, {'items': nodes}])
        with mock.patch.object(module.time, 'sleep') as sleep:
            module.wait_for_reboot_configuration(read)
        self.assertEqual(read.call_count, 3)
        self.assertEqual(sleep.call_count, 2)

    def test_reboot_preflight_timeout_reports_missing_node(self):
        read = mock.Mock(return_value={'items': [
            {'metadata': {'name': 'worker1', 'namespace': 'dpf-operator-system'},
             'spec': {'nodeRebootMethod': {'external': {}}}},
        ]})
        with mock.patch.object(module.time, 'monotonic', side_effect=[0, 181]):
            with self.assertRaisesRegex(TimeoutError, 'DPU node registration timed out; missing: worker2'):
                module.wait_for_reboot_configuration(read)

    def test_reboot_preflight_preserves_api_failure(self):
        failure = subprocess.CalledProcessError(1, ['kubectl'], stderr='API access denied')
        with self.assertRaises(subprocess.CalledProcessError) as caught:
            module.wait_for_reboot_configuration(mock.Mock(side_effect=failure))
        self.assertIs(caught.exception, failure)


class ClusterNetworkTest(unittest.TestCase):
    def test_multus_searches_adapter_before_original_plugins(self):
        config = {'name': 'multus-cni-network', 'type': 'multus',
                  'delegates': [{'name': 'default-cni-network', 'type': 'flannel'}],
                  'kubeconfig': '/etc/cni/net.d/multus.d/multus.kubeconfig'}
        values = {'multusDaemonConfig': {'daemonConfigJson': json.dumps(config)},
                  'kubeMultusDs': {'image': {'tag': 'unchanged'}}}
        module.prepare_multus_chart(values)
        result = json.loads(values['multusDaemonConfig']['daemonConfigJson'])
        self.assertEqual(result.pop('binDir'), '/usr/local/libexec/rshim-cni')
        self.assertEqual(result, config)
        self.assertEqual(values['kubeMultusDs']['image']['tag'], 'unchanged')

    def test_older_chart_inherits_flannel_defaults(self):
        values = {'flannel': {'enabled': False}}
        module.prepare_networking_chart(values)
        module.prepare_networking_chart(values)
        self.assertEqual(values['flannel']['flannel']['args'], [
            '--ip-masq', '--kube-subnet-mgr', '--iface-can-reach=192.168.50.11',
        ])

    def test_flannel_uses_shared_admin_network_preserving_image_pins(self):
        values = {'flannel': {'enabled': False, 'flannel': {
            'image': {'tag': 'v0.27.2@sha256:original'},
            'args': ['--ip-masq', '--kube-subnet-mgr'],
        }}, 'multus': {'enabled': False}}
        original = copy.deepcopy(values)
        module.prepare_networking_chart(values)
        args = values['flannel']['flannel']['args']
        self.assertIn('--iface-can-reach=192.168.50.11', args)
        args.remove('--iface-can-reach=192.168.50.11')
        self.assertEqual(values, original)

    def test_installed_kubelet_uses_each_boards_admin_address(self):
        for number in [1, 2]:
            with self.subTest(board=number), tempfile.TemporaryDirectory() as root:
                path = pathlib.Path(root)
                for name, mac in [('egress', '52:54:00:12:34:56'),
                                  ('unpredictable-name', f'02:00:00:0{number}:00:03')]:
                    interface = path / 'net' / name
                    interface.mkdir(parents=True)
                    (interface / 'address').write_text(mac + '\n')
                result = subprocess.run(['sh', '-ec',
                    '. "$1"; rshim_install_kubelet_network "$2/root" "$2/net"',
                    'test', str(HERE / 'kubelet-network.sh'), root], capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((path / 'root/etc/rshim-kubelet.env').read_text(),
                                 f'KUBELET_EXTRA_ARGS="--node-ip=192.168.50.2{number}"\n')

    def test_missing_or_ambiguous_admin_device_is_rejected(self):
        for macs in [[], ['52:54:00:12:34:56'],
                     ['02:00:00:01:00:03', '02:00:00:02:00:03']]:
            with self.subTest(macs=macs), tempfile.TemporaryDirectory() as root:
                path = pathlib.Path(root)
                for index, mac in enumerate(macs):
                    interface = path / 'net' / str(index)
                    interface.mkdir(parents=True)
                    (interface / 'address').write_text(mac)
                result = subprocess.run(['sh', '-ec',
                    '. "$1"; rshim_install_kubelet_network "$2/root" "$2/net"',
                    'test', str(HERE / 'kubelet-network.sh'), root], capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse((path / 'root/etc/rshim-kubelet.env').exists())


class FirstBootConfigTest(unittest.TestCase):
    def test_first_boot_selects_multus_before_flannel_can_start_workloads(self):
        for baseline in ('v25.10.1', 'v26.4.0'):
            with self.subTest(baseline=baseline), tempfile.TemporaryDirectory() as root:
                flavor = {'spec': {'configFiles': [], 'bfcfgParameters': []}}
                module.prepare_flavor(flavor, '# network\n', '# kubelet\n', '# guest log\n', '# ovs cni\n',
                                      '# sf query\n', '# legacy cloud\n', baseline=baseline,
                                      multus_config=MULTUS_CONFIG)
                hook = next(p for p in flavor['spec']['bfcfgParameters'] if p.startswith('rshim_install_platform()'))
                script = hook + '''
chroot() { test "$2 $3 $4" = 'systemctl enable rshim-platform-network.service'; }
rshim_install_platform "$TEST_ROOT"
'''
                subprocess.run(['bash', '-ec', script], env={**os.environ, 'TEST_ROOT': root}, check=True)
                directory = pathlib.Path(root) / 'etc/cni/net.d'
                directory.mkdir(parents=True, exist_ok=True)
                (directory / '10-flannel.conflist').write_text(json.dumps({
                    'cniVersion': '0.3.1', 'name': 'cbr0', 'plugins': [{'type': 'flannel'}],
                }))
                # containerd chooses the first configuration lexicographically.
                # A pod created before the Multus DaemonSet starts must not use
                # Flannel directly and permanently lose its secondary interfaces.
                first = sorted(directory.glob('*.conf*'))[0]
                self.assertEqual(first.name, '00-multus.conf')
                self.assertEqual(json.loads(first.read_text())['type'], 'multus')
                self.assertEqual(first.read_text(), MULTUS_CONFIG)
                self.assertFalse((directory / 'multus.d/multus.kubeconfig').exists())
                self.assertFalse((pathlib.Path(root) / 'opt/cni/bin/multus').exists())

    def test_first_boot_rejects_a_configuration_that_would_bypass_multus(self):
        for field, value in [('type', 'flannel'), ('kubeconfig', None)]:
            config = json.loads(MULTUS_CONFIG)
            config[field] = value
            flavor = {'spec': {'configFiles': [], 'bfcfgParameters': []}}
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, 'first-boot CNI configuration'):
                module.prepare_flavor(flavor, '', '', '', '', multus_config=json.dumps(config))
            self.assertFalse(flavor['spec']['configFiles'])

    def test_old_template_receives_quoted_cloud_init_permissions_after_early_hook(self):
        flavor = {'spec': {'configFiles': [
            {'path': '/etc/fixture.conf', 'permissions': '0600',
             'operation': 'override', 'raw': 'fixture\n'},
        ], 'bfcfgParameters': []}}
        module.prepare_flavor(flavor, '# network\n', '# kubelet\n', '# guest log\n', '# ovs cni\n',
                              '# sf query\n', '# legacy cloud\n', baseline='v25.10.1',
                              multus_config=MULTUS_CONFIG)
        # v25.10.1 interpolates permissions verbatim into YAML. JSON strings
        # are valid YAML strings; a bare 0600 would become a numeric value.
        for entry in flavor['spec']['configFiles']:
            mode = json.loads(entry['permissions'])
            self.assertIsInstance(mode, str)
            self.assertEqual(len(mode), 4)
        hook = next(p for p in flavor['spec']['bfcfgParameters'] if p.startswith('rshim_install_platform()'))
        with tempfile.TemporaryDirectory() as root:
            script = hook + '''
chroot() { test "$2 $3 $4" = 'systemctl enable rshim-platform-network.service'; }
rshim_install_platform "$TEST_ROOT"
'''
            subprocess.run(['bash', '-ec', script], env={**os.environ, 'TEST_ROOT': root}, check=True)
            self.assertEqual((pathlib.Path(root) / 'etc/fixture.conf').stat().st_mode & 0o777, 0o600)

    def test_old_profile_uses_valid_password_config_and_waits_for_sf_renames(self):
        flavor = {'spec': {'configFiles': [], 'bfcfgParameters': []}}
        module.prepare_flavor(flavor, '# network\n', '# kubelet\n', '# guest log\n', '# ovs cni\n',
                              '# sf query\n', '# legacy cloud\n', baseline='v25.10.1',
                              multus_config=MULTUS_CONFIG)
        # DPF's supported override emits users[].passwd instead of deprecated
        # chpasswd.list. The fixture's rshimdebug login is configured separately.
        self.assertIn("ubuntu_PASSWORD='!'", flavor['spec']['bfcfgParameters'])
        files = {entry['path']: entry for entry in flavor['spec']['configFiles']}
        self.assertEqual(files['/usr/local/libexec/rshim-sf-tools/mlnx-sf']['raw'], '# sf query\n')
        self.assertEqual(files['/usr/local/libexec/rshim-legacy-cloud-config']['raw'], '# legacy cloud\n')
        binding = files['/etc/systemd/system/bootstrap-dpf.service.d/10-rshim-sf-query.conf']['raw']
        self.assertIn('Environment="PATH=/usr/local/libexec/rshim-sf-tools:', binding)
        self.assertNotIn('ExecStart', binding)
        self.assertNotIn('/opt/dpf/configure-sfs.sh', files)
        self.assertNotIn('/sbin/mlnx-sf', files)

    def test_current_profile_keeps_default_sf_tools_and_account_setup(self):
        flavor = {'spec': {'configFiles': [], 'bfcfgParameters': []}}
        module.prepare_flavor(flavor, '# network\n', '# kubelet\n', '# guest log\n', '# ovs cni\n',
                              multus_config=MULTUS_CONFIG)
        paths = [entry['path'] for entry in flavor['spec']['configFiles']]
        self.assertNotIn('/usr/local/libexec/rshim-sf-tools/mlnx-sf', paths)
        self.assertFalse(any(p.startswith('ubuntu_PASSWORD=') for p in flavor['spec']['bfcfgParameters']))

    def test_boot_service_uses_guest_log_transport_without_replacing_stock_scripts(self):
        flavor = {'spec': {'configFiles': [], 'bfcfgParameters': []}}
        module.prepare_flavor(flavor, '# network\n', '# kubelet\n', '# guest log\n', '# ovs cni\n',
                              multus_config=MULTUS_CONFIG)
        files = {entry['path']: entry for entry in flavor['spec']['configFiles']}
        self.assertNotIn('/usr/bin/bfup', files)
        self.assertNotIn('/usr/bin/bfrshlog', files)
        binding = files['/etc/systemd/system/bfup.service.d/10-rshim-log.conf']['raw']
        self.assertIn('BindReadOnlyPaths=/usr/local/libexec/rshim-bfrshlog:/usr/bin/bfrshlog\n', binding)
        self.assertIn('StandardOutput=tty\nTTYPath=/dev/ttyAMA0\n', binding)
        self.assertNotIn('ExecStart=', binding)
        self.assertEqual(files['/usr/local/libexec/rshim-bfrshlog']['raw'], '# guest log\n')
        self.assertEqual(files['/usr/local/libexec/rshim-bfrshlog']['permissions'], '0755')
        self.assertEqual(files['/usr/local/libexec/rshim-cni/ovs']['raw'], '# ovs cni\n')
        self.assertEqual(files['/usr/local/libexec/rshim-cni/ovs']['permissions'], '0755')
        self.assertNotIn('/opt/cni/bin/ovs', files)

    def test_install_before_cloud_init_preserves_exact_contents_and_modes(self):
        files = [
            {'path': '/etc/netplan/platform.yaml', 'permissions': '0600',
             'operation': 'override', 'raw': "network:\n  # quotes '$()' remain literal\n"},
            {'path': '/etc/mellanox/empty.conf', 'permissions': '0644',
             'operation': 'override', 'raw': ''},
        ]
        with tempfile.TemporaryDirectory() as root:
            script = module.install_hook(files) + '''
chroot() { test "$1" = "$TEST_ROOT" && test "$2 $3 $4" = 'systemctl enable rshim-platform-network.service'; }
rshim_install_platform "$TEST_ROOT"
'''
            subprocess.run(['bash', '-ec', script], env={**os.environ, 'TEST_ROOT': root}, check=True)
            for entry in files:
                path = pathlib.Path(root + entry['path'])
                self.assertEqual(path.read_text(), entry['raw'])
                self.assertEqual(path.stat().st_mode & 0o777, int(entry['permissions'], 8))

    def test_relative_or_traversing_paths_are_rejected(self):
        for path in ['etc/file', '/etc/../../file']:
            with self.assertRaisesRegex(ValueError, 'absolute path'):
                module.install_hook([{'path': path, 'permissions': '0644', 'operation': 'override', 'raw': ''}])


class SteeringTest(unittest.TestCase):
    def run_steering(self, eswitch, steering):
        with tempfile.TemporaryDirectory() as root:
            path = pathlib.Path(root)
            (path / 'mode').write_text(steering)
            # Exercise actual shell command ordering against a device that
            # refuses steering changes after entering switchdev.
            script = '''
devlink() {
  printf '%s\n' "$*" >>"$TEST_ROOT/commands"
  case "$*" in
    'dev eswitch show pci/0000:03:00.0') printf 'pci/0000:03:00.0: mode %s\n' "$ESWITCH" ;;
    'dev param set pci/0000:03:00.0 name flow_steering_mode value dmfs cmode runtime')
      test "$ESWITCH" = legacy || return 1
      printf dmfs >"$TEST_ROOT/mode" ;;
    'dev param show pci/0000:03:00.0 name flow_steering_mode')
      printf '  cmode runtime value %s\n' "$(cat "$TEST_ROOT/mode")" ;;
    *) return 2 ;;
  esac
}
RSHIM_NETWORK_SOURCE_ONLY=1 . "$NETWORK_SCRIPT"
pci=0000:03:00.0
prepare_steering
'''
            result = subprocess.run(['sh', '-ec', script], capture_output=True, text=True,
                                    env={**os.environ, 'TEST_ROOT': root, 'ESWITCH': eswitch,
                                         'NETWORK_SCRIPT': str(HERE / 'native-network.sh')})
            return result, (path / 'mode').read_text(), (path / 'commands').read_text()

    def test_initial_hmfs_is_changed_to_dmfs_while_legacy(self):
        result, mode, commands = self.run_steering('legacy', 'hmfs')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(mode, 'dmfs')
        self.assertIn('value dmfs cmode runtime', commands)

    def test_existing_dmfs_switchdev_is_idempotent(self):
        result, mode, commands = self.run_steering('switchdev', 'dmfs')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotIn('param set', commands)

    def test_unsupported_active_steering_fails(self):
        result, mode, commands = self.run_steering('switchdev', 'hmfs')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('requires runtime flow_steering_mode=dmfs', result.stderr)
        self.assertNotIn('param set', commands)


if __name__ == '__main__':
    unittest.main()
