<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Extend a lab with MicroK8s

This example turns an Ubuntu VM into a single-node MicroK8s host, deploys an
nginx workload, and makes its HTTP service available on the host at
`127.0.0.1:8889`. The guest's Kubernetes `NodePort` listens on port `30080`; the
stack publishes that port through vmctl.

The image installs MicroK8s 1.35 from Canonical's stable snap channel. Each
build waits for MicroK8s to become ready, then resets its generated cluster
state so the running VM initializes with its own network identity. See the
[MicroK8s installation guide](https://microk8s.io/docs/getting-started) for the
installation method and [cluster guide](https://microk8s.io/docs/clustering) if
you want to extend this single-node lab to multiple VMs.

The example needs a Linux host with vmctl set up, internet access for the image
build and workload image pull, and at least 4 GiB of memory available to the
guest. KVM is strongly recommended because MicroK8s and its workload are slow
under software emulation.

From the core repository root, start the lab and verify the web service:

```sh
./examples/microk8s/run.sh
```

Open <http://127.0.0.1:8889/> to see the nginx welcome page. The stack's
`publish` entry binds the host port to loopback, while the guest's NodePort
service remains on its private VM network.

Inspect the cluster from the host:

```sh
vm shell microk8s -- sudo microk8s kubectl get nodes
vm shell microk8s -- sudo microk8s kubectl get pods,services
```

When finished, remove the VM and its published port:

```sh
./examples/microk8s/down.sh
```

The example is a single-node learning lab. It does not model a multi-node or
high-availability Kubernetes deployment.
