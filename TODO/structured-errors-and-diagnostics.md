# Structured errors and diagnostics

Status: in progress; the structured diagnostic foundation and stack-file
vertical slice are implemented, and the repository-wide user-facing message
catalog has been reviewed and approved. The remaining error sites are not yet
migrated.

## Motivation

The CLI currently constructs hundreds of errors and writes directly to stderr
from dozens of locations. Raw wrapping chains expose implementation operations
such as `open`, `decode`, and SQLite queries while often omitting the resource,
expected state, or corrective action that matters to an operator.

Errors are a product interface. They should say what failed, identify the
relevant resource with precise labels, and offer a safe next action without
discarding the underlying OS or third-party cause needed for classification and
debugging.

## Scope

- Use a small stable error-code taxonomy with structured summary, fields, hint,
  and wrapped cause.
- Translate filesystem, SQLite, QEMU, Packer, networking, parsing, and other
  third-party failures at their nearest semantic boundary.
- Render errors once at the CLI boundary and remove lower-level printing or
  logging of returned errors.
- Give every expected operational failure deliberate human wording and a hint
  when a concrete corrective action exists.
- Omit empty hints and raw cause chains from normal output.
- Preserve causes through `Unwrap` for `errors.Is`, `errors.As`, tests, and
  explicit future debug output.
- Preserve ambiguity candidates and other structured multi-record context
  without ad hoc printing in individual commands.
- Keep all diagnostic content free of secrets and resolved credentials.

## Non-goals

- A distinct sentinel for every OS errno, SQLite result, QMP response, or
  third-party error string.
- Logging every returned error.
- Exposing Go package names, stack traces, SQL, QMP payloads, or wrapped cause
  chains in default CLI output.
- Changing successful command output as part of the error migration.
- Localizing messages in the first implementation.
- Defining remote telemetry or automatic error reporting.

## Proposed CLI and message contract

Normal human output is:

```text
vm: <plain-language problem>
  <specific label>: <value>
  hint: <concrete corrective action>
```

The first line is one concise problem. Context uses deterministic labeled rows
such as `expected path:`, `machine:`, `current state:`, and `required state:`.
The `hint:` row is present only when nonempty. Invocation errors exit 2;
operational errors exit 1.

Approved stack-file examples are:

```text
vm: stack file not found
  expected path: /work/vm.yaml
  hint: use '-f <path>' to select a stack file
```

```text
vm: cannot read stack file
  expected path: /work/vm.yaml
  reason: permission denied
  hint: grant read access or select another file
```

```text
vm: expected a stack file
  expected path: /work/vm.yaml
  found: directory
```

```text
vm: stack file is invalid
  source: /work/vm.yaml
  location: line 18, column 7
  problem: field "memory" is not supported
```

Unknown subcommands are rejected before stack-file or runtime access. `vm stack
ls` is an alias for `vm stack ps`.

Approved resource lookup messages are:

```text
vm: machine not found
  requested machine: ghost
  hint: run 'vm list' to see available machines

vm: image not found
  requested image: demo/base
  hint: run 'vm image list' to see available images

vm: network not found
  requested network: provisioning
  hint: run 'vm network list' to see available networks
```

Approved ambiguous-reference messages use an ordered `matches:` section and a
resource-specific disambiguation hint:

```text
vm: machine reference is ambiguous
  requested machine: 3b4
  matches:
    3b468804-11a  nico-gateway
    3b4d2217-a30  test-node
  hint: use the exact name or a longer ID prefix
```

Images use `requested image:` and “exact image name or a longer hash prefix”;
networks use `requested network:` and “exact name or a longer ID prefix.”

Approved name-conflict messages are:

```text
vm: machine name is already in use
  requested name: node
  existing machine: node (5ea1fbf7-edb)
  hint: choose a different machine name

vm: network name is already in use
  requested name: provisioning
  existing network: provisioning (70dd263a-b52)
  hint: choose a different network name
```

Hardware-profile lookup messages are intentionally excluded pending the product
decision in `TODO/hardware-profile-direction.md`.

Approved lifecycle-state messages use the attempted operation as the summary
and always identify the resolved machine and state contract:

```text
vm: machine cannot be started
  machine: node
  current state: running
  required state: stopped

vm: machine cannot be stopped
  machine: node
  current state: stopped
  required state: running or frozen

vm: machine cannot be frozen
  machine: node
  current state: stopped
  required state: running
  hint: run 'vm start node' first

vm: machine cannot be unfrozen
  machine: node
  current state: running
  required state: frozen

vm: machine cannot be cloned
  machine: node
  current state: running
  required state: stopped
  hint: run 'vm stop node' first

vm: machine cannot be destroyed
  machine: node
  current state: running
  required state: stopped
  hint: run 'vm stop node' first, or use 'vm destroy --force node'
```

Starting a frozen machine adds the hint to run `vm unfreeze <machine>`. State
races identify the operation, machine, expected state, and observed state, then
suggest inspection and retry when necessary.

Approved ownership messages distinguish imperative ownership enforcement from
stack adoption conflicts:

```text
vm: machine is managed by a stack
  machine: node
  stack: nico-e2e
  hint: use 'vm stack down -f <path>' with the owning stack file

vm: network is managed by a stack
  network: provisioning
  stack: nico-e2e
  hint: use 'vm stack down -f <path>' with the owning stack file

vm: stack cannot adopt an existing machine
  machine: node
  existing owner: unmanaged
  requested stack: nico-e2e
  hint: rename or destroy the existing machine

vm: stack cannot adopt a resource owned by another stack
  machine: node
  existing stack: old-lab
  requested stack: nico-e2e
  hint: use the owning stack file to remove or rename the existing resource
```

The adoption messages have corresponding network forms.

Approved in-use errors collect and report all blockers before suggesting a
destructive alternative:

```text
vm: image cannot be deleted while machines use it
  requested image: demo/base
  dependent machines:
    41ba281c-a05  controller
    5ea1fbf7-edb  worker
  hint: destroy the machines first, or use 'vm image delete --force demo/base'

vm: network cannot be deleted while machines use it
  network: provisioning
  attached machines:
    41ba281c-a05  controller
    5ea1fbf7-edb  worker
  hint: destroy the attached machines before deleting the network

vm: network cannot be deleted while it is exported
  network: provisioning
  hint: run 'vm network hide provisioning' first

vm: machine cannot be destroyed while ports are published
  machine: gateway
  published ports: 2
  hint: use 'vm destroy --force gateway' to unpublish its ports and destroy it
```

Approved command-invocation diagnostics use exit status 2 and include `usage:`
as structured context rather than printing a bare usage line. The base cases
are:

```text
vm: command required
  usage: vm [--state-dir <path>] <command> [options]
  hint: run 'vm help' to see available commands

vm: unknown command "launch"
  requested command: launch
  hint: run 'vm help' to see available commands

vm: state directory path is required
  option: --state-dir
  expected: a path after '--state-dir'

vm: machine is required
  command: vm inspect
  usage: vm inspect <machine>

vm: command does not accept these arguments
  command: vm list
  unexpected arguments: node
  usage: vm list [-q]
```

Unknown image and network subcommands identify the requested command, list the
accepted subcommands, and suggest `vm help`. The previously approved stack form
uses the same contract.

Required build and machine inputs identify the missing semantic input rather
than repeating usage alone:

```text
vm: image tag is required
  command: vm build
  expected option: -t <tag>
  usage: vm build -t <tag> <directory>

vm: build directory is required
  command: vm build
  usage: vm build -t <tag> <directory>

vm: machine name is required
  command: vm run
  expected option: --name <name>

vm: image is required
  command: vm run
  usage: vm run --name <name> [options] <image>
```

`vm create` requires a name but keeps its image optional. Clone, destroy,
lifecycle, shell, health, inspect, publication, and network commands use the
same semantic-input plus command-specific usage pattern.

Approved option diagnostics are:

```text
vm: option is not supported
  command: vm run
  received option: --memroy
  hint: run 'vm help' for command usage

vm: option value is invalid
  command: vm health
  option: --timeout
  received value: soon
  expected: a duration such as '30s' or '2m'

vm: option requires another option
  command: vm stack ps
  option: --quiet
  required option: --check

vm: timeout must be greater than zero
  command: vm stack ps
  received timeout: 0s

vm: attached mode is not supported
  option: --attach
  hint: omit '--attach' to start the machine in detached mode
```

Approved resource-option validation is:

```text
vm: port publishing requires an egress NIC
  machine: gateway
  hint: add '--allow-egress' when creating or running the machine

vm: machine resources are invalid
  machine: node
  resolved CPUs: 0
  resolved memory: 2048 MiB
  expected: CPUs and memory greater than zero

vm: network MTU is invalid
  received MTU: 100
  expected range: 576–65535
```

Approved stack configuration diagnostics retain the common `stack file is
invalid` envelope with `source:`, an available `location:`, and one precise
`problem:`. Optional context and hints follow those fields.

Approved YAML structure problems are malformed YAML with a normalized parser
reason, multiple documents, aliases/anchors, duplicate fields, unsupported
fields, and incorrect field types. Aliases suggest writing referenced values
explicitly; all field errors use the complete semantic field path.

Approved stack and image declaration wording includes:

```text
problem: stack name cannot be empty
problem: stack must define at least one image, network, or VM
problem: image "demo/base" requires a build directory
problem: build directory for image "demo/base" was not found
expected path: /work/images/base
hint: correct the image build path or create the directory
problem: expected an image build directory
expected path: /work/images/base
found: regular file
problem: image build entrypoint was not found
image: demo/base
expected path: /work/images/base/Image.pkr.hcl
hint: add 'Image.pkr.hcl' or correct the build directory
```

Approved network and attachment validation wording includes invalid MTU with
the received value and range, unnamed external networks, unknown network
references with a declaration hint, missing or repeated NIC networks, invalid
CIDR addresses, invalid or multicast MAC addresses, and duplicate MACs that
identify both affected NICs or VMs. Negative VM resource overrides report both
received CPU and memory values; zero remains the inherit-default value.

Approved environment-input diagnostics are:

```text
problem: environment entry "TOKEN" must set exactly one of value or valueFrom
VM: tower

problem: valueFrom.env for environment entry "TOKEN" cannot be empty
VM: tower

vm: required environment variable is not set
  stack: nico-e2e
  machine: tower
  guest variable: NICO_TOWER_TOKEN
  expected host variable: NICO_E2E_TOWER_TOKEN
  hint: set 'NICO_E2E_TOWER_TOKEN' before running 'vm stack up'
```

Resolved values are never rendered.

Approved publication validation identifies missing `allow_egress`, unsupported
protocol with the received and expected protocol, invalid host and guest ports
with the accepted range, and both VMs in a host-port collision. The collision
hint directs the user to assign unique host ports.

Approved readiness and dependency messages are:

```text
problem: VM "node" has an invalid readiness timeout
received timeout: soon
expected: a duration such as '30s' or '10m'

problem: VM "node" cannot wait for a disabled readiness probe
hint: enable the readiness probe or set wait_ready to false

problem: VM "node" cannot depend on itself
problem: VM "node" references unknown dependency "gateway"
problem: VM dependency cycle detected
cycle: controller -> tower -> controller
hint: remove at least one dependency in the cycle
```

Approved runtime reference failures add stack and machine context:

```text
vm: stack image not found
  stack: nico-e2e
  machine: tower
  requested image: nico-e2e/tower
  hint: declare the image under 'images' or build it before running the stack

vm: external network not found
  stack: nico-e2e
  requested network: shared-dataplane
  hint: create the network before running the stack
```

Approved image-builder diagnostics distinguish a missing Packer executable,
initialization failure, build failure, absent manifest, malformed manifest, no
completed build, no identified disk artifact, and invalid image metadata.
Builder failures identify the image, build directory, and builder. Packer may
stream its own output, but the final `vm` error does not append a raw
`exec.ExitError`.

Approved manifest diagnostics use the manifest as `source:`, normalize JSON
line/column problems, and explain the accepted disk-artifact sources. Empty or
malformed `vm.probes` is invalid. Malformed `vm.cpus` and `vm.memory_mib`
metadata must report their received values and require positive integers rather
than silently falling back to defaults.

Approved artifact diagnostics distinguish:

- a built artifact that is missing, unreadable, or the wrong file type;
- a managed version artifact that is missing;
- a managed artifact that fails digest or size verification;
- a legacy external artifact that is missing; and
- a machine whose backing image record is missing.

They identify the image name, version, hash, expected path, and integrity values
that apply. Recovery hints distinguish rebuilding/recreating managed versions,
restoring legacy files, and restoring state records. Image-storage write errors
use `cannot write image storage`, `expected path:`, a normalized reason, and a
state-directory ownership/permission hint.

Approved machine-disk diagnostics distinguish a missing `qemu-img`, overlay
creation failure, clone-copy failure, and an unwritable machine storage
directory. They identify source/destination machines where applicable, image,
destination, and disk tool without appending raw tool output.

Approved guest-environment diagnostics identify the machine and report too many
variables, invalid variable names, unsupported NUL/CR/newline characters, or an
oversized encoded environment. They never render a value. Config-drive failures
identify `create`, `format filesystem`, `write metadata`, `write user data`,
`protect`, or `install` as the stage; permission failures use the expected path
and state-directory ownership hint.

Approved managed-SSH-identity diagnostics distinguish an unwritable identity
directory, cryptographic generation failure with no hint, and incomplete
public/private key state. Incomplete state fails closed and identifies both
expected paths plus the missing file; it suggests restoring the file or
removing both files to generate a new pair.

Approved machine-network option diagnostics are:

```text
vm: network name cannot be empty
  option: --network

vm: network is attached more than once
  machine: worker-1
  network: data
  hint: specify each network only once

vm: IP address does not identify a network
  received IP: 10.20.0.12/24
  attached networks: management, data
  hint: use '--ip <network>:<CIDR>'

vm: IP address references an unattached network
  network: storage
  received IP: storage:10.30.0.12/24
  hint: attach the network with '--network storage' or correct the --ip value

vm: network has more than one IP address
  network: data
  received IPs: 10.20.0.12/24, 10.20.0.13/24
  hint: specify at most one --ip value for each network

vm: IP address is invalid
  option: --ip
  received value: data:not-an-address
  expected format: <CIDR> or <network>:<CIDR>
```

Approved rootless-networking diagnostics distinguish a missing host utility,
an AppArmor-blocked namespace holder, namespace startup timeout, loss of a
retained network or user namespace, missing or inaccessible `/dev/net/tun`,
bridge/TAP preparation failure, namespace-retention failure, and runtime
cleanup failure. Exact representative output is:

```text
vm: a required networking tool is not installed
  required executable: unshare
  provided by: util-linux
  hint: install util-linux and retry

vm: rootless network namespace could not start
  executable: /home/awrenn/Projects/vm/build/bin/vm
  reason: blocked by AppArmor
  hint: run 'just setup-dev' to authorize the repository-built vm executable

vm: rootless network namespace did not become ready
  timeout: 15s
  hint: run 'vm doctor' to inspect host networking support

vm: shared network namespace cannot be recovered
  machine: worker-1
  missing namespace: network
  hint: stop the affected machines and start the stack again

vm: TAP devices are unavailable
  expected path: /dev/net/tun
  hint: load the host TUN driver and retry

vm: TAP device cannot be opened
  expected path: /dev/net/tun
  reason: permission denied
  hint: run 'vm doctor' to inspect host permissions

vm: machine network preparation failed
  machine: worker-1
  network: data
  interface: tap-worker-1-data
  stage: attach TAP interface to bridge

vm: rootless network namespace could not be retained
  machine: worker-1
  namespace: network

vm: network runtime cleanup failed
  network: data
  stage: delete bridge
```

Missing executables use their actual name and package. A successfully captured
subcommand artifact appends `debug log: <path>` to network-preparation and
cleanup failures. Finite `stage` values describe the semantic operation rather
than exposing a literal host command.

Approved network-export diagnostics are:

```text
vm: network has not been exported
  network: provisioning
  hint: run 'vm network export provisioning' to export it

vm: network cannot be exported without a running attached machine
  network: provisioning
  hint: start a machine attached to the network and retry

vm: host privileges are required to export the network
  network: provisioning
  required capability: CAP_NET_ADMIN
  hint: retry with 'sudo /path/to/vm --state-dir /path/to/state network export provisioning'

vm: network export conflicts with an existing host interface
  network: provisioning
  host interface: vm-provisioning
  observed peer: unexpected-peer
  hint: inspect the existing interface before retrying

vm: network export is partially configured
  network: provisioning
  host interface: vm-provisioning
  missing interface: provisioning0
  hint: run 'vm network inspect provisioning' to inspect its runtime state

vm: network export is still in use
  network: provisioning
  consumer interface: veth1234
  hint: detach the live consumer before hiding the network

vm: network export failed
  network: provisioning
  stage: move VM-side interface into the shared namespace
```

Privilege hints preserve the actual executable and state-directory paths so a
retry cannot silently operate on a different installation or database. Hiding
an export uses the capability and semantic operation appropriate to that path.

Approved runtime port-publication diagnostics are:

```text
vm: port publication is invalid
  received value: 8080:worker-1
  expected format: <host-port>:<machine>:<guest-port>

vm: publication protocol is not supported
  received protocol: udp
  supported protocols: tcp

vm: publication port is invalid
  field: host port
  received value: 70000
  expected range: 1-65535

vm: port cannot be published for a stopped machine
  machine: worker-1
  current state: stopped
  required state: running
  hint: start the machine and retry

vm: host port is already published
  host endpoint: 127.0.0.1:8080
  existing machine: api-1
  existing guest port: 80
  hint: choose another host port or remove the existing publication

vm: host port is not published
  host endpoint: 127.0.0.1:8080
  hint: run 'vm publish list' to see active publications
```

Port-field validation identifies `host port` or `guest port` as applicable.
The collision identifies the existing owner even when it is the requested
machine.

Approved QEMU startup and runtime diagnostics distinguish a missing QEMU
executable, unsupported architecture, inaccessible runtime directory, stale
runtime socket, and failed start. Exact representative output is:

```text
vm: QEMU is not installed
  required executable: qemu-system-x86_64
  hint: install QEMU and retry

vm: machine architecture is not supported
  machine: worker-1
  received architecture: riscv64
  supported architectures: x86_64, aarch64

vm: machine runtime directory cannot be created
  machine: worker-1
  expected path: /state/runtime/worker-id
  reason: permission denied
  hint: verify ownership and permissions for the state directory

vm: stale machine runtime socket cannot be removed
  machine: worker-1
  socket: guest agent
  expected path: /state/runtime/worker-id/guest-agent.sock
  reason: permission denied

vm: machine could not be started
  machine: worker-1
  executable: qemu-system-x86_64
  QEMU log: /state/runtime/worker-id/qemu.log
```

The stale cloud-init socket uses `socket: cloud-init serial`. A QEMU start
failure includes `QEMU log:` only when available and `debug log:` only after a
subcommand artifact is successfully captured. Normal output never appends
QEMU stderr.

Approved QMP control diagnostics are:

```text
vm: machine runtime information is incomplete
  machine: worker-1
  missing field: QMP endpoint
  hint: inspect the machine and recreate it if its runtime state is corrupt

vm: machine control socket was not found
  machine: worker-1
  expected path: /state/runtime/worker-id/qmp.sock
  hint: run 'vm inspect worker-1' to check whether the machine is still running

vm: machine control socket cannot be opened
  machine: worker-1
  expected path: /state/runtime/worker-id/qmp.sock
  reason: permission denied
  hint: verify ownership and permissions for the state directory

vm: machine control channel is unavailable
  machine: worker-1
  operation: freeze
  hint: run 'vm inspect worker-1' to check the machine runtime

vm: machine control operation timed out
  machine: worker-1
  operation: request shutdown
  timeout: 15s
  hint: retry with 'vm kill worker-1' to force the machine to stop

vm: machine control protocol is invalid
  machine: worker-1
  operation: connect
  hint: inspect the QEMU log and recreate the machine if the problem persists

vm: machine control operation was rejected
  machine: worker-1
  operation: freeze

vm: port publication failed
  machine: worker-1
  host endpoint: 127.0.0.1:8080
  guest endpoint: 80/tcp
```

Unpublishing uses `vm: port publication could not be removed`. Operations use
semantic values such as `freeze`, `resume`, `request shutdown`, `force stop`,
`publish port`, and `remove port publication`. A force-stop timeout omits the
graceful-shutdown hint. Known QMP responses may add a normalized reason, but
normal output never includes unknown JSON or human-monitor payloads.

Approved process-observation diagnostics are:

```text
vm: machine process information was not found
  machine: worker-1
  expected path: /state/runtime/worker-id/qemu.pid
  hint: run 'vm inspect worker-1' to reconcile its runtime state

vm: machine process information is invalid
  machine: worker-1
  source: /state/runtime/worker-id/qemu.pid
  hint: recreate the machine if its runtime state cannot be reconciled

vm: machine process cannot be inspected
  machine: worker-1
  process ID: 12345
  reason: permission denied

vm: machine did not stop before the timeout
  machine: worker-1
  timeout: 15s
  hint: run 'vm kill worker-1' to force the machine to stop

vm: machine did not exit after a forced stop
  machine: worker-1
  process ID: 12345
  timeout: 15s
  hint: inspect the process and QEMU log before retrying
```

Malformed PID-file contents are never rendered.

Approved degraded-state diagnostics explicitly distinguish a successfully
rolled-back operation from one where runtime and saved state may disagree:

```text
vm: port publication could not be saved
  machine: worker-1
  host endpoint: 127.0.0.1:8080
  recovery: the runtime change was rolled back
  hint: retry the operation

vm: machine runtime and saved state may disagree
  machine: worker-1
  operation: publish port
  saved state: port is not published
  possible runtime state: port is published
  hint: inspect the machine before retrying

vm: machine start could not be saved
  machine: worker-1
  recovery: the machine was stopped and its network was released
  hint: retry the operation

vm: machine runtime and saved state may disagree
  machine: worker-1
  operation: start
  saved state: stopped
  possible runtime state: running
  hint: run 'vm inspect worker-1' before retrying

vm: machine stopped but its saved state could not be updated
  machine: worker-1
  saved state: running
  observed runtime state: stopped
  hint: run 'vm inspect worker-1' to reconcile its state

vm: machine runtime and saved state may disagree
  machine: worker-1
  operation: freeze
  saved state: running
  possible runtime state: frozen
  hint: run 'vm inspect worker-1' before another lifecycle operation

vm: network export changed but its saved state could not be updated
  network: provisioning
  observed runtime state: exported
  saved state: hidden
  hint: run 'vm network inspect provisioning' before retrying
```

If post-stop network release fails, the stopped-state message adds `cleanup
failure: machine networking`. Resume and network-hide failures invert the
state values. Degraded-state errors retain the persistence failure plus any
cleanup or rollback failure as distinct causes instead of flattening them into
one string. Normal rendering shows only the approved state and recovery fields.

Approved state-directory and database setup diagnostics distinguish an
unavailable default, empty configuration, wrong path type, inaccessible or
uncreatable directory, unsafe sudo ownership, unsafe state-file type, lock
failure, database path type, creation, permissions, and open failures:

```text
vm: default state directory cannot be determined
  reason: user configuration directory is unavailable
  hint: specify a directory with '--state-dir <path>'

vm: state directory path is required
  option: --state-dir
  expected: a non-empty path

vm: expected a state directory
  expected path: /work/.state
  found: regular file
  hint: choose a directory with '--state-dir <path>'

vm: state directory cannot be created
  expected path: /work/.state
  reason: permission denied
  hint: choose a writable directory or correct its ownership and permissions

vm: state directory is not owned by the invoking user
  expected path: /work/.state
  expected owner: awrenn
  observed owner: root
  hint: correct the directory ownership before running vm with sudo

vm: state file has an unsafe type
  expected path: /work/.state/state.db-wal
  expected type: regular file
  found: symbolic link
  hint: inspect the state directory before retrying

vm: state lock cannot be opened
  expected path: /work/.state/state.lock
  reason: permission denied
  hint: verify ownership and permissions for the state directory

vm: state database is busy
  expected path: /work/.state/state.lock
  timeout: 5s
  hint: wait for the other vm operation to finish and retry

vm: expected a state database file
  expected path: /work/.state/state.db
  found: directory
  hint: inspect the state directory before retrying

vm: state database cannot be created
  expected path: /work/.state/state.db
  reason: permission denied
  hint: verify ownership and permissions for the state directory

vm: state database permissions cannot be secured
  expected path: /work/.state/state.db
  expected permissions: 0600
  reason: operation not permitted

vm: state database cannot be opened
  expected path: /work/.state/state.db
  reason: permission denied
  hint: verify ownership and permissions for the state directory
```

An existing inaccessible directory uses `state directory cannot be accessed`.
Default-path failures may use `invoking user could not be identified`. State
locking gains a bounded five-second wait rather than hanging indefinitely.
Disk-full and read-only failures use the normalized reasons `filesystem is
full` and `filesystem is read-only`.

Approved schema and corruption diagnostics are:

```text
vm: state database is invalid
  source: /work/.state/state.db
  problem: file is not a SQLite database
  hint: restore a valid state database or move this file aside to create new state

vm: state database schema is not recognized
  source: /work/.state/state.db
  problem: migration history is missing
  hint: restore the database from a compatible vm installation

vm: state database requires a newer vm version
  source: /work/.state/state.db
  database version: 9
  supported version: 6
  hint: use the vm version that last updated this state database

vm: legacy state database version is not supported
  source: /work/.state/state.db
  database version: 2
  supported legacy version: 1
  hint: migrate the database with a compatible older vm version first

vm: state database migration failed
  source: /work/.state/state.db
  from version: 5
  target version: 6
  hint: preserve the database and retry with a compatible vm version

vm: state database migration is incomplete
  source: /work/.state/state.db
  observed version: 5
  expected version: 6
  hint: preserve the database and retry with a compatible vm version

vm: this vm executable is incomplete
  missing component: embedded state migrations
  hint: reinstall or rebuild vm
```

The invalid-file hint deliberately recommends moving rather than deleting
potentially recoverable state. Migration errors never expose Goose or SQL
text.

Approved saved-state read and decode diagnostics are:

```text
vm: saved machine state is invalid
  machine: worker-1
  invalid field: creation timestamp
  hint: restore the state database from a valid backup

vm: saved machine state is invalid
  machine: worker-1
  invalid field: readiness probes
  hint: restore the state database from a valid backup

vm: saved state is invalid
  resource type: machine
  invalid field: database row
  hint: restore the state database from a valid backup

vm: saved state cannot be read
  operation: list machines
  reason: database is busy
  hint: wait for the other vm operation to finish and retry
```

Resource-specific summaries cover machines, images, networks, and network
exports. Operation values remain semantic, such as `resolve image`, `load
network exports`, and `inspect machine runtime`; stored JSON and row contents
are never rendered.

Approved transaction and shutdown diagnostics are:

```text
vm: saved state cannot be updated
  operation: create machine
  reason: database is busy
  hint: wait for the other vm operation to finish and retry

vm: saved state update could not be committed
  operation: create machine
  reason: filesystem is full
  hint: free space on the state filesystem and retry

vm: saved state read could not be completed
  operation: list images
  reason: database is unavailable
  hint: retry the operation

vm: state database cleanup failed
  expected path: /work/.state/state.db
  stage: restore invoking-user ownership
  reason: operation not permitted
```

Database-close or ownership-restoration failure produces a failing exit status
even if the requested operation succeeded. SQLite adapters normalize
`permission denied`, `database is busy`, `filesystem is full`, `filesystem is
read-only`, `database is corrupt`, and `database is unavailable`, while
retaining the driver error as a wrapped cause. SQL, driver names, table names,
and raw stored values stay out of normal output.

Approved shell-session diagnostics distinguish a missing SSH client, failure
to locate the current `vm` executable, absent vsock endpoint, and failure to
start the SSH process:

```text
vm: SSH client is not installed
  required executable: ssh
  hint: install an OpenSSH client and retry

vm: shell proxy cannot be configured
  reason: current vm executable could not be located

vm: machine does not expose a shell connection
  machine: worker-1
  missing field: vsock CID
  hint: recreate the machine with a valid runtime configuration

vm: SSH client could not be started
  machine: worker-1
  executable: ssh
```

Once OpenSSH starts, it owns its terminal output. `vm` returns its exit status
without printing an additional Go or structured error, preserving intentional
authentication/connection messages, remote stdout/stderr, and the exact remote
command status. Interactive `vm shell` may carry arbitrary user data and never
writes a `VM_SUBCOMMAND_DEBUG_DIR` artifact.

Approved general probe-state diagnostics are:

```text
vm: machine has no readiness probe
  machine: worker-1
  hint: configure a readiness probe or omit '--wait-ready'

vm: machine has no health probe
  machine: worker-1

vm: probe provider is unavailable
  machine: worker-1
  probe: health
  provider: guest-agent
  hint: install or enable the provider before retrying

vm: machine did not become ready before the timeout
  machine: worker-1
  provider: ssh
  timeout: 2m
  last status: connection refused
  hint: run 'vm health worker-1' and inspect the machine console

vm: probe result was discarded because the machine restarted
  machine: worker-1
  probe: readiness
  hint: retry the probe against the current machine boot
```

Health waiting uses `machine did not become healthy before the timeout`. Last
status values are normalized rather than copied from network errors.

Approved SSH-probe diagnostics are:

```text
vm: SSH readiness probe failed
  machine: worker-1
  endpoint: vsock:42:22
  reason: connection refused

vm: SSH readiness probe received an invalid response
  machine: worker-1
  endpoint: vsock:42:22
  expected protocol: SSH

vm: SSH probe user is not configured
  machine: worker-1
  probe: health
  hint: set the probe user or image SSH user

vm: SSH health probe command failed
  machine: worker-1
  exit status: 7

vm: SSH health probe is unavailable
  machine: worker-1
  reason: SSH client is not installed
  required executable: ssh
```

Connection reasons normalize refusal, timeout, and closure. Arbitrary banner
bytes, command arguments, environment, stdout, and stderr are not rendered.

Approved HTTP-probe diagnostics are:

```text
vm: HTTP health probe failed
  machine: worker-1
  endpoint: vsock:42:8080/healthz
  reason: connection refused

vm: HTTP health probe timed out
  machine: worker-1
  endpoint: vsock:42:8080/healthz
  timeout: 5s

vm: HTTP health probe returned an unhealthy status
  machine: worker-1
  endpoint: vsock:42:8080/healthz
  received status: 503
  expected statuses: 200

vm: HTTP health probe response could not be read
  machine: worker-1
  endpoint: vsock:42:8080/healthz
```

Response bodies are omitted from default output because they may contain
credentials or application data.

Approved cloud-init readiness diagnostics are:

```text
vm: cloud-init readiness transport is unavailable
  machine: worker-1
  missing field: cloud-init serial socket
  hint: rebuild or recreate the machine with cloud-init readiness support

vm: cloud-init readiness transport is unavailable
  machine: worker-1
  expected path: /state/runtime/worker-id/cloud-init.sock
  reason: connection refused

vm: cloud-init reported a readiness failure
  machine: worker-1
  hint: inspect the machine console or cloud-init logs

vm: cloud-init readiness probe timed out
  machine: worker-1
  timeout: 2m
  hint: inspect the machine console or cloud-init logs
```

Configured markers and surrounding serial output are not printed.

Approved QEMU guest-agent probe diagnostics are:

```text
vm: guest-agent probe transport is unavailable
  machine: worker-1
  missing field: guest-agent socket
  hint: recreate the machine with guest-agent support

vm: guest-agent probe transport is unavailable
  machine: worker-1
  expected path: /state/runtime/worker-id/guest-agent.sock
  reason: connection refused

vm: guest-agent probe is not supported by the guest
  machine: worker-1
  required RPC: guest-exec
  hint: enable the required QEMU guest-agent RPC in the guest

vm: guest-agent probe received an invalid response
  machine: worker-1
  operation: read command status

vm: guest-agent health probe command was rejected
  machine: worker-1

vm: guest-agent health probe command failed
  machine: worker-1
  exit status: 7

vm: guest-agent health probe timed out
  machine: worker-1
  timeout: 5s
  possible guest state: command may still be running
  hint: inspect the guest before retrying the command
```

Raw guest-agent JSON and descriptions remain wrapped but hidden. Default probe
details contain only normalized HTTP status, command exit status, transport
state, and marker result. Probe commands are guest payloads and are excluded
from `VM_SUBCOMMAND_DEBUG_DIR` capture.

Approved runtime-reconciliation diagnostics are:

```text
vm: stale machine runtime could not be reconciled
  machine: worker-1
  stage: release machine networking
  saved state: running
  observed runtime state: stopped
  hint: inspect the machine and its network interfaces before retrying

vm: stale machine runtime was cleaned but its saved state could not be updated
  machine: worker-1
  saved state: running
  observed runtime state: stopped
  hint: retry 'vm inspect worker-1' after resolving the state database problem

vm: runtime reconciliation timed out
  timeout: 15s
  hint: run 'vm inspect <machine>' or 'vm network reconcile' to locate the stale runtime
```

When reconciliation identifies one machine, it includes `machine:` and uses an
exact hint.

Approved post-deletion cleanup and degraded-state diagnostics are:

```text
vm: machine was deleted but its storage could not be removed
  machine: worker-1
  orphaned path: /work/.state/machines/worker-id
  reason: permission denied
  hint: inspect and remove the orphaned directory manually

vm: image was deleted but its artifact could not be removed
  image: demo/base
  version: 3
  hash: sha256:abc123...
  orphaned path: /work/.state/images/abc123...
  reason: permission denied
  hint: inspect and remove the orphaned directory manually

vm: image version was pruned but its artifact could not be removed
  image: demo/base
  version: 2
  hash: sha256:def456...
  orphaned path: /work/.state/images/def456...
  hint: inspect and remove the orphaned directory manually

vm: managed image artifact failed deletion safety validation
  image: demo/base
  hash: sha256:abc123...
  recorded path: /unexpected/base.qcow2
  expected directory: /work/.state/images/abc123...
  hint: inspect the state database and image storage; no artifact was removed

vm: network could not be deleted
  network: provisioning
  stage: remove network runtime
  recovery: the network record was restored
  hint: inspect the network runtime before retrying

vm: network runtime and saved state may disagree
  network: provisioning
  operation: delete
  saved state: network may be absent
  possible runtime state: network may still exist
  hint: inspect the network runtime and state database before retrying
```

Deletion errors never suggest retrying a resource command after its record has
already been removed. Artifact safety-validation failures are hard refusals.
Primary cleanup and database rollback causes remain distinct internally.

Approved host-doctor behavior keeps its deterministic per-check report and
uses one final structured summary:

```text
vm: host does not satisfy VM requirements
  failed checks: linux
  hint: run 'vm doctor' after correcting the required checks

vm: host does not satisfy VM requirements
  failed checks: kvm, vsock, qemu
  hint: install or configure the required components shown above
```

Individual rows distinguish missing devices, unreadable devices, unwritable
devices, executables absent from `PATH`, and absent optional components. Doctor
does not print a separate structured error for every failed row.

Approved completion and output behavior is:

```text
vm: completion shell is not supported
  received shell: powershell
  supported shells: bash, zsh, fish

vm: command output could not be written
  destination: stdout
  reason: filesystem is full

vm: command result could not be encoded
  format: json
```

The internal `__complete` command silently returns no candidates when dynamic
state cannot be read. Broken-pipe output is silent so normal pipelines do not
produce secondary errors. Other write failures use the approved diagnostic.
Table, JSON, help, version, completion-script, and identifier output all move
to checked writes or a centralized output writer.

Internal `_vsock-connect` and `_tap-open` helpers validate arguments silently,
return stable statuses, and let their parent operation classify failures. They
never render nested user-facing diagnostics and may be captured only through
the approved managed-subcommand debug mechanism.

Approved developer profiling diagnostics are:

```text
vm: profiler address is not permitted
  received address: 0.0.0.0:6060
  required scope: loopback
  hint: set VM_PPROF_ADDR to a loopback address such as '127.0.0.1:6060'

vm: profiler could not start
  requested address: 127.0.0.1:6060
  reason: address is already in use
```

Profile-process errors under `pkg/profile` are excluded until
`TODO/hardware-profile-direction.md` decides whether that feature remains,
changes shape, or is removed.

Failed managed subprocesses may attach the explicit debug artifacts planned in
`TODO/subcommand-debug-logs.md`. The error migration must preserve a structured
`debug log: <path>` field but does not itself implement subprocess capture.

An explicit debug interface may later display the stable code, operation, and
wrapped cause chain. Its flag or environment-variable spelling remains
unresolved. Normal output never displays those implementation details.

## Data model

`internal/diagnostic.Error` contains:

- a stable `Code` classification;
- one user-facing `Summary`;
- ordered `Field {Label, Value}` context;
- an optional `Hint`;
- an unrendered primary wrapped cause; and
- zero or more unrendered related causes for cleanup and rollback failures.

Single-cause diagnostics retain the existing `errors.Is`/`errors.As` behavior.
Multi-cause diagnostics expose every cause through standard Go error traversal,
with the primary failure ordered first, while rendering none of them by
default.

The initial codes are `invalid_input`, `not_found`, `conflict`,
`permission_denied`, `unavailable`, `timeout`, `corrupt`, and `internal`.
Resource-specific meaning belongs in the summary and fields rather than in a
large flat catalog of error strings. Existing domain errors may remain useful
sentinels beneath a structured diagnostic during incremental migration.

## Implementation phases

1. Add the structured diagnostic type, exact renderer tests, centralized CLI
   printing, stack subcommand validation, and stack-file vertical slice.
2. Migrate command parsing, global options, project configuration, and stack
   schema/reference/path diagnostics.
3. Migrate identifier lookup, ambiguity, ownership, lifecycle state, machine,
   image, and network conflicts.
4. Migrate image builds, artifact verification, disk/config-drive operations,
   profiles, and external executable failures.
5. Migrate QEMU/QMP, namespace networking, exports, publications, shell,
   readiness, and health-probe failures.
6. Migrate SQLite setup, migration, transaction, codec, and corrupt-state
   failures while keeping internal details out of normal output.
7. Add an explicit debug renderer, if accepted, and migrate remaining direct
   stderr writes for errors and warnings.
8. Add repository-wide enforcement, complete golden coverage, transfer the
   durable contract to docs, and remove this TODO.

Each migration phase should be a small reviewable commit with its user-facing
message table agreed before broad mechanical conversion.

## Verification strategy

- Exact-output golden tests for summaries, ordered fields, optional hints, and
  exit status.
- Cause-chain tests for `errors.Is` and `errors.As` across OS and domain errors.
- Boundary tests for not-found, permission, wrong file type, timeout,
  unavailable dependency, conflict, and corrupt-state classifications.
- Command-dispatch tests proving invalid commands perform no filesystem,
  database, network, probe, or VM runtime work.
- Redaction canaries across normal and future debug renderers.
- Inventory checks that prevent new ad hoc error printing and track unmigrated
  `errors.New`, `fmt.Errorf`, and stderr call sites without prohibiting internal
  wrapping.
- Repository verification with `go test -race ./...`, `go vet ./...`,
  `just build`, live repository-built CLI probes, and `git diff --check`.

## Acceptance criteria

- Every expected user-facing failure has a structured classification and
  deliberate message reviewed by semantic operation.
- Empty hints produce no blank or `hint:` row.
- Default output never includes a raw wrapped OS, SQLite, QEMU, Packer, or Go
  error chain.
- Original causes remain available through standard Go error inspection.
- Commands are validated before unrelated config or runtime access.
- Lower layers do not print or log errors they return.
- User-facing errors are rendered once at the command boundary with stable exit
  semantics.
- Exact-output tests cover every approved message family and verify secrets are
  absent.
- Durable user and contributor documentation replaces this plan when the
  migration is complete.

## Risks

- Overly broad codes can hide distinct remediation, while overly specific codes
  recreate the unmaintainable sentinel catalog this design avoids.
- Hiding causes without an accepted debug path can slow diagnosis of unexpected
  failures.
- Incremental migration temporarily leaves mixed old and new message styles.
- Parsing third-party error strings is brittle; adapters should prefer typed
  errors and stable exit/status data.
- Multi-cause traversal must remain deterministic so primary failures are not
  obscured by cleanup or rollback failures.
- Exact message tests can become noisy if fields are not separated from copy.

## Unresolved decisions

- Whether non-subprocess debug output needs a separate `--debug` or environment
  interface beyond the accepted `VM_SUBCOMMAND_DEBUG_DIR` artifact contract.
- Whether structured JSON diagnostics are needed and, if so, whether codes and
  field names become a public compatibility contract.
- Whether warnings use the same diagnostic structure and renderer.
- Whether a lightweight analyzer should forbid direct error writes outside the
  renderer after migration.
- Whether plugin-process diagnostics share these codes or remain a separate
  protocol contract.

## Known consumers

- Every `vm` CLI command and stack workflow.
- Image builders, QEMU/QMP adapters, network namespace operations, probes, and
  the SQLite state store.
- Examples and acceptance scripts that currently match human stderr text.
- Future machine-readable automation and support/debug workflows.
