<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC OOB acceptance without a Netris license

Prefer `python3 examples/nico-netris/run-demo.py --extended-checks`, which keeps
both controllers and both ToRs alive until these checks finish.
For an already-running, disposable demo topology:

```sh
python3 examples/nico-netris/tests/bmc-oob/run.py
```

The test waits for NICo/Netris OOB bridge connectivity, then
starts four native BMCs and four small blank power targets. Each BMC uses the
shared OOB bridge, DHCP, and a distinct test MAC/instance index outside the
normal two-system inventory. The targets have no NICs and are not suitable for
full compute/DPU provisioning. Only the declared target is authorized for each
BMC through the normal stack `power_target` field.

From NICo, require authenticated Redfish identity and power state for all four
BMCs. ForceOff/On requests must change the corresponding real VM state while
all other targets remain running. A controller-address conflict is terminal.
No Netris enrollment, vendor-switch configuration push, or hardware secret is
needed. The BMC container is preloaded into `nico-netris/bmc-cached`; the
BMCs have no automatic internet egress and refuse runtime pulls. Redfish startup
allows five minutes. The separate [offline cache test](../bmc-cached/run.py)
boots both BMC roles without any registry or NICo VM.

All eight VMs are removed on success or failure. The external OOB bridge
belongs to the parent demo and are left intact. Existing BMC test VMs are never
adopted. Keep the parent stack running until this test completes; controller
cleanup must follow child cleanup.

Passing these checks does not prove production BMC discovery policy, virtual
media installation, DPF readiness, tenant forwarding, or cross-VPC isolation.
