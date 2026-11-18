<!-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. -->
<!-- SPDX-License-Identifier: MIT -->
# Connected-stack checkpoint acceptance

Run in the disposable nested KVM host described by the `deploy-vmctl-vm` skill,
using the compatible Core under test from PATH and selecting its state through
`VM_STATE_DIR`. Import `library/ubuntu-26.04-amd64:latest` first.

```sh
VM_CHECKPOINT_TEST_OUTPUT=/private/new-group-evidence \
  bash integration/stack-freeze-group/test.sh
```

The fixture starts two 1 GiB guests in independently keyed stacks sharing a
fabric-owned network and the default egress network. It verifies traffic,
captures both stacks in one coordinated group, removes the originals, restores
the group and verifies each guest's boot ID, RAM marker, interface identity,
address and bidirectional fabric traffic. Both stacks are always cleaned up.
The caller owns the private evidence directory and must remove its RAM/disk
checkpoint after inspection.
