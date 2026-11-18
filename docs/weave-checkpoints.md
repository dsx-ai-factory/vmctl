<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved. -->
<!-- SPDX-License-Identifier: MIT -->
# BF4 and ConnectX-9 execution checkpoints

BF4 and ConnectX-9 register native checkpoint hooks for Ethernet runtime state.
Build both packages against a compatible Core checkpoint SDK. Already-running
attachments retain their loaded library; rebuilding a package does not add
checkpoint support until those machines are recreated with the new package.
Core must also restore the saved native SR-IOV capacity before validating PCI
configuration during migration (frontend VMState version 2). Enabled VFs also
require Core's optional `VMDeviceOpenVFFrozen` SDK entry point, PF-before-VF
payload loading, and family-wide callback freezing. Rebuild device packages
with that SDK; an older package with enabled VFs receives an explicit error.

The codec preserves guest queue programming, DMA addresses and cursors,
completion/event queues, steering object identities and references, pending
Ethernet work, SF state and observable init segments, VF policy, counters,
QoS, VSC selectors/semaphores,
firmware identity, and the distinction between running and burned firmware.
Transport handles, DMA bindings, callbacks, timers, locks, and function-peer
sessions are reconstructed in the destination process. Restored function peers
negotiate fresh nonces and generations; stale sessions cannot send packets.

Both BF4's coordinated two-port LAG and CX9's four-plane shared FDB retain
mode, root bindings, target leases and steering graphs. Restored siblings prove
their captured pairing before admitting packets with fresh transport nonces;
logical rule leases survive that handoff. Guest CREATE commands are not replayed.
Normal later resets/disconnects still revoke authority. Source capture/resume
leaves existing sessions intact. A second capture waits for reconnect to finish.

RC and UD queues preserve allocation IDs and contexts, DMA ring programming,
producer/consumer indices, pending sends and completion progress, out-of-order
receive packets, PSNs and retry cursors. Adaptive retry budgets and pacing debt
exclude the interval from native freeze to explicit resume, on both the source
and destination. Queue contents are restored into new process memory; guest
DMA addresses resolve through the destination frontend. A completed UD send
waiting for CQ capacity is not emitted twice. This does not add delivery
acknowledgements to UD or promise delivery of packets outside the saved device.

Capture rejects unsupported execution engines instead of silently dropping
state. The current limits are:

- Active preboot/NODNIC mode or pending firmware commands/reset/transfer.
- DPA/PCC execution workers and their host/control/local queue pairs.
  The PCC responder queue itself is preserved, including queued replies and
  their original receive timestamps. Its timeout budget excludes frozen time.
- Incomplete multiport mode/root transitions or disconnected active siblings.

Enabling RDMA/PCC capabilities does not itself prohibit capture: the guard
checks allocated execution resources. SFs and enabled PCI VFs are supported.
Configured DMA and callbacks belong to the destination frontend after restore.
Do not remove live workload resources just to make capture pass.

`devices/mlx5/shared/tests/checkpoint` exercises real Linux BF4/CX9 switchdev,
active multiport, tenant SF retention and new SF creation after restore. Core's
`integration/stack-freeze-sriov` checks enabled PF/VF topology, independent
function register state, boot ID and guest RAM. These tests do not qualify the
complete Nico orchestration or S-VPC tenant workload.
`devices/mlx5/shared/tests/checkpoint-rdma` runs continuous stock perftest RC
writes across capture, explicit source resume, teardown and restore; it checks
continued completions, payload bytes, boot IDs and a RAM marker. Model tests
also exercise lost/out-of-order packets, completion backpressure, UD and SFs.

The GPU model uses an explicit **reset-to-blank** restore policy. Capture and
source resume leave its existing fabric observations intact. Restore clears
volatile fabric status/generation and restarts discovery, retaining configured
identity and wiring. It does not preserve an established GPU fabric session.
The power reset controller also participates: it joins its watcher while
frozen and resumes it without changing the daemon-owned power state.

Use the normal `vm stack snapshot` and `vm stack restore` commands. Snapshots
require stack-owned supported networks and the exact image/device identities.
Capture leaves the source frozen; use `vm unpause` for each captured VM when
ready to resume it. Snapshots contain guest memory and credentials; retain them privately.

## Maintaining the shared model codec

`devices/mlx5/shared/model/checkpoint_fields.json` selects explicit data fields;
`checkpoint_omitted.json` records why every remaining field is omitted. The
schema regression checks these selections against the actual Go structs.
After a state type changes, review both files and regenerate with:

```sh
python3 devices/mlx5/shared/model/tools/checkpointgen/generate.py
```

The generated serializer preserves graph aliases and cycles without copying
runtime locks/atomics. Deserialization validates a detached graph, resource
indexes and attachment identity before publishing changes. Add a behavioral
roundtrip test for every newly supported execution engine.
