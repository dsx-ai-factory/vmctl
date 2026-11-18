<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. -->
<!-- SPDX-License-Identifier: MIT -->
# BMC virtual-media execution checkpoint

Run in the disposable nested KVM development VM from the deploy-vmctl-vm skill.
Install the Core and its matching vm-bmc-virsh in PATH, select the inner daemon
with VM_STATE_DIR, and import library/ubuntu-26.04-amd64:latest.

```sh
VM_BMC_VIRSH=$(command -v vm-bmc-virsh) \
VM_CHECKPOINT_TEST_OUTPUT=/private/new-evidence-directory \
  bash integration/stack-freeze-media/test.sh
```

The fixture imports two immutable payloads through the BMC's managed media CLI,
inserts them, and restarts the target normally to apply its media attachments.
It captures both guests, removes the stack, restores it, and verifies unchanged
boot ID/RAM, both guest block-device serials, bytes and read-only access, plus
the BMC's inserted-media catalog. Cleanup removes both guests on every exit.
