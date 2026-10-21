<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Diagnose a lab

Start with the command's error and any `hint:` it prints. Capture the manifest
path, failing command, and relevant output so the failure can be reproduced.

## Check the host

Run `vm doctor` to check host readiness. Follow [host setup](installation.md)
if it reports a problem.

## Check the stack

```sh
vm stack validate -f examples/port-publish/vm.yaml
vm stack config -f examples/port-publish/vm.yaml
vm stack ps -f examples/port-publish/vm.yaml
```

Replace the manifest path for another lab. A missing image requires an explicit
build or image acquisition; a missing managed parent must be acquired first.
Read [image build logs](../subcommand-debug-logs.md) when a recipe fails.

## Check a published service

For the first-VM tutorial:

```sh
vm publish list publish-nginx
vm shell publish-nginx -- curl --fail http://127.0.0.1:80/
curl --fail http://127.0.0.1:8888/
```

If the guest request fails, investigate nginx inside the guest. If only the
host request fails, check that the publication exists, the requested host port
is available, and the guest service listens on a wildcard or egress address.
The machine must have egress enabled.

Review logs before sharing them: build failures can include command arguments
and environment-specific paths. The detailed logging reference describes the
optional sensitive debug artifacts and their cleanup.
