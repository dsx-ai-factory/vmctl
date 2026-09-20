<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Core device acceptance

This case uses only [`devices/simple`](../../../devices/simple). It checks:

- Guest PCI enumeration, BAR access, bidirectional broadcast interrupts, read-to-acknowledge and subsequent interrupts.
- Automatic local pairing and explicit TCP/TLS pairing between independent catalogs on the same host.
- Stop/start with stable device identities and renewed interrupt delivery.
- Removal of private launch configuration after each device realizes.
- Stack cleanup, including partially completed setup or validation.

`check.c` is a test-only guest probe. Linux's existing `uio_pci_generic` driver
reports actual INTx delivery through `/dev/uio*`; the probe acknowledges the
device through BAR0 and unmasks INTx through PCI configuration space. See the
[kernel UIO documentation](https://www.kernel.org/doc/html/latest/driver-api/uio-howto.html#generic-pci-uio-driver).
The guest setup installs the matching kernel modules package if UIO is missing.
There is no custom guest driver, network client or runtime library.

Run on a prepared x86_64 or aarch64 KVM test host with the native QEMU frontend in the
daemon's PATH, Go, a C compiler with static libc, and the usual acceptance root
digest/registry settings:

```sh
bash internal/clients/qemu/native/prepare.sh /path/to/native-qemu
export PATH="/path/to/native-qemu/bin:$PATH"
just test-acceptance devices
```

For an isolated local run without registry credentials, set
`VM_INTEGRATION_DEVICE_ROOT_ARCHIVE` to an absolute image archive previously
created by `vm image export library/ubuntu-26.04-amd64:latest --output FILE`.
CI always pulls its digest-pinned root. `VM_INTEGRATION_DEVICE_PORT` overrides
the TCP test's loopback port (default 27444).

On ARM, export `library/ubuntu-26.04-arm64:latest` and provide that archive with
`VM_INTEGRATION_DEVICE_ROOT_ARCHIVE`. The case selects the ARM stack fixtures and
compiles the same guest probe for the host architecture. Both architectures run
the same enumeration, interrupt, pairing, restart and cleanup checks. The current
CI matrix runs this case on x86_64; ARM requires a prepared ARM KVM test host.

This case does not prove physical cross-host routing or multi-attachment stack
support. The simple model unit tests cover broadcasts to several peers; core
transport tests cover three authenticated participants.
