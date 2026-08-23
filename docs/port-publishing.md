<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Machine port publishing

`vm` can publish a TCP service from a running machine on host loopback. The
feature reuses the machine's QEMU userspace egress NIC; it does not address,
route, inspect, or otherwise change a managed flat L2 network.

## Contract

The target machine must be running with `allow_egress` enabled, and the guest
service must listen on the egress NIC or a wildcard guest address. Publishing
does not discover a guest address and never reads `MachineNIC.IP`.

Version 1 always listens on `127.0.0.1`, supports TCP only, and requires an
explicit host port:

```sh
vm publish 8888:web:80
curl http://127.0.0.1:8888/
```

QEMU owns the host socket in the invoking user's host network namespace and
forwards it through its existing `egress` userspace network backend. Dynamic
changes use QMP's `human-monitor-command` with `hostfwd_add` and
`hostfwd_remove`; no privileged host networking changes or daemon are needed.
Host ports below the system's unprivileged-port threshold may fail because the
detached QEMU process remains unprivileged.

## Persistence and inspection

Publications are machine-owned SQLite records. They are rendered into the
QEMU `-netdev user,id=egress,hostfwd=...` argument whenever the machine starts,
so stopping a machine removes the listener while retaining its desired
publication for restart.

```sh
vm publish list
vm publish list web
vm inspect web
vm unpublish 8888/tcp
```

The listen address, host port, target machine, guest port, and protocol are
shown by `publish list`; machine inspection includes the same records as JSON.
Host listen address, port, and protocol are unique across stored machines.

Normal `vm destroy` refuses a machine with publications. `vm destroy -f`
removes live forwarding rules and their stored intent before terminating and
destroying the machine. Stack teardown removes its machine publications as
part of deleting the stack.

## Stack YAML

```yaml
vms:
  web:
    image: example/web
    allow_egress: true
    publish:
      - host_port: 8888
        guest_port: 80
        protocol: tcp
```

Stack validation rejects publications without `allow_egress: true`, invalid
ports or protocols, and duplicate host listeners. See
`examples/port-publish` for a complete Ubuntu/nginx build and host-side curl
assertion.
