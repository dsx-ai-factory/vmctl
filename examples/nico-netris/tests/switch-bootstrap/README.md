<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Unattended EOS bootstrap qualification

Run on the image host with its installed `vm`:

```sh
python3 examples/nico-netris/tests/switch-bootstrap/run.py
```

The test validates the client/daemon match and refuses to adopt existing test
VMs. It creates one disposable vEOS64 switch, waits for uninterrupted EOS
initialization, disables ZTP, waits for the reboot, and configures management
and public-key authentication using `vm machine console` over pipes. It reads
the switch's SSH host public key through the console, avoiding unauthenticated
host-key discovery over the network. The temporary client key is deleted and
the VM and its network are removed when the test exits.

Allow up to 35 minutes for bootstrap under x86 emulation. This test checks
console automation; it does not qualify Netris enrollment or forwarding.
