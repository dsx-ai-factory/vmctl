# Local image transfer

`vm image export` and `vm image import` move immutable images between state
directories without requiring Packer on the receiving host:

```sh
vm image export <name-or-hash> --output image.vmi
vm image import image.vmi [--tag <name>] [--replace]
```

An output path or input path of `-` streams the artifact through standard
output or standard input. A streamed export writes no status text to standard
output. File exports are published with owner-only permissions and never
overwrite an existing destination.

## Identity and versions

New artifacts use identity version 2. Their SHA-256 identity covers the disk
content digest, disk format, architecture, CPU and memory defaults,
network-boot behavior, SSH user, probe registration, and the identity version.
It excludes image names, local version counters, timestamps, paths, and
internal database IDs.

Every successful build still creates the next local version for its name. Two
versions with identical disk bytes and functional metadata share one hash and
one immutable stored disk. Machines continue to pin the exact local version
resolved when they are created.

Existing identity-version-1 hashes and backing paths remain unchanged. They
can be exported when they are managed, SHA-256-addressed artifacts. Legacy
external registrations must be rebuilt before transfer.

## Artifact envelope

A `.vmi` file is a gzip-compressed tar stream containing exactly two regular
files in order:

1. `manifest.json`, a strict `vm.image/v1` manifest bounded to 1 MiB.
2. One `disk.<format>` payload matching the manifest's exact name and size.

The importer rejects unknown manifest fields, unsupported schema or identity
versions, malformed digests, invalid metadata, unexpected archive entries,
truncation, size disagreement, disk-digest disagreement, and identity-hash
disagreement. It writes into owner-only temporary storage beneath the selected
state directory and publishes catalog state only after all verification
succeeds.

## Import naming

Without `--tag`, import uses the source name recorded as provenance in the
manifest. The receiving host allocates version numbers locally and records the
import time as the new version's displayed creation timestamp; source name,
version, and timestamp do not affect identity.

Importing the artifact already selected by a name is idempotent. If the name
currently selects a different hash, import stops without mutation unless
`--replace` is present. Replacement adds the next version and advances the
name; it does not overwrite or delete history.

Different names and versions may reference the same artifact. Deleting a name
removes all versions of that name and reclaims only artifacts no longer
referenced. Deleting by hash selects every name version backed by that shared
artifact, subject to the ordinary dependent-machine refusal and `--force`
rules.

Image transfer preserves the guest disk exactly, including authorized SSH keys
or other host-specific guest configuration baked into it. A receiving host can
launch the image without build tooling, but interactive access still requires
an identity the guest already trusts or an image-provided first-boot mechanism
that installs a receiving-host identity. Registry transfer does not rewrite the
guest filesystem.

## OCI registries

The same `.vmi` stream can be stored in a Docker-compatible OCI Distribution
registry:

```sh
printf '%s' "$REGISTRY_TOKEN" |
  vm image login registry.example.com --username <user> --password-stdin

vm image push <name-or-hash> registry.example.com/team/image:<tag>
vm image pull registry.example.com/team/image:<tag> [--tag <local-name>]
vm image pull registry.example.com/team/image@sha256:<manifest-digest> \
  [--tag <local-name>]
vm image logout registry.example.com
```

Registry hosts, push tags, and pull tags or digests are always explicit. The
client does not infer Docker Hub or `latest`. Push refuses to move an existing
remote tag to a different manifest unless `--replace` is supplied. Pull uses
the final repository component as its local name unless `--tag` is supplied;
an existing local name similarly requires `--replace` before it advances to a
different artifact.

Each remote object is a standard OCI image manifest and config with exactly one
`application/vnd.oci.image.layer.v1.tar+gzip` layer. That layer is the exact
`.vmi` byte stream, allowing broad Docker-registry compatibility while `vm`
retains its stricter internal identity contract. The OCI config identifies the
`vm.image/v1` schema, `vm` hash, and guest architecture. The registry manifest
digest identifies the remote object; it is intentionally distinct from the
`vm` hash printed by pull and used by local machines.

Push verifies the local image before exporting, uploads blobs before the
manifest, and prints the published OCI manifest digest. Pull bounds and checks
the manifest, config, layer size, compressed digest, uncompressed layer DiffID,
embedded `.vmi` manifest, disk digest, functional metadata, and `vm` hash before
publishing a local image version. Temporary files are owner-only beneath the
selected state directory and are removed after success or failure.

Registry credentials supplied to `vm image login` are stored outside SQLite in
`${XDG_CONFIG_HOME:-$HOME/.config}/vm/registry-auth.json`, with owner-only file
and directory permissions. The file is protected by filesystem permissions,
not encryption. If no `vm` credential exists for a registry, the client also
uses the standard Docker or Podman credential configuration and configured
credential helpers. `vm image logout` removes only the credential stored by
`vm`; it does not modify Docker or Podman configuration. Login records a
credential without probing repository permissions, which are checked by the
subsequent push or pull.

HTTPS is required for remote registries. Plain HTTP is accepted only for an
explicit loopback registry, supporting local integration and development.
Progress messages go to stderr; successful push and pull identifiers go to
stdout. Registry errors and debug artifacts never render credential values.
