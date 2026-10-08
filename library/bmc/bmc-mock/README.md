<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Pinned NICo `bmc-mock`

NICo's Apache-2.0 `bmc-mock` lives in the public
[`NVIDIA/infra-controller`](https://github.com/NVIDIA/infra-controller) workspace.
This directory owns the exact source revision and the small downstream changes
used by the reusable BMC image:

- [`source.env`](source.env) pins the full `infra-controller` commit SHA, its
  immutable GitHub archive URL, and the archive SHA-256 digest.
- [`configurable-dpu-firmware.patch`](configurable-dpu-firmware.patch) adds five
  generated-machine CLI options and keeps the generated host and DPU firmware
  views aligned.
- [`persistent-libvirt-boot-order.patch`](persistent-libvirt-boot-order.patch)
  synchronizes persistent Redfish boot order with the bounded libvirt backend
  and reapplies the effective order before every boot-capable power action.
  Its regression covers consecutive network-first restarts.
- [`once-libvirt-boot-override.patch`](once-libvirt-boot-override.patch) disarms
  a one-time override after a successful external boot command and restores
  the persistent boot order. It covers every boot-capable power action, the
  following disk boot, continuous overrides, failed resets, and power-off.
  This is separate from persistent boot-order synchronization: the external
  callback backend does not receive the simulator's `BootCompleted` event.
- [`dpu-config-media.patch`](dpu-config-media.patch) exposes the generated DPU's
  read-only `ConfigCd` device when the libvirt callback backend is active. The
  BMC virsh shim translates that callback into the daemon's target-scoped
  virtual-media protocol; ordinary internal simulation remains unchanged.
- [`hpe-warm-reset.patch`](hpe-warm-reset.patch) maps HPE Redfish
  `GracefulRestart` requests to the backend's `ForceRestart`, matching
  [iLO's documented reset behavior](https://servermanagementportal.ext.hpe.com/docs/redfishservices/ilos/ilo5/ilo5_304/ilo5_computersystem_resourcedefns304#actions).
  NICo's HPE client uses `GracefulRestart` for a warm reset; the mock now issues
  `virsh reset`, which the VM shim forwards as `ForceRestart` without waiting
  for guest shutdown. The regression exercises the Redfish-to-backend path
  for HPE, Dell, and a BlueField in an HPE host, including graceful shutdown.
- [`persistent-accounts.patch`](persistent-accounts.patch) adds versioned account
  storage and Redfish username updates. The BMC library launcher stores accounts
  in `/var/lib/vm-bmc-mock/accounts.json` on the guest disk and mounts that
  directory into each replacement container. Password and username changes
  survive service restarts and reboots of the same BMC VM.
- [`image-reference.sh`](image-reference.sh) derives the default example tag
  from the upstream commit with a fixed `-vm` suffix and no revision counter.
- [`build.sh`](build.sh) downloads only the pinned archive, verifies its digest,
  applies all patches with fuzz disabled, and builds the OCI image from that
  exact workspace.

[`boot-once-virtual-media.patch`](boot-once-virtual-media.patch) is a separate
feature patch. With the `vm:///system` backend, an inserted ConfigCd reports its
opaque ID under `Oem.VM.MediaId`. The explicit action
`VirtualMedia/ConfigCd/Actions/Oem/VM.BootOnce` requires both `Image` and `MediaId`,
selects that exact medium, and starts or resets the target without changing its
ordinary Redfish boot policy. It explicitly cancels a pending network-once
request before selecting media; a different pending medium is rejected.
Retries acknowledge a matching reserved or started
attempt without another reset; uncertain attempts require operator inspection.
Other libvirt backends do not gain this VM-specific action's behavior.

The pinned upstream source can be read directly at
[`cefabca687c50384d52161eea744349b947fb7ba`](https://github.com/NVIDIA/infra-controller/tree/cefabca687c50384d52161eea744349b947fb7ba/crates/bmc-mock).
The firmware portion uses `DpuFirmwareVersions`, which already exists in
upstream `bmc-mock`. The boot-order portion closes a gap in the existing
libvirt backend: initial and patched persistent `BootOrder` selections now
reach the configured `virsh` adapter, and disabling a temporary boot override
restores that persistent selection.

The added options are:

```text
--dpu-bmc-firmware VERSION
--dpu-uefi-firmware VERSION
--dpu-bsp-firmware VERSION
--dpu-cec-firmware VERSION
--dpu-nic-firmware VERSION
--account-state-file PATH
```

Account persistence applies to a single generated BMC; the option cannot be
combined with archive routing or IPMI simulation. Without the option, account
state remains in memory. A missing file initializes the profile's default
account. Invalid, unsupported, or unreadable saved state stops startup rather
than resetting credentials. Updates replace a mode-0600 file atomically and
sync the file and parent directory before returning success. The guest state
directory has mode 0700; the stored passwords are simulator credentials in
plaintext and must be treated as sensitive.

The state belongs to the guest disk: deleting and recreating the VM resets it.
Existing guests need the updated launcher and rebuilt mock image together;
changes lost before this update cannot be recovered. This patch persists
accounts only, not firmware, BIOS, sessions, or other simulator state. Account
PATCH accepts `UserName`, `Password`, or both; unsupported fields and invalid
types are rejected instead of silently ignored. Account creation remains an
upstream limitation and is outside this change.

The source regressions cover authenticated account updates, state reload into a
new BMC router, partial updates, guest isolation, invalid saved state, and storage
failures. For a reboot check, copy
[`probe.py`](../tests/account-persistence/probe.py) into a disposable host BMC
guest running the rebuilt image. Run `sudo python3 probe.py prepare --rename`,
reboot that BMC with `vm restart <bmc>`, then run
`sudo python3 probe.py verify` in the guest. The probe checks a changed guest boot
ID, acceptance of the new credentials, and rejection of the factory credentials
through Redfish session creation. Standalone mock routes do not enforce Basic
authentication; session creation checks the account store in either mode. This
patch preserves that existing authentication policy.
It intentionally leaves the test account changed; remove the disposable VM
after testing. Omit `--rename` to isolate password persistence on the old image.

The NICo lab invokes the builder inside its `vm image build`; the derived image
reference for its embedded registry is:

```sh
./library/bmc/bmc-mock/image-reference.sh localhost:32000/nico
```

Run the source-level regression without building a VM or OCI image with
`./library/bmc/bmc-mock/test.sh`.

Updating the pin requires an intentional change to the commit, URL, and digest
in `source.env`, rebasing the distinct patches onto that snapshot, and running
the patched Rust regression tests. Patch changes keep the same `-vm` tag.
Explicitly rebuild the parent image that packages the changed BMC, then its
children, and republish the OCI image. Treat these layers like Docker images:
building a child does not rebuild changed parent source. Existing BMC guests
can retain the previously pulled image under the same tag; a fresh deployment
must use the rebuilt artifacts. An archive or source mismatch fails instead
of silently building a different `bmc-mock`.
