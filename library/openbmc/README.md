<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# ARM64 OpenBMC prototype

The candidate runs OpenBMC's bmcweb and Phosphor services on qemuarm64 with an EFI system partition. The vmctl power provider forwards OpenBMC D-Bus host and chassis transitions to the existing vm-bmc-virsh shim. Startup checks the daemon's power binding. The guest reads its vmctl NoCloud configuration drive, installs the managed SSH public key for root, and exposes SSH on vsock port 22.

The Redfish fixture sets BMC_ROOT_PASSWORD_HASH to a newly generated SHA-512 crypt hash. On first provision the guest applies that hash to root. Later restarts preserve password changes. The candidate currently targets the generic single-system power workflow. Hardware inventory profiles, persistent-account migration, virtual media, and firmware operations need separate qualification.

## Build on an ARM64 host

Set WORK to a dedicated build directory and CORE to a compatible vmctl source tree with the github.com/NVIDIA/vmctl module path. Run these commands from library/openbmc. The preparation script checks the pinned upstream archive and builds the static ARM64 power shim. The builder container uses UID 1000 and requires a writable WORK directory.

```sh
./prepare.sh "$WORK" "$CORE"
docker build -t vmctl-openbmc-dev:local - < Dockerfile
docker run --rm --security-opt seccomp=unconfined --security-opt apparmor=docker-default \
    -v "$WORK:/work" vmctl-openbmc-dev:local bash /work/build.sh
```

BitBake writes the WIC disk under build/tmp/deploy/images/qemuarm64 in WORK. The first build compiles the Yocto toolchain. Keep the build directory for subsequent builds. The source archive omits version-control metadata, so the upstream os-release parser can warn about git describe.

## Package and exercise the candidate

Stage the output in a disposable recipe directory. Set QCOW2 to the completed vmctl-openbmc-qemuarm64.wic.qcow2 disk and STATE to a vmctl state directory containing library/ubuntu-26.04-arm64:latest for the two target fixtures. Use the vm binary matching that state's daemon.

```sh
mkdir -p "$WORK/recipe/inputs" "$WORK/recipe/output"
cp arm64/build/Image.pkr.hcl "$WORK/recipe/"
cp "$QCOW2" "$WORK/recipe/inputs/openbmc.qcow2"
vm --state-dir "$STATE" image build -t library/openbmc-arm64:dev "$WORK/recipe"
python3 tests/standalone.py --state-dir "$STATE" --image library/openbmc-arm64:dev
```

The default test creates a uniquely named bound BMC, unbound BMC, target and control VM with zero NICs. Pass `--bluefield3` to attach the bound BMC to an isolated network and verify its profile inventory. It verifies unbound startup refusal and uses authenticated guest-local HTTPS over vmctl's SSH transport. After ForceOff and On it checks both the Redfish system resource's PowerState and the actual state of the target and control VMs. It removes its stack on exit. To exercise the D-Bus property contract without VMs, run tests/power_bus.py under dbus-run-session with dbus-next 0.2.3 installed.

## Third-party licenses

The OpenBMC archive is pinned and checksum-verified in prepare.sh. Upstream
build metadata, the kernel, bmcweb, Phosphor services and other packages
retain their respective licenses. BitBake generates the package license
manifest and SPDX image SBOM alongside the build outputs.

## Selecting a board

A single disk includes the shared BMC services and the `vmctl-profile-bluefield3`
data package. A BMC with no selected profile exposes generic OpenBMC inventory.
Set these environment variables on the **BMC VM** for a BlueField-3 DPU:

| Variable | Value |
| --- | --- |
| `BMC_HARDWARE_PROFILE` | `bluefield3` |
| `BMC_DPU_BMC_FIRMWARE` | Optional modeled BMC version exposed in the BMC_Firmware inventory entry |
| `BMC_DPU_SERIAL` | Serial of the bound DPU |
| `BMC_DPU_PF0_MAC` | MAC configured on the DPU's host-facing physical function |
| `BMC_DPU_OOB_MAC` | MAC configured on the DPU OS out-of-band interface |

Configure the BMC's own MAC in its stack NIC definition. The Ethernet interface
under Redfish Managers belongs to the BMC; the one under Systems belongs to
the bound DPU. The profile exposes read-only DPU-mode inventory. The power
provider controls the bound VM through vmctl, and a manager reset reboots the
BMC guest.

The BlueField manager is `/redfish/v1/Managers/Bluefield_BMC`. Its truststore uses the Phosphor Certificate Manager.

The BlueField system links to `/redfish/v1/Systems/Bluefield/SecureBoot` while the firmware provider owns its D-Bus name.
On GET, bmcweb reads two boolean properties from a system-bus provider in
the BMC guest. The service name is `com.nvidia.Vmctl.TargetFirmware`, the
object path is `/com/nvidia/Vmctl/TargetFirmware`, and the interface is
`com.nvidia.Vmctl.SecureBoot`. The provider must report the bound DPU's
configured setting in `Enabled` and its last boot state in
`CurrentBootEnabled`. A missing provider yields HTTP 503. The standalone
BlueField test supplies a temporary provider to exercise this interface.
A provider backed by the target firmware is still required for deployment.

### DPU OS installation in the virtual BlueField profile

The board accepts the BlueField host and manager RShim selection requests over
Redfish. The selection is persistent and exclusive. This virtual profile uses
vmctl boot-once media to deliver the installer to the bound DPU.

To enable the DPU OS SimpleUpdate delegate, set `BMC_DPU_BFB_REGISTRY` to the
DPF registry's host and port, and `BMC_DPU_INSTALLER_SHA256` to the expected
SHA-256 of its EFI installer template. Serve that template at
`/bfb/vmctl-installer.img` on the same registry. The template must implement
the virtual DPU installer's `/NICO/REQUEST.JSON` and link-local status protocols.
Size the guest's temporary storage for two copies of the template during media
insertion. The BFB itself streams from the registry to the DPU.

The delegate prepares DPF's selected BFB and per-device configuration, boots
the bound target through the existing vmctl media and power interfaces, and
reports progress through Redfish TaskService. Completion requires the booted
target to report the matching installation request identifier.


### Virtual host identity

For a modeled HPE ProLiant DL380a Gen11 host, select
`BMC_HARDWARE_PROFILE=hpe_proliant_dl380a_gen11` and set `BMC_HOST_SERIAL` to
the bound host’s chassis serial. The profile supplies the Redfish service-root
vendor, system and chassis inventory, and the manager’s disabled virtual NIC
state. This profile exposes the network IPMI service on management interface
`eth0` (UDP 623). Its Redfish control is
`/redfish/v1/Managers/1/NetworkProtocol`, property `IPMI.ProtocolEnabled`.
For LAN+ access, set the password of an IPMI-capable account through the
account service. The initial SHA-512 login hash cannot supply the RMCP+ key.
Run `tests/standalone.py --image IMAGE --host-profile` to exercise the host
inventory and service control on an isolated network.

On installer-enabled BlueField boards, the system’s `BootProgress.OemLastState`
reports `OsIsRunning` after the installed guest confirms the current request ID.
The board reads UEFI and BSP versions from the selected virtual BFB’s
software inventory and publishes them under Redfish FirmwareInventory once
the matching installed guest confirms boot.

BlueField BIOS settings expose the modeled host privilege level and embedded
CPU mode. PATCH `/redfish/v1/Systems/Bluefield/Bios/Settings` to stage them.
GET on that resource returns pending values. GET on `/Bios` returns active
values after a bound-target start or reset through the BMC. The virtual
settings describe the modeled board and do not implement hardware isolation.
The BlueField profile accepts string writes to `CurrentUefiPassword` and
`UefiPassword` for client compatibility. It discards both values and returns
empty strings on active and pending reads. Firmware credentials are unaffected.
The system settings resource accepts a one-time UEFI HTTP boot override and
arms network boot on the bound target. The target firmware selects its enabled
network protocol. Configure the target with HTTP-only netboot when required.

### Simulated BIOS attributes

Set `BMC_SIMULATED_BIOS_ATTRIBUTES` in an individual BMC's environment to a
JSON object of additional string fields. For example, use the following vmctl
environment entry to model the HPE mock's virtualization setting.

```yaml
BMC_SIMULATED_BIOS_ATTRIBUTES:
  value: '{"IntelProcVtd":"Enabled"}'
```

The active and pending BIOS resources expose these fixed values. Writing the
configured value succeeds. A conflicting write rejects the entire PATCH.
Built-in board attributes keep their existing handlers. These fields describe
simulated Redfish state and have no effect on the bound VM's hardware.

The HPE host profile expects the bound host's UEFI firmware and boot NIC to
support IPv4 DHCP and automatic HTTP boot. It exposes `Dhcpv4=Enabled` and
`HttpSupport=Auto` as fixed board capabilities. Selecting the network device
for a boot is a separate operation. When qualifying another firmware or NIC,
check that UEFI obtains a DHCP address and loads the HTTP boot URI over that NIC.

Set `BMC_HOST_BOOT_MAC` on the HPE BMC to the MAC of the bound host's
network boot interface. The host advertises that interface and its disk in
Redfish BootOptions. Standard BootOrder and the HPE BIOS boot resource read
and update the same persistent vmctl policy.
