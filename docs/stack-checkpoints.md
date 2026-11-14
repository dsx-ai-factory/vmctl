<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Stack checkpoints

`vm stack freeze` pauses every machine registered to a stack and writes a
checkpoint bundle. The command uses registered membership, including machines
omitted from a subsequently edited manifest. Every member must be running or
already frozen, without a pending boot operation.

```sh
vm stack freeze my-stack --output /srv/checkpoints/my-stack
vm stack down --force my-stack
vm stack restore /srv/checkpoints/my-stack
```

The output must be a new directory outside the vm state directory. Stack
teardown does not delete it. A failed capture retains its private staging
directory and leaves successfully paused machines frozen; it does not publish
an incomplete bundle. Never remove retained staging while a capture may still
be writing it.

The bundle contains `bundle.json` and chunks under `<stack>/<machine>/`:

- `execution.bin`: QEMU execution state, including RAM, CPU and supported device
  state. QEMU's emulator TPM migration state belongs in this stream when the
  machine has a supported software TPM.
- `disk.qcow2`: a flattened copy of the root disk, independent of the original
  image layers.
- `config-drive.img`: the original configuration drive, when present.
- `tpm/`: per-machine TPM storage and manufacturing metadata, when present.

The manifest indexes machine chunks by name and records their sizes, SHA-256
checksums, machine configuration, network identities, accelerator and QEMU
version. The bundle is owner-only because execution and disk state can contain
credentials. Files are flushed and hashed before publication. Restore verifies
all chunks before registering resources and verifies each copy again.

Restore requires the original stack to have been removed and its machine,
network and storage identities to be unused. The QEMU version must match.
Use the same host and CPU configuration for this initial implementation; this
is not a cross-host migration contract. All machines load paused before any
are resumed. If restore fails, retained resources belong to the registered
stack and can be removed with `vm stack down --force <stack>` before retrying.
An interrupted checkpoint boot must not silently fall back to a fresh boot.

Network traffic and established transport sessions are not preserved. Guest
protocols must tolerate retransmissions, disconnections and timeouts.

## Registry storage

Publish an existing frozen bundle and download it into a new directory:

```sh
vm stack push --bundle /srv/checkpoints/my-stack registry.example.com/checkpoints/my-stack:snapshot
vm stack pull --output /srv/checkpoints/downloaded registry.example.com/checkpoints/my-stack:snapshot
vm stack restore /srv/checkpoints/downloaded
```

References must include an explicit registry and repository. There is no default
registry or organization namespace. Authentication uses the existing
`vm image login` credential store and standard container-registry credentials.
Keep checkpoint repositories private: memory, disks, TPM storage and device
policies can contain credentials.

Push prints an immutable repository digest. Pull also accepts that digest
instead of a tag. Repeating the same push is idempotent; changing an existing
tag requires `--replace`. Pull requires a new destination and never overwrites
an existing directory. Neither transfer command starts or stops machines;
the restore prerequisites above still apply.

The OCI artifact stores the bundle manifest as its config and each machine or
shared-device file as a separate gzip-compressed blob, ordered by bundle path.
Identical file contents share registry blobs. Transfers stream payloads;
push temporarily stages compressed chunks on disk (under `TMPDIR`, or the
system temporary directory), and pull verifies sizes and checksums in a private
staging directory before publishing the completed bundle. Allow space for
compressed chunks when pushing and the complete uncompressed bundle when
pulling. This artifact is a frozen checkpoint, not a runnable container image.

Without `--bundle` or `--output`, `stack push` and `stack pull` retain their
existing YAML-based VM image behavior.

## Supported configurations

Supported configurations use root-disk VMs, ordinary emulated devices or
native devices with explicit checkpoint support, and stack-owned, unpaired
managed networks. Additional volumes, external firmware files, host network
links, exported networks, external device bindings and active VFs are rejected.

Native devices register the [checkpoint SDK hooks](native-devices.md#device-checkpoints).
Every CPU is paused before device models are frozen. Only after all device
models have quiesced does capture copy disks and shared device files. Each
attachment's author-selected JSON model state travels in `execution.bin`,
alongside PCI configuration, MSI-X state and SDK BAR read memory. Shared device
files and the exact library used for capture live under
`<stack>/.devices/<device>/`. The manifest indexes these chunks by the device's
local stack name and retains its catalog and binding identities. Restore uses
the captured library, without rebuilding or resolving a moving package tag.
Device attachment workers start only after state has loaded. There is no
separate author-state version field or cross-library compatibility promise.

## Three-node Kubernetes acceptance

Run inside the disposable development VM described by the repository's
`deploy-vmctl-vm` skill. Import the Ubuntu image through `vm image export` and
`vm image import`, then use `integration/stack-freeze/cluster.yaml` and
`install-cluster.sh`. Set `VM_BIN` to the client under test and `VM_STATE` to its
isolated state directory. The test uses K3s v1.34.1+k3s1 with one control plane
and two agents. It records kernel boot IDs, a RAM-backed marker, a disk marker,
node identities and a ConfigMap before capture. Every node has a software TPM;
the test compares its endorsement key and certificate, NV data, PCR value, and
a resident transient object across restore. Acceptance requires these states,
identities and markers to survive teardown/restore, all three nodes to become
Ready, and new HTTP requests to the test workload to succeed.

Validation on 2026-11-14 used QEMU 10.2.1 with KVM inside the disposable
Ubuntu development VM. The three-node test passed after the original machine
storage was removed: boot IDs, RAM/disk markers, node and ConfigMap identities,
Ready nodes, workload pods and new Service HTTP requests all survived restore.
The TPM-enabled run on updated main also preserved each node's endorsement
key, certificate, NV data, PCR value and resident transient object. All workload
pods had zero restarts after restore. These checks cover the emulated software
TPM and ordinary QEMU devices, not native devices such as mlx5.

## mlx5 device acceptance

The `integration/stack-freeze-mlx5` fixture adds three independent checkpointable
mlx5 Ethernet PFs, one as each node's cluster NIC. The native frontend run on
2026-11-14 used QEMU 10.2.4 and KVM. After deleting the original machine and
device storage, restore preserved all Kubernetes, RAM, disk and TPM checks
above. All workload pods retained zero restarts. Guest ethtool allow/drop rules
remained installed on all three NICs, and new cross-node UDP traffic matched
the restored rules without reprogramming them. A second full cycle also passed,
including another check after a one-minute settling period. The fixture now
persists cluster addresses across network-service restarts; an unattended
package update exposed the earlier temporary-address configuration.

This validates the independent PF profile. GTA hardware steering forwarding
and deletion after model serialization are covered separately by the mlx5
model regression test; active VFs/SFs and remote firmware authorities are not
covered by this acceptance run. See the [fixture instructions](../integration/stack-freeze-mlx5/README.md).
