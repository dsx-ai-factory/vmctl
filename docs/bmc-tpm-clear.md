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

Stack snapshots preserve the pending clear alongside the TPM state and restore
it before loading guest execution, including when transferred to another host.
Resuming saved execution defers the request until a subsequent cold start.
Snapshots without a pending-clear marker restore without a clear request;
requests omitted by older snapshot writers cannot be recovered from the bundle.

The offline helper uses platform authorization to send TPM2_ClearControl(NO),
then TPM2_Clear and TPM2_Shutdown. This enables the requested clear even if the
guest previously set the TPM's disableClear flag. A failure to re-enable clearing
blocks startup and leaves the clear request pending for retry.

If a clear fails, the startup error identifies the TPM state directory, the
failed operation and its underlying cause, and whether the request remains
pending. Missing executables, permission failures and timeouts include a
specific recovery hint. Correct the reported host problem and retry the
machine's cold start; it attempts the pending clear again before booting.
If clearing succeeded but removing or synchronizing the pending request failed,
the error identifies that later failure. A subsequent attempt may clear again.

Clearing destroys owner-created TPM data and affects access to sealed secrets.
The TPM retains its endorsement identity and manufacturer certificates.
