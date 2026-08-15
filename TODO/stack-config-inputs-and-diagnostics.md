# Stack configuration inputs, diagnostics, and secrets

Status: partially complete and deferred; structured literal and
`valueFrom.env` VM environment inputs are implemented and accepted for current
local/test-cluster use. First-class secret objects remain planned but are
blocked on an acceptable passkey-custody and unattended-restart design.

## Motivation

Strict literal YAML is predictable, but larger stacks need source-aware
diagnostics and reusable credentials that do not appear in stack files,
normalized output, ordinary machine inspection, or plaintext SQLite rows.

The current `valueFrom.env` contract is suitable for disposable local-cluster
credentials and is the accepted approach for the NICo tower token for now.
`stack up` resolves the value into `machine_environment`, a persistent VFAT
config drive, and `/etc/vm/environment` in the guest, so it is not protected
storage. A future first-class secret should let controller 1 and the tower
reference one named secret without duplicating its value or requiring the host
environment on every recreation.

## Scope

- Report source spans and aggregate independent validation errors.
- Validate build/bind paths, symlinks, and allowed path boundaries.
- Retain explicit literal `value` and process `valueFrom.env` inputs.
- Add versioned, state-scoped secret objects with stable names, immutable value
  versions, timestamps, and metadata-only inspection.
- Add `valueFrom.secret` for VM environment entries and allow multiple VMs to
  share one secret name.
- Encrypt secret values before SQLite persistence and authenticate their
  identity and version during decryption.
- Persist machine-to-secret-version bindings instead of resolved plaintext
  values, so existing machines remain pinned when a secret is rotated.
- Redact secret values from normalized stack output, `vm inspect`, errors,
  diagnostics, completion, and tests.
- Resolve all environment and secret references before image builds, network
  creation, config-drive creation, or other stack mutation.
- Remove standalone persistent plaintext config-drive artifacts for
  secret-bearing machines by materializing the seed only for QEMU launch.
- Preserve portable path text separately from resolved paths.

## Non-goals

- Docker Compose interpolation compatibility.
- Treating `value` or `valueFrom.env` as protected storage; they remain ordinary
  plaintext machine configuration.
- Inline secret literals in stack YAML.
- Passing secret values as CLI arguments, where they would enter shell history
  or process listings.
- A `secret reveal` command in the first release.
- Remote providers such as Vault, cloud secret managers, or Kubernetes Secrets.
- Automatic in-place rotation inside a running guest.
- Generic secret file or volume mounts in the first release; the initial
  consumer is the existing guest-environment contract.
- Protecting a secret from guest root, a privileged host process, QEMU memory,
  or configuration rendered into the guest disk. The VM must ultimately
  receive the plaintext value.
- Full guest-disk encryption or secure deletion guarantees for copy-on-write
  storage and host filesystems.
- Executing shell expressions from YAML.

## Proposed CLI

This interface is deferred until the key-custody decision below is resolved.

Secret values enter through stdin, a file, or a named process environment
variable, with exactly one source required:

```sh
printf '%s' "$NICO_E2E_TOWER_TOKEN" |
  build/bin/vm --state-dir .state secret set nico-e2e/kube-token --from-stdin

build/bin/vm --state-dir .state secret set registry/password \
  --from-env REGISTRY_PASSWORD

build/bin/vm --state-dir .state secret set lab/ca-key \
  --from-file ./ca-key.pem
```

`set` creates version 1 for a new name and increments the version for an
existing name. It does not print the value. Stdin and file input are exact
bytes; examples use `printf` rather than `echo`. Environment bindings continue
to reject NUL, carriage return, and newline bytes when the secret is consumed.

Metadata-only operations are:

```sh
vm secret list
vm secret inspect nico-e2e/kube-token
vm secret inspect nico-e2e/kube-token@2
vm secret delete nico-e2e/kube-token@2
vm secret delete nico-e2e/kube-token
vm secret delete --force nico-e2e/kube-token
```

`secret list` reports name, current version, creation/update timestamps, and
reference count. `secret inspect` reports the same metadata plus machine/env
consumers; neither command reveals ciphertext, nonce, digest, length, or value.
Deleting a name deletes all versions. Deleting `name@version` removes only that
version and moves the name to the greatest remaining version when necessary.

Deletion refuses while any selected version is bound to a machine. `--force`
follows image-deletion semantics: it stops and destroys dependent machines and
their overlays/config drives before deleting the selected secret versions. A
stack file is not a durable database consumer, so a later `stack up` fails
pre-mutation if its referenced name was deleted.

Values cannot be supplied by a positional argument, `--literal`, or a flag
value. Interactive terminal prompting is not the data path because it is hard
to automate and easy to mishandle for binary values.

## Proposed stack schema and behavior

The stack contains only a state-scoped secret name:

```yaml
vms:
  site-controller-1:
    image: nico-e2e/site-controller
    env:
      NICO_TOWER_TOKEN:
        valueFrom:
          secret: nico-e2e/kube-token

  nico-tower:
    image: nico-e2e/tower
    env:
      NICO_TOWER_TOKEN:
        valueFrom:
          secret: nico-e2e/kube-token
```

`stack validate` and `stack config` validate and preserve the reference without
opening or decrypting the secret store. `stack up` resolves every
`valueFrom.env` and `valueFrom.secret` before any build or state mutation.
Missing, unreadable, or invalid secret values identify only the VM, environment
name, secret name, and version; errors never include the value.

A name resolves to its latest version when a VM is created. The machine stores
that immutable version binding. Rotating the name does not mutate or restart an
existing VM. A later `stack up` detects that the VM is pinned to an older
version and fails with the existing recreate guidance. Until targeted stack
recreation exists, rotation is applied with `stack down` followed by `stack
up`.

Scalar strings normalize to explicit `value` entries. `value`,
`valueFrom.env`, and `valueFrom.secret` are mutually exclusive.

## Proposed data model

Migration 7 adds immutable versions, mutable names, encryption metadata, and
machine bindings:

```sql
CREATE TABLE secret_versions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    version INTEGER NOT NULL,
    key_id TEXT NOT NULL,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (name, version)
);

CREATE TABLE secret_names (
    name TEXT PRIMARY KEY,
    version_id TEXT NOT NULL REFERENCES secret_versions(id) ON DELETE RESTRICT,
    updated_at TEXT NOT NULL
);

CREATE TABLE machine_secret_environment (
    machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    env_name TEXT NOT NULL,
    secret_name TEXT NOT NULL,
    secret_version_id TEXT NOT NULL REFERENCES secret_versions(id) ON DELETE RESTRICT,
    PRIMARY KEY (machine_id, env_name)
);

CREATE TABLE secret_store_metadata (
    key_id TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    created_at TEXT NOT NULL
);
```

Existing `machine_environment` rows remain literal plaintext values; migration
does not guess which historical values were intended to be secrets. New
secret-backed variables are stored only in `machine_secret_environment`.
Machine hydration exposes a redacted reference such as
`<secret:nico-e2e/kube-token@3>` to JSON views rather than adding the decrypted
value to `domain.Machine.Env`.

Secret bytes are encrypted with AES-256-GCM using a fresh random nonce for each
version. Additional authenticated data includes a format marker, key ID,
secret ID, name, and version, preventing ciphertext from being transplanted
between records. No unkeyed value hash is stored or displayed because it would
allow equality and dictionary probing. Version IDs provide drift identity.

The encryption layer should use envelope semantics from the start, but key
custody is intentionally unresolved. A raw sidecar `.key` file, whether inside
or outside `.state`, is not an accepted default: it makes database encryption
easy to mistake for meaningful protection when the key can be copied alongside
the state.

The preferred direction to evaluate is prompting for a user passkey and using
an Argon2id-derived wrapping key around a random data-encryption key. SQLite may
store the salt, KDF parameters, and wrapped data key, but never the passkey or
an unwrapped key. This direction still needs a credible answer for daemonless
commands, unattended machine starts after host reboot, and stack automation.

## Plaintext delivery boundary

Stack resolution holds decrypted values only in short-lived in-memory maps.
Literal environment rows remain in `machine_environment`; secret values do not.

For a secret-bearing machine, `vm` builds the NoCloud seed in a private runtime
directory, starts QEMU with the seed read-only, and removes the directory entry
after QEMU has opened it. The implementation must prove that guest reboot and
QEMU reset do not require reopening the path; otherwise the seed remains only
for the running lifetime and is removed on stop. A stopped machine has no
standalone plaintext seed and rematerializes it from pinned versions on start.

Cloud-init still writes `/etc/vm/environment` with mode 0600, and first-boot
software may copy the value into other guest configuration. The guest overlay
therefore remains sensitive. Machine destruction removes the overlay and
runtime seed according to existing ownership rules, without claiming forensic
secure erasure.

Cloning a stopped machine copies its pinned secret-version bindings and
materializes a distinct seed for the clone. It never converts the values into
literal machine environment rows.

## Key-custody decision gate

Prompting the user for a passkey is the preferred direction, not yet a settled
contract. The implementation must not begin until the following lifecycle is
designed and accepted:

- read an interactive passkey from `/dev/tty`, never argv, and never persist
  the passkey itself;
- derive a wrapping key using stored Argon2id salt and parameters;
- require unlock for secret set, secret-backed machine create/start/clone, and
  forced deletion, but not metadata-only list/inspect;
- fail before stack mutation if the store cannot be unlocked;
- define how often daemonless CLI commands prompt and whether an OS keyring or
  scoped unlock agent may cache an unwrapped key;
- define unattended starts and stack automation without merely moving the
  passkey into an environment variable or adjacent file;
- define backup, recovery, passkey change, and lost-passkey behavior.

Until that contract exists, `valueFrom.env` is the supported compromise for
the disposable NICo test cluster. The caller supplies the value at `stack up`
time, for example:

```sh
NICO_E2E_TOWER_TOKEN=... ./run-control-plane.sh
```

This keeps the value out of stack YAML, but not out of SQLite, the config drive,
or the guest. That limitation is accepted for the current use case.

## Implementation phases

1. Retain YAML nodes and attach source spans.
2. Add aggregate schema/reference/path diagnostics.
3. Complete the implemented `value`/`valueFrom.env` grammar, normalization,
   runtime resolution, and pre-mutation missing-input behavior.
4. Resolve the key-custody decision gate: prototype passkey prompting and key
   wrapping, specify prompt/cache behavior, unattended restart and automation,
   recovery, and the exact protection boundary.
5. After that decision is accepted, add domain types, migration 7, versioned
   secret store operations, AES-GCM encryption, key-provider checks, and
   fresh/upgrade tests.
6. Add `vm secret set/list/inspect/delete`, completion, safe input readers,
   reference-protected deletion, and metadata-only output.
7. Add `valueFrom.secret`, pre-mutation batch resolution, immutable machine
   bindings, redacted inspection, rotation drift, clone behavior, and stack
   tests with two VMs sharing one version.
8. Replace persistent secret-bearing config drives with runtime-only delivery,
   including start/stop/restart/failure cleanup and QEMU reopen verification.
9. Only after first-class secrets are accepted, convert the NICo example from
   `valueFrom.env` to
   `valueFrom.secret: nico-e2e/kube-token`; live-accept create, deploy, rotate,
   drift refusal, recreate, non-force delete refusal, forced cleanup, and full
   teardown.

## Verification strategy

- Golden diagnostics for missing, malformed, ambiguous, locked, and corrupt
  secret references without value leakage.
- Migration tests for fresh version 7 state and upgrades from version 6,
  including preservation of existing literal environment rows.
- Cryptographic tests for unique nonces, authenticated name/version metadata,
  wrong-passkey failure, tampering, wrapped-key handling, missing-key
  fail-closed behavior, and transaction rollback.
- Lifecycle tests for interactive unlock, prompt frequency, any accepted
  unlock cache, unattended restart behavior, passkey change, and recovery.
- CLI capture tests that seed distinctive canary values and assert they never
  appear in stdout, stderr, JSON inspection, normalized YAML, completion, SQL
  text fields other than ciphertext, or failure messages.
- Concurrent `secret set`, resolve, machine registration, and deletion race
  tests equivalent to versioned-image coverage.
- Stack tests proving all references resolve before builds or mutation, two VMs
  pin the same version, rotation leaves existing VMs unchanged, and stack drift
  requests recreation.
- Delete tests proving name-versus-version behavior, non-force reference
  refusal, current-version rollback, and forced dependent overlay/config-drive
  cleanup.
- Clone and restart tests proving bindings remain references and plaintext is
  rematerialized only for launch.
- Runtime tests proving no secret-bearing config-drive path remains after QEMU
  opens it or after stop/failure, while cloud-init receives the exact value.
- Leak scans over `.state` outside the guest overlay and live process memory;
  the acceptance contract explicitly excludes plaintext intentionally written
  inside the guest disk.
- Repository validation remains `go test -race ./...`, `go vet ./...`, stack
  validation, shell syntax checks, and `git diff --check`.

## Acceptance criteria

- A secret can be created or rotated without placing its value in argv, stack
  YAML, normalized output, or ordinary CLI output.
- The accepted design stores neither a raw sidecar key nor the user's passkey;
  its interactive and unattended unlock behavior is documented and tested.
- Secret values are ciphertext in SQLite and cannot be decrypted when the
  configured key material is missing or incorrect.
- `secret list` and `secret inspect` expose metadata and consumers only.
- `stack validate` and `stack config` preserve `valueFrom.secret` without
  requiring the secret store to be unlocked.
- Missing or locked secrets fail `stack up` before any build, network, machine,
  disk, or config-drive mutation.
- Multiple VMs can share one name and pin the same immutable version without a
  duplicate plaintext database row.
- Rotation increments the version; existing machines remain pinned and a later
  stack reconciliation reports actionable drift.
- Machine inspection identifies the secret name/version but never its value.
- Secret deletion is reference-protected, and forced deletion removes dependent
  machines, overlays, publications, and config-drive/runtime artifacts first.
- A stopped secret-backed machine has no standalone plaintext config-drive
  artifact; start and clone can rematerialize from the pinned version.
- The NICo tower flow succeeds using one first-class kube-token secret shared
  by controller 1 and the tower.
- Documentation states the precise protection boundary, including guest root,
  the guest overlay, host root, process memory, and unlocked runtime state.

## Risks

- Encryption can create a false sense of security if key custody or the guest
  overlay is ignored in the threat model.
- Losing the passkey makes secret-backed stopped machines impossible to start;
  backup/restore guidance and fail-closed errors are mandatory.
- Interactive passkey prompting conflicts with unattended restart and frequent
  daemonless CLI calls unless a safe unlock mechanism is accepted.
- Secret plaintext exists transiently in Go memory and intentionally inside the
  guest; Go cannot guarantee memory zeroization.
- Runtime-only seed removal depends on QEMU holding the backing file open across
  reboot/reset and must be proven before adoption.
- Forced secret deletion is destructive and must resolve exact machine targets
  before stopping anything.
- Rotation without targeted stack recreation may require a disruptive full
  stack down/up.
- Binary/file secrets may exceed the existing 64 KiB environment contract;
  consumption validation must remain separate from object storage validation.
- Scalar coercion and path diagnostics remain independent sources of confusing
  errors if aggregated reporting is incomplete.

## Unresolved decisions

- The exact passkey input, Argon2id parameters, wrapping format, and passkey
  change flow.
- Prompt frequency and whether an OS keyring or narrowly scoped unlock agent
  may retain the unwrapped key for a session.
- How unattended `vm start`, host-reboot recovery, and automated `stack up`
  unlock the store without reducing the passkey to another adjacent secret.
- Backup and recovery behavior, including whether recovery is possible after a
  lost passkey.
- Whether any non-interactive key provider can meet the threat model. A raw
  `.key` sidecar is not accepted unless this decision is explicitly revisited.
- Whether stack schema should later add top-level secret aliases for portability
  across state stores; the first proposal references global names directly.
- Whether explicit `name@version` references should be accepted in stack YAML
  or reserved for inspection/deletion while VM creation always uses latest.
- Maximum secret-object byte size before generic file delivery exists; the
  current environment consumer remains limited to 64 KiB total encoded data.
- Whether a future targeted `stack up --recreate <vm>` should be required before
  secret rotation is considered complete.
- Whether aliases remain permanently prohibited.

## Known consumers

- `TODO/nico-e2e-lab.md` needs the shared K3s tower token first, followed by
  registry, BMC, Vault, and Keycloak credentials.
- `TODO/bmc-stack-bindings.md` needs redacted BMC credential references.
- Future storage/file-delivery work may reuse the secret store, but must define
  a separate guest mount and lifecycle contract rather than overloading
  environment variables.
