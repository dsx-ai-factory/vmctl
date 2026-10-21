<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Local image transfer

`vm image export` and `vm image import` move immutable images between state
directories without requiring Packer on the receiving host:

```sh
vm image export <name-or-hash> --output image.vmi
vm image export <name-or-hash> --flatten --output standalone.vmi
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

By default, exporting a layered QCOW2 preserves its complete immutable backing
chain. `--flatten` instead resolves and verifies that chain, converts it into
one standalone sparse QCOW2, and exports a one-layer artifact with no parent.
The derived disk retains the source virtual size, architecture, CPU and memory
defaults, network-boot behavior, SSH user, and probe configuration. Its disk
digest and parentless image identity are newly calculated, so the command
prints a different image hash without registering that derived image in the
local catalog. This also works with `--output -`; vmctl uses temporary private
storage beneath the selected state directory so the new manifest identity is
known before streaming begins.

## Identity and versions

New artifacts use identity version 5. Their SHA-256 identity covers the disk
content digest, parent hash, QCOW virtual size, disk format, architecture, CPU
model, CPU and memory defaults, network-boot behavior, SSH user, probe
registration, and the identity version. It excludes image names, local version
counters, timestamps, paths, and internal database IDs.

Every successful uncached build creates the next local version for its name.
A build-cache hit returns the existing version. Two
versions with identical disk bytes and functional metadata share one hash and
one immutable stored disk. Machines continue to pin the exact local version
resolved when they are created.

Existing identity-version-1 hashes remain local migration records. Existing
identity-version-2 artifacts retain their hashes and are transferable roots.
Version-3, version-4, and version-5 artifacts may be roots or QCOW children.
A version-5 child may retain a version-2, version-3, or version-4 parent.
Existing artifacts and cached builds keep their hashes and content digests;
there is no automatic disk rewrite. See
[image-layering.md](image-layering.md) for the build and retention contract.

### Disk content digest

New version-5 artifacts use `sha256-nz64k-v1:<hex>` for their disk content
rather than the legacy whole-file `sha256:<hex>`. This digest excludes all-zero
64 KiB logical blocks from hashing. It authenticates the file length and the
positions of nonzero blocks, so moving data or truncating a zero tail changes
the digest. Allocated zero bytes and filesystem holes are equivalent.

The exact representation hashed by SHA-256 is the concatenation of:

1. The ASCII bytes `vm.image.content/sha256-nz64k/v1` followed by one NUL byte.
2. The logical file size and block size (65536), each an unsigned 64-bit
   big-endian integer.
3. For every block containing any nonzero byte, in ascending order: its
   zero-based block index as an unsigned 64-bit big-endian integer, followed
   by the 32 raw bytes of SHA-256 of that block. The final partial block uses
   only its actual bytes, without padding.

The stored value is the algorithm label, a colon, and the lowercase hexadecimal
SHA-256 result. Verification uses filesystem data/hole extents when available
and falls back to reading the logical stream when extent queries are unsupported.
Import and publication compute the same representation while streaming bytes.
This hashes the QCOW file bytes, including its metadata; it does not interpret
guest free space or canonicalize different QCOW layouts.

Identity versions 1–4 continue to use their original whole-file SHA-256 digest.
OCI descriptors, OCI DiffIDs, and image-builder download checksums also remain
standard SHA-256. The outer image identity remains `sha256:<hex>` and includes
the versioned content digest.

State migration 40 permits identity version 5 and preserves all existing
artifact hashes, disk paths, and references. The normal migration backup is
created before upgrading existing state. Older executables cannot open the
upgraded state or import version-5 artifacts; update receivers before sharing
newly built images. Existing version-2–4 artifacts remain transferable.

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

The source provenance in a new envelope includes validated build-input
metadata when it is available on the selected image version. A normal export
and import preserve it. A flattened export clears it because the derived
parentless disk no longer represents the original layered build inputs.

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

The same immutable image chain can be stored in a Docker-compatible OCI Distribution
registry:

```sh
printf '%s' "$REGISTRY_TOKEN" |
vm image login registry.example.com --username <user> --password-stdin

vm image push <name-or-hash> registry.example.com/team/image:<tag>
vm image inspect registry.example.com/team/image:<tag>
vm image pull registry.example.com/team/image:<tag> [--tag <local-name>]
vm image pull registry.example.com/team/image # uses :latest
vm image pull registry.example.com/team/image@sha256:<manifest-digest> \
  [--tag <local-name>]
vm image logout registry.example.com
```

The nearest project configuration can supply a default registry host:

```yaml
# .vm.cfg
default-registry: registry.example.com
```

With that setting, `vm image pull team/image` resolves to
`registry.example.com/team/image:latest`. An explicit registry always wins.
Without the setting, registry hosts remain explicit and vmctl does not infer
Docker Hub. A push or pull reference without a tag or digest uses the `latest`
tag. Push refuses to move an existing remote tag to a different manifest unless
`--replace` is supplied. Pull uses the final repository component as its local
name unless `--tag` is supplied; an existing local name similarly requires
`--replace` before it advances to a different artifact.

`vm image inspect` reads only the remote OCI manifest and config. Its JSON
output includes the immutable VM output hash, OCI manifest digest, physical
blob descriptors, architecture, and build-input metadata when the image was
built by a compatible `vm`. This permits cache decisions without downloading
the image layers. Legacy registry objects remain inspectable but have no
build-input metadata.

Every new push emits the `vm.image/registry/v3` envelope in a standard OCI
image manifest and config. The strict chain manifest in the neutral `io.vm.*`
config labels records logical VM layers separately from physical OCI blobs.
The top image's validated build-input payload is stored in the
`io.vm.image.build-input` config label and is preserved by push and pull.
OCI descriptors and config DiffIDs are flat arrays ordered first from VM root
to top and then by zero-based part number. The registry manifest digest
identifies that exact transport object; it is intentionally distinct from the
top `vm` hash printed by pull and used by local machines.

The writer's immutable payload threshold is 4 GiB (4,294,967,296 bytes). A
logical disk at or below the threshold remains one deterministic whole-layer
gzip/tar blob, byte-for-byte compatible with the registry-v2 payload encoding.
A larger disk is represented by deterministic part archives containing
contiguous ranges of at most 4 GiB under
`layers/<hash>/parts/NNNNNN`. The raw payload threshold is not a compressed
blob-size promise: gzip and tar overhead can make a full part slightly larger
than 4 GiB. Decimal 4.1 GB is below 4 GiB and therefore remains whole; 4 GiB
plus any byte splits. A conforming v3 reader accepts another writer's positive
chunk size up to 4 GiB and uses the value recorded in that object rather than
its own writer default.

One registry object may contain at most 128 logical VM layers and 4,096
physical blobs. Each reconstructed logical disk is bounded at 16 TiB; the OCI
manifest and config are each bounded at 1 MiB, and a v3 compressed blob is
bounded at 4 GiB plus 64 MiB of archive overhead. Pull validates all counts,
sizes, media types, parent edges, and architecture before requesting a blob.
It then verifies each compressed descriptor digest and uncompressed DiffID,
the deterministic archive entry, reconstructed disk size and digest,
functional metadata, QCOW backing resolution, and `vm` identity before
publishing any local image.

Push and pull use one transfer-wide limit of four physical blob jobs. Parts of
one logical layer may occupy all four slots. Push also verifies independent
local layers and prepares physical blob archives with four bounded workers.
The first failure cancels queued siblings, closes active response bodies,
removes incomplete files, and prevents local publication. Transfers do not
retain partial progress between commands. Push verifies the complete local
chain before preparing and uploading blobs; registries skip payloads already
present by digest. OCI blobs are encoded directly from the managed disks.
Whole layers are checked against their recorded content digest during encoding;
split layers are checked in logical order from the prepared blobs before upload.
The emitted blobs and manifests retain the existing deterministic encoding.

Routine Go tests inject a smaller chunk policy and keep their fixtures below
1 MiB. The `oci-registry` L0 case boots a VM running the pinned official
Distribution server and exercises the legacy OCI-layer probe and a two-blob v3
round trip with small fixtures. Production-boundary coverage belongs to the
`registry-transfer` L0 case: it boots a registry VM, builds an
incompressible raw layer of exactly 4 GiB + 1 byte through `vm image build`,
asserts that the remote v3 object contains one logical layer and two physical
blobs, then pulls it through the CLI and verifies the original image identity.

Temporary files are owner-only beneath the selected state directory and are
removed after success or failure. Push retains the existing managed disks and
prepared compressed OCI blobs. Pull stages compressed blobs and decoded sparse
disks, then publishes the decoded chain directly. These transfers avoid
compressing and unpacking an intermediate local `.vmi` archive. A legacy
registry object already containing a VMI is downloaded and decoded once.

Reserve space for all compressed blobs during push. During pull, reserve space
for compressed blobs, extracted disks, and new immutable copies that may coexist
until transfer cleanup. For incompressible data, this is approximately one
payload of additional space for push, or up to three for pull including the
newly installed images, plus filesystem and archive headroom. Sparse disk
allocation and reuse of existing immutable artifacts can reduce these totals.

New clients continue to pull legacy `vm.image/v1` registry objects and
`vm.image/registry/v2` chain objects. Older clients cannot pull v3 objects. A
v3 push to a tag currently selecting the same VM through v2 is still a
different manifest and requires `--replace` once; unchanged whole-layer blobs
are reused, and a retained v2 manifest digest remains pullable. Emitted
metadata contains no author, host username, local path, Packer cache path, or
checkout path.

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
