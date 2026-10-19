<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Netris bootstrap qualification

Use the installed `vm` matching its daemon. The recipe requires the pinned
public installer file recorded in [build results](../../build-results.md).
On ARM, this builds an amd64 Ubuntu guest with TCG:

```sh
PKR_VAR_netris_installer_file=/absolute/path/netris-installer.sh \
  bash examples/nico-netris/build-image.sh nico-netris/netris-controller-bootstrap \
    examples/nico-netris/netris-controller/build
```

The image contains the installer, not an initialized Netris database. First
boot creates a unique administrator password in the root-only guest file
`/var/lib/netris-bootstrap/admin-password`. Installer output remains in the
root-only `install.log` in that directory. Do not publish either file in logs
or capture the enrolled guest as a reusable image.

The installer starts after cloud-init from `cloud-init.target`. Check the
ordering regression with:

```sh
python3 examples/nico-netris/tests/netris-bootstrap/test-ordering.py
```

Start the disposable 8-vCPU, 8-GiB TCG guest, leaving headroom for the host.
The stack overrides the image CPU default; the initial four-vCPU test
experienced Kubernetes and database probe timeouts:

```sh
vm stack -f examples/nico-netris/tests/netris-bootstrap/vm.yaml up
vm shell nico-netris-bootstrap-test -- sudo systemctl show \
  netris-bootstrap.service -p ActiveState -p SubState -p Result
vm shell nico-netris-bootstrap-test -- sudo kubectl get pods -A
vm shell nico-netris-bootstrap-test -- sudo /usr/local/libexec/netris/ready.sh
```

The last command succeeds only after installation, deployment availability,
and a local HTTPS response. Run the full completion regression after the
bootstrap service finishes:

```sh
bash examples/nico-netris/tests/netris-bootstrap/test-readiness.sh
```

This catches failure to create the completion marker, including the earlier
unsupported `kubectl rollout status --all` invocation. The bootstrap now uses
`kubectl wait --for=condition=Available deployment --all`, supported by the
vendor's Kubernetes version. API authentication, switch enrollment, and VPC
traffic require separate acceptance. This assumes installation without a
license; successful installation would not establish licensing terms.

The pinned chart gives Graphite and the web backend HTTP liveness checks
without a startup allowance. In the spark2 TCG experiment, those checks killed
containers before their HTTP listeners became available. The optional test-only
adjustment below adds a ten-minute startup window and ten-second HTTP timeouts,
retaining the vendor HTTP paths and readiness/liveness checks:

```sh
vm shell nico-netris-bootstrap-test -- sudo python3 - \
  < examples/nico-netris/tests/netris-bootstrap/emulation-probes.py
```

Run it after the installer creates the chart resources. It updates Kubernetes
workloads and rolls their pods; it does not alter the reusable image or vendor
chart. Helm upgrades can replace these changes. Success with this adjustment
must be recorded as a tuned emulation result. If the Graphite StatefulSet is
waiting for its unhealthy old pod instead of advancing to the patched revision,
replace that disposable pod after applying the adjustment:

```sh
vm shell nico-netris-bootstrap-test -- sudo kubectl -n netris-controller \
  delete pod netris-controller-graphite-0 --wait=false
```

The test publishes guest HTTPS at host loopback port 18444. When finished,
remove its guest and publication, retaining the reusable local image:

```sh
vm stack -f examples/nico-netris/tests/netris-bootstrap/vm.yaml down --force
```
