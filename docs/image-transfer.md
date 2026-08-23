<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Local image transfer

`vm image export` and `vm image import` move immutable images between state
directories without requiring Packer on the receiving host:

```sh
vm image export <name-or-hash> --output image.vmi
vm image import image.vmi [--tag <name>] [--replace]
```

This is the explicit catalog boundary for a cross-host lab. Network pairing
joins guest Ethernet segments; it does not copy images or merge host-local
catalogs. Transfer each architecture-specific image to the matching host when
that host did not build or pull it itself.

An output path or input path of `-` streams the artifact through standard
output or standard input. A streamed export writes no status text to standard
output. File exports are published with owner-only permissions and never
overwrite an existing destination.

## Identity and versions

New artifacts use identity version 3. Their SHA-256 identity covers the disk
content digest, parent hash, QCOW virtual size, disk format, architecture, CPU
and memory defaults, network-boot behavior, SSH user, probe registration, and
the identity version. It excludes image names, local version counters,
timestamps, paths, and internal database IDs.

Every successful build still creates the next local version for its name. Two
versions with identical disk bytes and functional metadata share one hash and
one immutable stored disk. Machines continue to pin the exact local version
resolved when they are created.

Existing identity-version-1 hashes remain local migration records. Existing
identity-version-2 artifacts retain their hashes and are transferable roots.
Version-3 artifacts may be roots or QCOW children. See
[image-layering.md](image-layering.md) for the build and retention contract.

## Artifact envelope

A new `.vmi` file is a gzip-compressed tar stream containing regular files in
this exact order:

1. `manifest.json`, a strict `vm.image/v2` manifest bounded to 1 MiB.
2. One `layers/<hash>/disk.<format>` payload per immutable artifact, ordered
   from the root through the selected top layer.

The importer rejects unknown manifest fields, unsupported schema or identity
versions, malformed digests, invalid metadata, unexpected archive entries,
truncation, size disagreement, disk-digest disagreement, and identity-hash
disagreement. A layered import also rejects missing, reordered, cyclic, or
shrinking parent edges and QCOW headers that resolve outside the extracted
chain. It writes into owner-only temporary storage beneath the selected state
directory, installs missing ancestors by content hash, and publishes the local
name only after all verification succeeds.

The importer continues to accept the legacy single-disk `vm.image/v1`
envelope. New exports always use `vm.image/v2`.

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

Each new remote object is a standard OCI image manifest and config with one
`application/vnd.oci.image.layer.v1.tar+gzip` layer per immutable QCOW
artifact, ordered from root to top. Each OCI layer is a deterministic archive
of that artifact, so a registry can de-duplicate shared parents and transfer
missing blobs independently. The OCI config's neutral `io.vm.*` labels identify
the `vm.image/registry/v2` schema, top `vm` hash, and strict portable chain
manifest; ordinary OCI fields carry Linux and guest architecture. Emitted
metadata contains no author, host username, local path, Packer cache path, or
checkout path. The registry manifest digest identifies the remote object; it
is intentionally distinct from the top `vm` hash printed by pull and used by
local machines.

Push verifies the complete local chain before exporting, uploads blobs before
the manifest, and prints the published OCI manifest digest. Push and pull allow
four concurrent registry layer jobs. Pull bounds and checks the manifest,
config, every layer size, compressed digest, uncompressed layer DiffID, chain
manifest, disk digest, parent edge, functional metadata, QCOW backing
resolution, and `vm` hash before publishing a local image version. Temporary
files are owner-only beneath the selected state directory and are removed after
success or failure. Legacy one-layer registry objects using the earlier config
labels remain pull-compatible; new pushes never emit those labels.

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
