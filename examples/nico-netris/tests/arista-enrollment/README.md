<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Arista enrollment qualification

This disposable stack connects one vEOS64 switch to a Netris controller on
an isolated management network. It uses the previously packaged images and
the installed `vm` matching the host daemon. On spark2 both guests use TCG.

- Controller: 8 vCPUs, 12 GiB, management `10.77.0.10/24`.
- Switch: 4 vCPUs, 8 GiB, intended Management1 `10.77.0.11/24`.
- Ethernet1 attaches to isolated `port1`; Ethernet2 is temporary internet
  egress. Neither is evidence of tenant forwarding.
- Controller HTTPS is published on host loopback port 18444.

Start the stack:

```sh
vm stack -f examples/nico-netris/tests/arista-enrollment/vm.yaml validate
vm stack -f examples/nico-netris/tests/arista-enrollment/vm.yaml up
```

Ubuntu's existing image network configuration configures automatic egress.
Explicitly configure the additional management interface inside the controller:

```sh
vm shell nico-netris-enrollment-controller -- sudo bash -s \
  < examples/nico-netris/tests/arista-enrollment/controller-network.sh
```

The controller generates its administrator password at first boot. Keep this
password and enrollment tokens inside the controller's root-only directories.
`controller-api.py` authenticates locally using that password; credential-bearing
responses must use `--save` to a private guest file. Do not put those files in
the repository or capture the enrolled controller as a reusable image.

`wait-controller.sh` runs inside the controller and expects
`/var/lib/netris-enrollment/emulation-probes.py` copied from the existing
[Netris bootstrap test](../netris-bootstrap/README.md). It applies the tested
TCG health-check timing and waits for the bootstrap completion marker and
readiness probe. Run long waits through a durable job with a retained log.

Before enrollment, allow EOS initialization to complete, disable vendor Zero
Touch Provisioning (which reboots EOS), and configure management through the
serial console. Add only the disposable controller's generated SSH public key.
Confirm controller-to-switch communication over Management1 before installing
the controller-generated Arista agent configuration.

Acceptance requires authenticated API access, a registered and connected switch,
and an actual controller-driven configuration change verified in EOS. Merely
creating an inventory record or installing an RPM is insufficient. The supplied
vEOS64 4.34.7M platform remains experimental until these checks and subsequent
forwarding tests pass.

Remove the disposable guests and networks after qualification:

```sh
vm stack -f examples/nico-netris/tests/arista-enrollment/vm.yaml down --force
```

## Inventory and installer inputs

The JSON files record the values accepted by the fresh 4.6.0 controller.
Create the site, allocation, loopback subnet, and management subnet before the
switch. The recorded IDs assume this empty test controller: site 1, Admin
tenant 1, Arista EOS NOS 1. Resolve IDs afresh when using an existing controller.
The site API requires a 16-bit ROH ASN. The switch uses a preliminary inventory
port count of 16 because the API rejects two; this does not add virtual NICs or
prove any additional ports exist.

After disabling ZTP and rebooting, use `switch-bootstrap.cli.in` with
`@CONTROLLER_PUBLIC_KEY@` replaced by the temporary controller SSH public key.
The local AAA authorization setting is needed for privileged SSH commands.
EOS DHCP did not install a default route in this test, so the template supplies
one for the temporary Ethernet2 egress interface.

Save `/api/v2/hw/1/curl` privately as
`/var/lib/netris-enrollment/tor1-install.json`. `install-agent.py` validates the
expected enrollment options and sends them over SSH stdin with the pinned
installer. It replaces only the agent download URL with a staged local RPM.
The controller must have
`/usr/local/libexec/netris/cache/vxpd-arista-4.6.0.020.rpm`; its observed SHA256 is
`df5d71543a143ce9f457fb5d4d5c8481264b6135f9693c001d7b0354ac59ac2a`.
The switch's direct download reset after a partial transfer, whereas controller
fetch and management connectivity worked. Installer output stays in the
switch's private `/mnt/flash/netris-install.log`.
