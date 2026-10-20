# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Guest-side one-time UEFI PXE boot through the demo host BMC."""
import base64
import ipaddress
import json
import ssl
import urllib.error
import urllib.request


def boot_once(request):
    path = '/redfish/v1/Systems/1'
    boot = {'BootSourceOverrideEnabled': 'Once', 'BootSourceOverrideTarget': 'Pxe',
            'BootSourceOverrideMode': 'UEFI'}
    request('PATCH', path, {'Boot': boot})
    actual = request('GET', path).get('Boot', {})
    if any(actual.get(key) != value for key, value in boot.items()):
        raise RuntimeError('BMC did not retain the one-time UEFI PXE boot override; host not reset')
    request('POST', path + '/Actions/ComputerSystem.Reset', {'ResetType': 'ForceRestart'})


def main(address):
    address = ipaddress.ip_address(address)
    if address not in ipaddress.ip_network('192.168.50.0/24') or str(address) in ('192.168.50.2', '192.168.50.250'):
        raise ValueError('Expected a demo BMC address on the OOB network')
    # Fixed disposable bmc-mock credentials, as used by the OOB qualification.
    headers = {'Authorization': 'Basic ' + base64.b64encode(b'root:factory_password').decode(),
               'Content-Type': 'application/json'}
    def request(method, path, payload=None):
        req = urllib.request.Request('https://' + str(address) + path, method=method,
            headers=headers, data=None if payload is None else json.dumps(payload).encode())
        try:
            with urllib.request.urlopen(req, context=ssl._create_unverified_context(), timeout=30) as response:
                if response.status not in (200, 202, 204):
                    raise RuntimeError(f'Redfish {method} {path}: HTTP {response.status}')
                return json.load(response) if method == 'GET' else None
        except urllib.error.HTTPError as error:
            raise RuntimeError(f'Redfish {method} {path}: HTTP {error.code}') from error
    boot_once(request)
    print('Verified one-time UEFI PXE override and requested Redfish ForceRestart')
