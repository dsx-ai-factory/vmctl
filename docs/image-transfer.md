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
