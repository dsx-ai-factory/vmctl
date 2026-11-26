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

Stage the output in a disposable recipe directory. Set WIC to the completed raw disk and STATE to a vmctl state directory containing library/ubuntu-26.04-arm64:latest for the two target fixtures. Use the vm binary matching that state's daemon.

```sh
mkdir -p "$WORK/recipe/inputs" "$WORK/recipe/output"
cp arm64/build/Image.pkr.hcl "$WORK/recipe/"
qemu-img convert -f raw -O qcow2 "$WIC" "$WORK/recipe/inputs/openbmc.qcow2"
qemu-img check "$WORK/recipe/inputs/openbmc.qcow2"
vm --state-dir "$STATE" image build -t library/openbmc-arm64:dev "$WORK/recipe"
python3 tests/standalone.py --state-dir "$STATE" --image library/openbmc-arm64:dev
```

The test creates a uniquely named bound BMC, unbound BMC, target and control VM with zero NICs. It verifies unbound startup refusal and uses authenticated guest-local HTTPS over vmctl's SSH transport. After ForceOff and On it checks both the Redfish system resource's PowerState and the actual state of the target and control VMs. It removes its stack on exit. To exercise the D-Bus property contract without VMs, run tests/power_bus.py under dbus-run-session with dbus-next 0.2.3 installed.

## Third-party licenses

The OpenBMC archive is pinned and checksum-verified in prepare.sh. Upstream
build metadata, the kernel, bmcweb, Phosphor services and other packages
retain their respective licenses. BitBake generates the package license
manifest and SPDX image SBOM alongside the build outputs.
