<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo DPF bare-hardware lab

A prepared NICo/DPF control plane, an FRR ToR, and two modeled systems by default:
each has a tenant host, an ARM64 DPU, and two BMCs. [vm.yaml](vm.yaml) defines
the default 10 VMs. Hosts and DPUs start with empty disks and use native discovery,
provisioning, and tenant allocation.

Set `NICO_LOCAL_HOST_COUNT` to choose 2–8 systems before a fresh deployment.
The upper limit is the single ToR's 16 managed NIC slots; each DPU needs two.
Each adds a host, DPU, two BMCs, one mlx5 device, and two ToR uplinks. The scripts
render `output/stack.yaml` from `vm.yaml` and retain its count for later commands;
Python 3 with PyYAML is required. This is not live scaling: change the count
only after teardown. Count changes alone do not require rebuilding images.
The rendered DPUs use TCG with CPU model `max` on x86 hosts so DOCA OVS has
the required ARM atomics; native ARM hosts use KVM with CPU model `host`.

The only device path is mlx5: each logical device attaches to its host on
`host`, and to its DPU on both `dpu` (client) and `server`. Both clients use the
stock Linux `mlx5_core` driver. Official MFT handles the implemented device
operations; the DPU keeps CLI adapters for the remaining lab board operations. The DPU's
`nico-local-mlx5.service` reads the device snapshot at startup and on changes,
then connects `mlx5h0` to `br-vpc` and `mlx5hN` to `br-vf(N-1)`. DPF owns
intercept patches and service chains; HBN owns tenant routing.

Implemented NIC settings, privilege mode, and the unique MAC prefix live in
the logical device's VMD filesystem. There is no guest copy of those settings
or synthetic PF/VF transport.
Recreate old stacks and rebuild images; the old path is removed.
The stack uses format 0.5. Host and BMC builds are declared under each VM's
`image.tag` and `image.build.path`; there is no top-level `images` section.

The [CLI adapter boundary](MFT.md) preserves board inventory, provisioning,
and external uplink behavior outside the mlx5 implementation.
The board profile remains BlueField-3; the modeled PCI function currently uses
the BlueField-2 identity. These are separate parts of this software lab.

The latest Spark E2E run passed BFB installation, TLS bootstrap, network and
NVConfig operations, and enrolled both DPU nodes as Kubernetes Ready. It used
the persisted PCI VPD serial and native `phys_switch_id`. The DPU agent uses
`--skip-vf-mac` because this device owns persistent VF MACs; DPF's hardware-only
operation assumes fixed BlueField PCI addresses and `smart_nic` sysfs.

The DPU OS discovers `max_local_SFs` through stock `devlink` and creates that
native Ethernet SF pool. This device exposes 63 SFs, matching NICo's selected
flavor: 33 service endpoints (HBN 17, DHCP 15, metadata 1) plus its 30-SF reserve.
Before enrollment, the workflow counts the selected service-chain endpoints
and rejects a flavor that cannot cover them. It preserves NICo's SF policy. The
SR-IOV device plugin selects native auxiliary SFs without requiring RDMA. The
DPU agent uses its supported `--skip-sf-config` option because the OS owns that
pool; DPF's hardware SF operation assumes a fixed BF3 PCI address and rebinds
functions without restoring the Ethernet profile. DPF still owns allocation,
CNI attachment and service chains. HBN reads native kernel parent metadata.
The OS configures one combined queue per SF before bringing it up at MTU 9216,
so receive-buffer memory does not multiply by every guest CPU for all 63 SFs.
The boot-pool regression runs the real helper under the service's startup
deadline in a disposable triple-attachment stack. It also brings up the parent
ports at their driver-reported maximum channel counts:

```sh
MLX5_STACK=/path/to/test-stack.yaml bash examples/nico-local-dpf/tests/native-sfs/live.sh
```

Use the standalone test catalog and matching installed `vm`. `MLX5_STACK`
must select a triple-attachment stack with an eight-CPU, 8 GiB DPU to match
this example; the lightweight standalone fixture is too small for this test.

The latest full run completed first boot, enrolled both DPUs, and advertised
32 native SFs through the stock device plugin. It exposed the insufficient
pool size; the model now matches the original 63-SF profile. It required manual
DPU power-on after NICo's external host reset: each BMC powers one VM, so a host power cycle does not also power its
separate DPU VM. Full forwarding with the larger pool is under validation.

Activating saved PCI settings also requires a host power cycle; the reset
adapter reports pending settings and does not acknowledge an unperformed NIC reset. The
[device integration test](tests/mlx5-device/README.md) proves forwarding and
recovery independently; it does not prove DPF provisioning.

## Run

Use the installed `vm` from PATH, its matching user daemon, and working KVM.
Confirm the client/daemon paths match before VM operations:

```sh
command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
```

Install missing build dependencies with `sudo vm host deps --install --build-tools`.
Build the [packaged CNI image](cni-image/README.md), then from the repository root:

```sh
export NICO_LOCAL_OVS_CNI_ARTIFACTS=/absolute/path/to/cni-build-output
export NICO_LOCAL_MFT_ARM64_DEB=/absolute/path/to/mft_4.34.1-25_arm64.deb
# On an x86 host, also supply NICO_LOCAL_MFT_HOST_DEB for AMD64 and an
# aarch64-linux-gnu-gcc compiler (or set NICO_LOCAL_ARM64_CC).
./examples/nico-local-dpf/run.sh
```

`run.sh` prepares the images/lab, enrolls hardware, provisions and verifies
DPF, then configures tenants. An optional argument or `NICO_VERSION` selects
a tag/full commit; the argument wins.

`NICO_LOCAL_DPF_ENROLL_WAIT_SECONDS` sets the per-DPU node-enrollment deadline
(default 3600 seconds for emulated ARM). Queries are bounded, progress is
reported periodically and on phase changes, and DPF errors fail early.
`NICO_LOCAL_DPF_WAIT_SECONDS` sets DPU readiness and service waits (default
2700 seconds). The run logs UTC stage timings and both DPUs' provisioning
milestones; these are high-level observations, not CPU profiles.
`NICO_LOCAL_VPC_WAIT_SECONDS` bounds each host's discovery and initialization
waits and each tenant resource's readiness wait (default 600 seconds). DPU
readiness can precede host discovery, so allocation refreshes the REST inventory
until each host appears and finishes initialization before requesting an instance.

For the full test flow, use `test.sh` instead of starting a second run:

```sh
./examples/nico-local-dpf/test.sh
```

It runs local regressions, provisioning, firmware/media/power checks, tenant
traffic and control-plane restart recovery. Confirm earlier tests have stopped
before starting another. Successful runs remove the lab unless
`NICO_LOCAL_KEEP=true`; failures retain it for diagnosis. Clean up with:

```sh
./examples/nico-local-dpf/down.sh
```

## Ownership and boot flow

NICo/DPF run pinned upstream software. Go shims under [src/](src/) model only
board inventory, the fixed software board profile, external uplinks, and
protocol-preserving reachability. Supported NIC operations pass through the
pinned vendor MFT package. Native controllers own joins and controller status.
The only authorized downstream source patches are the five distinct
[bmc-mock patches](../../library/bmc/bmc-mock/README.md).

Host firmware chainloads NICo's unchanged ARM iPXE NBP; its embedded script
calls NICo's boot API to select Scout, imager or tenant boot. DPF's Redfish
update selects the exact BFB/config; the BMC boots installer media once,
the installer writes the DPU OS, and the installed OS consumes DPF's seed.
Native agents perform discovery and cluster enrollment.

The lab BFB contains an LZ4-compressed tar of the raw disk, a checksum manifest,
and readable DPF inventory. QCOW2 conversion runs once in the image build;
the Go DPU installer stream-decompresses with Linux direct I/O, flushes the disk,
and verifies the raw bytes by reading them back. Interrupted HTTP downloads resume
using validated byte ranges; existing gzip BFBs remain readable.

Native HBN/NVUE/FRR own routing; DPF/SFC own service chains and Argo owns their
workloads. The legacy NVUE mock is disabled. Example-owned packaging is shared
between the main deployment and focused tests:

| Artifact | Hardware accommodation |
|---|---|
| [HBN chart](src/hbn-chart/README.md) | Discovery mounts and native HBN initialization/probes |
| [Hardware-consumer chart](src/dpu-hardware-chart/README.md) | Native SFC/device-plugin access to native sysfs and OVS sockets |
| [OVS CNI image](cni-image/README.md) | Native SF software ports and uplink MTU headroom |

## Images and configuration

Build time prepares controllers, charts, registry content, cluster configuration,
OS artifacts and shims. First boot supplies launch addresses, refreshes
address/time-bound certificates and signed payloads, and starts prepared
workloads. Known lab credentials remain unchanged.

The control-plane image publishes/selects the CNI and example charts; first
boot restores selection before discovery. Provisioning also reasserts the
agent's chart-owned settings through a Kubernetes DaemonSet patch, without
changing NICo source. For separate provisioning/verification commands, export
`NICO_LOCAL_OVS_CNI_IMAGE` from the guest file
`/usr/share/nico-local/ovs-cni/cni-cluster.ref`.

The single-node API uses Kubernetes `Recreate` rollout configuration, reapplied
after image-owned Helm upgrades. Its upstream chart source is unchanged.

Treat images like Docker images: explicitly rebuild changed parents with
`vm image build`, then their children. A child never rebuilds its parent.
Changes outside a build directory (including shared chart/Go source) can
require an explicit force rebuild. Local edits do not update running VMs.

The management deps image enables Multus. DPU images start with loopback-only
`99-loopback.conf`; DPF installs `00-multus.conf` with its Flannel delegate.
Do not install a competing standalone Flannel CNI configuration.

The example DPU image disables `needrestart` kernel-upgrade inspection, which
is slow under ARM emulation. Service/library checks remain enabled, but this
lab no longer reports pending kernel upgrades through `needrestart`.

Each tenant host and DPU receives 8 GiB of RAM. The tenant-host budget includes
the native Scout PXE loader and its in-memory root filesystem.

## Networking and limits

Admin uses `192.168.49.0/24`; OOB uses `192.168.50.0/24`.
Each host's /31 peers with its DPU. Two independent uplinks per DPU peer with the
[stock-FRR ToR](../../library/network/tor/README.md) using unnumbered BGP/EVPN.
NICo assigns tenant networks and VTEPs; the ToR does not terminate tenant VNIs.
Its fabric-port network configuration precedes the generic runtime DHCP rule,
and the ToR parent preserves FRR's routes and next hops when networkd restarts.
The DPU leaves native mlx5 endpoints and representors unmanaged by networkd;
DPF and CNI own them. This prevents the runtime DHCP rule from acquiring tenant
leases on representors and diverting NICo API traffic from the OOB interface.

Modeled uplink CNI MTU is requested MTU + 50 for IPv4 VXLAN; tenant MTU is
unchanged. Physical HBN uplinks use 9216; mlx5 host functions support MTU 1500.
Validate that NICo advertises a tenant MTU no greater than 1500:
the automated tenant verifier's 1500-byte pings do not prove jumbo/SSH success.
Tenant allocation and traffic checks use hosts 1 and 2; additional hosts are
enrolled and DPF-verified but left unallocated. Third-host isolation is not tested.

PCI functions use real guest DMA and MSI-X through the device framework.
This does not model physical sanitization, DPDK/DOCA offload performance, routed ACL/security-group
enforcement, or tenant in-band API access through the ToR. VRF isolation is
not proof of ACL enforcement.

## Debug and focused tests

| Endpoint on the VM host | Service |
|---|---|
| `https://nico-api.nico-local.test:18443/admin/` | NICo UI |
| `http://127.0.0.1:18388/` | REST API |
| `http://127.0.0.1:18082/` | Keycloak |
| `http://127.0.0.1:18088/` | Temporal UI |

If the stack publishes different host ports, set `NICO_LOCAL_REST_API` to the
REST URL including `/v2/org/ncx/nico`, and `NICO_LOCAL_KEYCLOAK_ORIGIN` to the
Keycloak origin. Preparation, enrollment, and tenant allocation use these
endpoints; the variables do not change the stack's port mappings.

Resolve `nico-api.nico-local.test` to `127.0.0.1`. DPU console/SSH login:
`vm` / `nico-local`, passwordless sudo, direct root login disabled.
Use `vm machine console nico-local-dpf-dpu-1`.

Focused workflows: [CNI attachment](cni-attachment/README.md),
[upstream HBN tests](hbn-upstream/README.md). These have narrower acceptance
criteria than the full lab.

The [fabric routing regression](tests/fabric-routing/README.md) uses two FRR
peers to verify learned kernel routes and bidirectional traffic across networkd
reconfiguration and restart, without restarting FRR or deploying NICo.

The [SimX experiment](simx/README.md) prepares standalone ECPF or paired
host/DPU configuration and probes native mlx5 inventory. Runtime integration
and functional SimX compatibility remain unverified.

Both [zero-trust and trusted-host flavor YAMLs](flavors/README.md) are included
under `flavors/`. NICo continues to select its generated zero-trust flavor.
Trusted-host provisioning remains experimental; the
[investigation](trusted-host-investigation.md) records the remaining requirements.

This disposable lab contains known credentials and signing material.
Do not expose it to untrusted networks or publish its images to an untrusted registry.
