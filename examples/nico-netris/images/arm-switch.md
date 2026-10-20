<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# ARM software ToRs

The default stack uses `nico-netris/arm-switch:nfs-r3-20261016` on both ToRs:
Ubuntu 24.04 ARM64, KVM, two vCPUs and 2 GiB RAM. Linux bridges, VRFs, VXLAN,
nftables and FRR run natively. Only the pinned amd64 Netris 4.18 NVUE agent
and its monitor run under FEX. This is a lab compatibility implementation,
not a Cumulus Linux distribution or a vendor-supported ARM switch agent.

## Build

Use the installed `vm` client matching its user daemon on an ARM64/KVM host.
Prepare an offline payload with `tests/arm-switch/prepare-payload.py`. Its
`--help` lists the required agent, FEX, minimal x86 rootfs and ARM dependency
package inputs. The agent and FEX hashes are pinned in that helper; supply
and verify the rootfs hash separately. No enrolled guest or controller
credentials belong in the image or payload. The launcher source lives in the
image build context and is compiled inside the build VM. The recipe installs
`gcc` and `libc6-dev` from Ubuntu; preparing vendor payloads requires no host compiler.

```sh
PKR_VAR_payload_dir=/absolute/path/to/prepared-payload \
  bash examples/nico-netris/build-image.sh nico-netris/arm-switch:nfs-r3-20261016 \
  examples/nico-netris/tests/arm-switch/build
```

Alternatively set `NICO_NETRIS_ARM_SWITCH_PAYLOAD` alongside the other inputs
to `build-arm64.sh`. The qualified spark5 image has local image ID
`sha256:77171617ae5a3d60c2de645528bc1b1c462fb3efdd32c722b1d37ad84426b5a3`.
A subsequent clean build from the Ubuntu base produced
`sha256:ae48ce88389e517009e7f75523be592cd6323bbeca0f67b09b2c2374b021c8ca`
and passed fresh forwarding, withdrawal, restoration, reboot and native-health
checks. See `tests/arm-switch/fresh-build-qualification.json`.
Neither image has been published to an OCI registry. Rebuilding need not reproduce
that image ID; the tag alone is not evidence of qualification.

## Bootstrap and enrollment

`run-demo.py` uses `bootstrap-arm-switch.py` to map the manifest's MAC addresses
to swp1–swp6 on ToR1 and swp1–swp3 on ToR2. Management uses `192.168.50.3` and `192.168.50.4`.
The controller SSH public key is added alongside the VM management key; SSH
host keys are collected through the VM shell and checked during enrollment.

`enroll-switches.py` registers `cumulus_nvue` inventory and obtains the
controller's enrollment response. `install-arm-agent.py` runs inside the
controller and transfers the resulting configuration over verified SSH stdin.
The configuration stays root-only on the switch. Enrollment requires both
reported agent metadata and an observed controller-driven ASN change in FRR.

The existing boot-service/DPU routing handoff remains a prerequisite for
NICo tenant provisioning. Use `arm-switch-policy.py`'s `boot()` NVUE policy
with the actual controller/DPU ASNs and VPC/VNI IDs; store its serialized
snippet under `/opt/netris/etc/nvue/50-nico-admin.yaml` on ToR1. Do not copy
EOS snippets into the ARM image. The policy contains the four DPU peers and
admin EVPN route targets. Follow the existing deployment notes for obtaining
these live values and configuring the NICo service uplink.

The tenant-flow example plan explicitly selects `"tor2Platform": "nvue"`.
That mode maintains the per-VPC route targets and controller-derived storage
attachment under `/opt/netris/etc/nvue/`. Legacy plans without this property
retain EOS behavior. The adapter accepts `swp` inventory interface names as
well as the older `Ethernet` names.

The optional pre-enrollment fabric qualification now uses a temporary native
bridge and VLAN 4090 on the ARM ToRs. The historical EOS bootstrap and standalone
EOS experiments remain available separately.

## Storage MTU

Before enabling the NFS export, copy `nfs-storage/build/configure-network.py` into
the storage guest and run it with sudo. Defaults match the root stack's
storage MAC, 198.18.250.10/24 and gateway 198.18.250.1; override its arguments
when using another allocation. It writes `/etc/systemd/network/05-nico-nfs.network`
and reconfigures the matching NIC with persistent MTU 9000. This changes the
storage NIC's address and route, so run it through the VM shell.

Keep the fabric MTU at 9216 and tenant interfaces at 9000. Verify the complete
path with a DF ping carrying 8972 bytes before measuring NFS reads. On the
retained spark5 ARM deployment, changing only storage MTU from 1500 to 9000
raised TCP from 0.431 to 2.118 Gbps and single-stream direct NFS reads from
49.65 to 146.10 MiB/s. Those are prior deployment measurements, not results
from a fresh deployment of this MR snapshot.

## Qualification status

The ARM image previously passed forwarding, route withdrawal/restoration,
reboot health and two-VPC NFS access/isolation on spark5. Evidence is retained
under `tests/arm-switch/`. Local example and ARM runtime unit tests pass for
this integration. A fresh complete deployment of this updated MR snapshot
has not yet been run; controller 4.18 compatibility and the complete manual
boot handoff must be checked there. Do not run the root stack over the retained
spark5 deployment: it still has separate stopped EOS rollback VMs and active
ARM ToRs under different names.
