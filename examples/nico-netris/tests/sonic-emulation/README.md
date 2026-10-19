<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# SONiC emulation probe

This tests the community x86 virtual image on an ARM host using TCG. It does
not substitute for Dell image, Netris agent, or VPC forwarding qualification.
See [build results](../../build-results.md) for the tested input hashes.

Use the installed client matching the running daemon. Allow at least 4 GiB
for this guest plus host headroom. Package the downloaded `.img.gz` with
`prepare.sh /absolute/path/sonic-vs.img.gz`, or package a verified standalone
qcow2 through the `sonic-disk` recipe. Then run:

```sh
vm stack -f examples/nico-netris/tests/sonic-emulation/vm.yaml validate
vm stack -f examples/nico-netris/tests/sonic-emulation/vm.yaml up
vm machine console nico-netris-sonic-emulation
```

The upstream image uses its public default console credentials. Wait for the
password prompt before entering the password; terminal paste avoids dropped
uppercase characters observed with the installed console client. Allow several
minutes for first-boot platform and container initialization.

Our probe exceeded the default 90-second switch-service startup timeout. The
following temporary guest-only override allowed core service initialization:

```sh
for service in swss syncd bgp teamd lldp; do
  sudo mkdir -p /run/systemd/system/$service.service.d
  printf '[Service]\nTimeoutStartSec=600\n' |
    sudo tee /run/systemd/system/$service.service.d/emulation.conf >/dev/null
done
sudo systemctl daemon-reload
sudo systemctl reset-failed
sudo systemctl start --no-block swss syncd bgp
```

Check `show version`, `show interfaces status`, `ip -br link`,
`sudo systemctl --failed`, and container process health. The probe's data MACs
end in `02:01` and `02:02`; eth0 is the separate egress NIC. No endpoint peers
are included, so this probe does not test packets through the switch.

Save diagnostics before cleanup, detach the console with `~.` at the beginning
of a line, and remove every probe resource:

```sh
vm logs nico-netris-sonic-emulation > sonic-console.log
vm stack -f examples/nico-netris/tests/sonic-emulation/vm.yaml down --force
```
