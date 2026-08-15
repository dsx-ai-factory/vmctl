# Transfer and pull VM images

Status: partially complete; local file and stream export/import are implemented
and live-accepted. First-class cross-host transport and remote image storage are
explicitly deferred.

## Motivation

A prepared host can run VMs but cannot join a multi-host workflow until it has
a locally built image. Requiring every runtime host to install Packer and repeat
an image build is slow, produces avoidable drift, and prevents `vm` from moving
its own artifacts between hosts without lower-level filesystem workarounds.

## Scope

- Export an immutable image version and its `vm` metadata as one streamable,
  checksummed artifact.
- Import that artifact into another state directory without changing its
  content identity.
- Pull and push the same artifact format through a supported remote transport.
- Store and retrieve `.vmi` artifacts through an explicitly configured remote
  image store without changing their content identity.
- Preserve tags as explicit operator choices rather than silently replacing a
  destination tag.
- Verify size, digest, format version, and metadata before publishing an import.
- Keep all disk copying and registration behind the `vm image` command family.
- Make the exported image hash genuinely content-addressed: it covers disk
  content and functional boot/runtime metadata, but excludes names, version
  counters, timestamps, paths, and internal database identifiers.
- Allow multiple local name versions to reference one immutable artifact when
  a rebuild or import produces identical content.

## Non-goals

- Live migration or copying a running machine's writable disk.
- Synchronizing the entire state database between hosts.
- Inventing a general-purpose container registry or package manager.
- Automatically distributing images as part of stack pairing.
- Trusting transport security as a substitute for artifact verification.

## Proposed CLI and data model

```sh
vm image export <tag-or-hash> --output image.vmi
vm image import image.vmi [--tag <name>]
vm image push <tag-or-hash> <reference>
vm image pull <reference> [--tag <name>]
```

`--output -` and an input of `-` support streaming between operator-selected
transports. Version 1 is a gzip-compressed `.vmi` stream containing a strict,
bounded manifest followed by exactly one disk payload. The manifest contains
the artifact schema and identity versions, image hash, disk byte size and
digest, disk format, architecture, hardware defaults, boot behavior, SSH user,
probe registration, source name/version/timestamp provenance, and the immutable
disk payload description. It contains no portable UUID.

The artifact hash is calculated from a canonical identity document containing
the identity-schema version, disk content digest, disk format, architecture,
CPU and memory defaults, network-boot behavior, SSH user, and probe
registration. Source name, local version, source and import timestamps, local
paths, and internal database IDs are excluded. Consequently, identical
rebuilds increment the name's version while sharing one hash and stored disk.

The importing host allocates the destination name's next local version and
records the import time as that version's displayed creation timestamp. Source
name, version, and timestamp remain artifact provenance only. With no `--tag`,
import uses the source name. An existing destination name fails without
mutation unless `--replace` is supplied; replacement adds the next version and
advances the name without deleting history.

Remote references initially use one documented transport and authentication
contract; transport credentials never enter the artifact or SQLite state.

Imported content creates the normal artifact and image-version rows only after
verification and atomic placement. Re-importing the same hash as the current
version of the same name is an idempotent success. A conflicting hash with
different bytes or metadata is rejected. A conflicting name requires
`--replace` or a different `--tag`; `--replace` never overwrites a version.

Artifact storage and name history are normalized conceptually as:

```text
image_artifacts(hash, disk path, disk digest, format, architecture, defaults,
                probes, identity version)
image_versions(internal id, name, version, artifact hash, created timestamp)
image_tags(name, current version)
```

Internal IDs remain local implementation details and do not enter the artifact
or its hash. Name deletion removes all versions of that name and reclaims only
artifacts no longer referenced by another version or machine. Hash deletion
selects the shared artifact and therefore every name version that references
it, subject to the existing dependent-machine refusal/force behavior.

## Implementation phases

1. Normalize immutable artifact storage from local name/version history and add
   a versioned, canonical content-identity calculation without rewriting
   already-published legacy hashes.
2. Specify and test the gzip-compressed versioned artifact envelope, digest
   rules, limits, strict entry set, and deterministic metadata encoding.
3. Add atomic local `image export` and `image import`, including stdin/stdout
   streaming, `--replace`, collision handling, owner-only temporary files, and
   interruption cleanup.
4. Select one remote transport and add `image push` and `image pull` using the
   same verified artifact stream.
5. Define remote-storage naming, authentication, retention, immutability,
   collision, and garbage-collection behavior without turning local SQLite
   state into a distributed database.
6. Add remote interrupted-transfer cleanup, progress output, structured
   diagnostics, and end-to-end transfer verification between two clean state
   directories.
7. Document the accepted contract, update implementation status, and remove
   this TODO.

## Verification strategy

- Round-trip an image between isolated state directories and compare its hash,
  disk digest, virtual size, metadata, and boot behavior.
- Corrupt headers, metadata, payload bytes, and truncated streams and assert
  that no image version or partial final disk is published.
- Exercise stdin/stdout streaming without contaminating artifact bytes with
  progress or diagnostics.
- Rebuild identical input twice and assert two local versions share one hash
  and one immutable disk artifact.
- Import under a new name and verify the destination receives a local version
  and timestamp without changing the artifact hash.
- Verify tag collision, duplicate content, retry, cancellation, and remote
  authentication failures with exact diagnostic-output tests.
- Run a two-host acceptance test where the destination launches the imported or
  pulled image exclusively through `vm`.

## Acceptance criteria

- A host with no build tooling can receive a `vm` image and launch it through
  the CLI.
- Export/import and push/pull preserve immutable content identity and reject
  corruption before registration.
- Interrupted operations leave no visible image version and can be retried.
- Normal output never exposes credentials or writes progress into a streamed
  artifact.
- Existing destination tags are never moved implicitly.
- Artifact hashes contain no name, timestamp, path, or internal identifier.

## Risks

- VM disks are large, so buffering, free-space checks, sparse-file handling,
  cancellation, and progress reporting materially affect usability.
- Archive parsing and decompression require strict size and path validation.
- Registry or object-store authentication can broaden configuration and secret
  handling beyond the local CLI's current contract.
- The initial gzip stream favors portability and sparse-zero compression over
  resumability or random access; format evolution must remain explicit.
- Existing published hashes use the legacy identity calculation. They must
  remain resolvable and exportable without renaming backing paths or breaking
  machine overlays while new artifacts use the content-addressed identity.

## Unresolved decisions

- Should the first remote transport be OCI registries, SSH streams, or object
  storage?
- Is remote storage a conventional OCI/object store, a `vm`-specific service,
  or only a client-side convention over existing storage?
- How are remote names, immutable hashes, retention, and garbage collection
  represented without making a remote mutable tag authoritative over local
  version history?
- Do artifacts carry optional signatures in v1, and which trust roots verify
  them?
- Should `image pull` support resumable range requests in its first delivery?
- Should a later command expose source provenance and local import timestamps
  separately from the current concise image listing?
