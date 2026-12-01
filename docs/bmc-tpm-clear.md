<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Clear the bound host's virtual TPM

A BMC can run `vm-bmc-virsh tpm-clear-on-reset power-target` to request
a TPM2_Clear on its bound host. The host must have a configured virtual TPM.
The daemon identifies the BMC by its vsock peer CID. The request accepts no
machine ID or filesystem path.

A successful reply acknowledges a pending request. The running guest keeps
using its current TPM state until the next cold start. A guest-only warm reboot
can leave the emulator running. Restoring saved execution from a checkpoint
preserves the TPM state and leaves the clear request pending, even though it
starts a new emulator. On the next cold start, vmctl performs TPM2_Clear before
starting the guest, including when that start leaves the guest paused. A failure
blocks startup and leaves the request pending for retry. Repeated pending
requests coalesce.

Clearing destroys owner-created TPM data and affects access to sealed secrets.
The TPM retains its endorsement identity and manufacturer certificates.
