<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RShim integration tests

These tests own their RShim stacks and check the experimental revision, scratch,
reset and status registers, bidirectional FIFO words, restart and retained
pairing identities. Core device acceptance uses `devices/simple` separately.
Neither suite claims compatibility with unchanged upstream RShim utilities.

On a disposable KVM test host with the native QEMU frontend in the daemon's PATH
and the checkout's `vm` in PATH:

```sh
# STATE must contain library/ubuntu-26.04-amd64:latest.
bash devices/rshim/test/local.sh /absolute/test-state

# HOST_STATE contains the root image; BMC_STATE is a dedicated test catalog.
bash devices/rshim/test/tcp.sh /absolute/host-state /absolute/bmc-state
```

`local.sh` uses `vm.yaml`. `tcp.sh` uses `host.yaml` and `bmc.yaml` and exercises
pairing over loopback TCP between separate catalogs. Both entrypoints clean up
their stacks on success or failure. For an already-running topology,
`test.sh STATE STACK [BMC_STATE BMC_STACK]` only validates it; its caller owns
creation and cleanup.

The C probe maps PCI BAR0 directly. RShim-specific tests currently do not verify
guest interrupt delivery; that is covered by the simple-device core case. The
TCP test does not establish physical cross-host routing.
