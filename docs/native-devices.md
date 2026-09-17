<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native virtual devices (prototype)

A virtual device declaration prepares an immutable Go shared library and peer
identities. Each VM binding creates a native PCI endpoint inside that VM's QEMU
process. There is no separate device daemon and no guest-side transport adapter.
The guest discovers PCI configuration space, maps BAR0, and accesses registers.

The minimal [simple device](../devices/simple) broadcasts an interrupt to its
peers and acknowledges received interrupts through BAR0. The core integration
suite uses it to exercise native PCI and pairing independently of RShim.

[RShim](../devices/rshim) remains a separate model. Compatibility with unchanged
upstream RShim utilities is a future goal. This prototype uses BlueField-2 PCI
identity `15b3:c2d3`, revision `ff`, with an explicitly experimental register
window. It does not implement the BlueField boot protocol, TMFIFO packet
protocol, ownership registers, DMA, or upstream RShim utility behavior.

## Stack declaration

```yaml
version: "0.5"
name: lab
devices:
  rshim0:
    build: ./devices/rshim
vms:
  host0:
    image: my-host
    devices:
      rshim:
        source: rshim0
        port: host
  bmc0:
    image: my-bmc
    devices:
      rshim:
        source: rshim0
        port: bmc
```

`build` is relative to the stack file and names a Go main package containing
`device.json`. The manifest declares ABI version 1, the model name, exactly two
port names, PCI vendor/device IDs and BAR size. The checked-in RShim manifest is
an example. Device declarations and their artifacts precede dependent VMs in
the resource order; VM `depends_on` continues to order machines. Binding both
ends of a device does not create a VM dependency cycle. Either VM can start
first. Each device port may have only one machine owner.

`vm stack build` prepares device declarations. `vm stack up` also prepares any
missing declaration before binding machines. A declaration alone starts no
process and opens no listener. `vm stack stop` stops the owning QEMUs and retains
device identity. `vm stack down` destroys machines before removing device
identity and artifacts, including when teardown uses the registered stack name.
For a build-only declaration, use `vm stack down -f ...`.

Artifacts are immutable until teardown. After changing device source or a
binding, run `vm stack down`, then build and apply the stack again. An existing
declaration is reused by `stack build`; it is not an incremental rebuild command
in this prototype. Old 0.1–0.4 files keep their existing behavior; using devices
requires explicitly selecting 0.5.

## Device code and QEMU

The Go [device contract](../pkg/device/device.go) consists of BAR reads/writes,
reset, an interrupt level, and an authorized set of peers. A model factory receives
its local port and `device.Peers`:

```go
type Peers interface {
    List() []PeerInfo
    TrySend(to PeerID, data []byte) SendResult
    TryReceive() (Message, bool)
}
```

`PeerInfo` contains an attachment ID, port name and current connection state.
`Message` contains `From` and `Data`. IDs identify attachments; several peers may
have the same port name. Membership is fixed for the attachment's lifetime and
includes disconnected peers. `List` returns a detached snapshot. Sends are
addressed explicitly and return `SendQueued`, `SendFull`, `SendDisconnected`,
`SendUnauthorized` (unknown destination), or `SendInvalid` (empty/oversized payload).
`SendQueued` means accepted into a local queue, not acknowledged by the remote
model. Payloads are copied on send; receive transfers ownership to the model.

The [core runtime](../internal/devicecore) owns configuration, authorization
enforcement, TLS, framing, queues and reconnects. Each peer has independent
bounded queues; receive polls them fairly. Ordering holds within each peer
connection, with no global order across peers. Transport configuration and
credentials are internal to vmctl and absent from the device-facing API.

The [RShim model](../devices/rshim/model/model.go) uses this API and implements its
own registers and receive FIFO. RShim requires one complementary `host` or `bmc`
peer. Core supports multiple peers, including repeated port names; the current
stack declaration and pairing CLI still provision two-ended devices. This
refactor does not change stack fields, binding exclusivity or persisted policies.

A device's main package only calls `native.Register(model.New)` during `init`
and handles any registration error. The [native bootstrap](../pkg/device/native)
owns all C/Go entrypoints, handles and shutdown. Device authors do not implement
those entrypoints. Existing prototype device declarations must be torn down and
rebuilt to pick up the new factory and private launch configuration.

The [native QEMU frontend](../internal/clients/qemu/native/vmctl-pci.c) calls the Go model in the
same process. It loads the library during device realization, after QEMU has
daemonized. PCI callbacks never perform network I/O. Go workers communicate with
bounded queues; a QEMU virtual-clock timer samples the interrupt level on the
QEMU thread. No Go-created thread calls QEMU APIs. The Go runtime stays loaded
until QEMU exits.

The prototype supports Linux, x86_64 q35 guests, one native device per VM, one
32-bit memory BAR, and INTx. Migration and hotplug are disabled. There is no
shared-memory or zero-copy assumption between endpoints. Each endpoint owns its
local FIFO/register state. Messages are ordered within a connection, but messages
in flight are discarded on disconnect; there is no replay or failover. Protocols
requiring delivery acknowledgements must implement them in the device model.

## Building the native frontend

Use a disposable vmctl test host for this workflow. The frontend is pinned to
QEMU 9.2.4. Install a C toolchain, Meson, Ninja, pkg-config, Python, GLib, Pixman,
zlib, libfdt and libslirp development packages there. The preparation script
downloads the pinned release, verifies its checksum and compiles the frontend:

```sh
bash internal/clients/qemu/native/prepare.sh /path/to/native-qemu
export PATH="/path/to/native-qemu/bin:$PATH"
vm stack build -f "$PWD/devices/rshim/test/vm.yaml"
vm stack up -f "$PWD/devices/rshim/test/vm.yaml"
vm device list
vm device inspect rshim-prototype/rshim0
```

The custom QEMU must be on the daemon's execution PATH. Building device code
also requires Go and a C compiler. Standard QEMU does not contain `vmctl-pci`.
Only invoke QEMU through `vm` for VM operations. The shared library and native
frontend are implementation code inside QEMU, not additional running services.

## Pairing across hosts

Apply one stack on each host. Declare the device on both hosts, with only the
local machine's port bound in each file. Prepare declarations before `stack up`:

```sh
# Host A; its stack binds only rshim0's host port.
vm stack build -f host.yaml
vm device pair offer --listen 192.0.2.10:7443 \
  --advertise 192.0.2.10:7443 lab/rshim0:host

# Host B; its stack binds only rshim0's bmc port.
vm stack build -f bmc.yaml
vm device pair accept lab/rshim0:bmc OFFER_TOKEN

# Host A, using the response printed on B.
vm device pair complete lab/rshim0:host RESPONSE_TOKEN

# Run the local stack on each host after the exchange.
vm stack up -f host.yaml
vm stack up -f bmc.yaml
```

Use a trusted channel to exchange these public tokens. They carry public
certificates, binding identities and an offer nonce; they never carry private
keys. Names may match or differ between hosts. The response must match the exact
pending offer and complementary port. Matching device names grant no trust.

The daemon's device service authorizes the pairing and persists its pinned
peer identity. The shared runtime enforces that authorization with mutual TLS
1.3 before delivering data to the model. Private launch material is written to
an owner-only runtime file; it is absent from command arguments and inspection
JSON. Local pairs use an abstract Unix socket with the same authentication.
The launch file is removed after realization, including on failed launches.
Remote pairs use TCP directly between QEMU processes; the selected listen
address/port must be reachable from the other host. No relay process is added.

Pairing changes require an unattached port. A pending offer blocks attachment
until completed or cancelled with `vm device pair cancel`. Live re-pairing and
revocation are not implemented: tear down the local stack to stop its endpoint
and discard its identity. Recreating the stack issues new identities, so the old
peer cannot authenticate the replacement. Certificates last one year; renewal
currently requires teardown and re-pairing.

## RShim register experiment

BAR0 is 1 MiB. Registers use aligned 64-bit little-endian accesses. The window
starts at `0xf0000` and is deliberately distinct from the future BlueField ABI.

| Offset | Register | Behavior |
| --- | --- | --- |
| `0xf0000` | Revision | Read returns 1. |
| `0xf0008` | Status | Bit 0: authenticated connection; bit 1: receive data; bit 2: rejected/full transmit; bit 3: invalid access. Upper 32 bits: received word count. Write 1 to clear sticky error bits. |
| `0xf0010` | TX | Write one word to the peer. An offline/full queue rejects the write and sets bit 2. |
| `0xf0018` | RX | Read and consume one received word; empty reads return 0. |
| `0xf0020` | Interrupt enable | Bit 0 enables level INTx while receive data is pending. |
| `0xf0028` | Control | Writing bit 0 resets local registers and drains currently received words. It does not reset the peer or cancel transmitted words. |
| `0xf0030` | Scratch | Local read/write scratch register. |

Each core queue holds at most 256 messages of up to 4096 bytes per peer. RShim
also owns a 256-word receive FIFO. The included
[acceptance probe](../devices/rshim/test/check.c) maps the guest's PCI resource
directly. It is a test program, not part of the device runtime. Compile it in the
disposable host, copy it to each guest with `vm cp`, locate `15b3:c2d3` under
`/sys/bus/pci/devices`, and use `probe`, `send` and `receive` to verify register
access and bidirectional word delivery. Always finish with `vm stack down`.

`bash devices/rshim/test/local.sh STATE` creates its own test stack, validates
registers/FIFOs, stop/start, stable pairing identities and launch-file cleanup,
and tears the stack down. `STATE` is an absolute path.
`bash devices/rshim/test/tcp.sh HOST_STATE BMC_STATE`
tests the pairing CLI and native TCP transport between separate catalogs on one
disposable test host, and tears both stacks down afterward. The first catalog
must contain the Ubuntu image; the second is dedicated to the test. These tests
do not establish physical cross-host routing or validate delivery of INTx to a
guest driver. Machine cloning, live re-pairing, and incremental device rebuilds
are outside this prototype.

The ordinary Go suite also builds a fixture shared library and exercises every
native ABI callback through a C loader. Core tests cover three authenticated
participants, addressed delivery, sender identity, repeated port names, per-peer
ordering, queue isolation, fair receive and independent disconnects. These tests
run without a hypervisor. RShim's guest tests remain device-owned manual workflows.

The default core acceptance case [`integration/tests/devices`](../integration/tests/devices)
uses only `devices/simple`. `just test-acceptance devices` verifies real guest
INTx delivery and acknowledgement, local and TCP pairing, restart and launch
cleanup. CI builds the native frontend for this KVM-required case. Its test-only
guest probe uses the existing Linux UIO driver; it adds no runtime transport
component to the guest. See the case's README for local image input and setup.
