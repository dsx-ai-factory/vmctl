# Transfer and pull VM images

Status: proposed; not implemented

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
- Preserve tags as explicit operator choices rather than silently replacing a
  destination tag.
- Verify size, digest, format version, and metadata before publishing an import.
- Keep all disk copying and registration behind the `vm image` command family.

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
transports. The artifact envelope contains a format version, image hash,
virtual size, disk digest, creation metadata, and the immutable disk payload.
Remote references initially use one documented transport and authentication
contract; transport credentials never enter the artifact or SQLite state.

Imported content creates the normal image-version rows only after verification
and atomic placement. A conflicting hash with different bytes is rejected. A
conflicting tag requires an explicit replacement flag or a different tag.

## Implementation phases

1. Specify and test the versioned artifact envelope, digest rules, limits, and
   deterministic metadata encoding.
2. Add atomic local `image export` and `image import`, including stdin/stdout
   streaming and collision handling.
3. Select one remote transport and add `image push` and `image pull` using the
   same verified artifact stream.
4. Add interrupted-transfer cleanup, progress output, structured diagnostics,
   and end-to-end transfer verification between two clean state directories.
5. Document the accepted contract, update implementation status, and remove
   this TODO.

## Verification strategy

- Round-trip an image between isolated state directories and compare its hash,
  disk digest, virtual size, metadata, and boot behavior.
- Corrupt headers, metadata, payload bytes, and truncated streams and assert
  that no image version or partial final disk is published.
- Exercise stdin/stdout streaming without contaminating artifact bytes with
  progress or diagnostics.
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

## Risks

- VM disks are large, so buffering, free-space checks, sparse-file handling,
  cancellation, and progress reporting materially affect usability.
- Archive parsing and decompression require strict size and path validation.
- Registry or object-store authentication can broaden configuration and secret
  handling beyond the local CLI's current contract.
- Format choices may constrain future signatures, compression, and additional
  disk formats.

## Unresolved decisions

- Should the first remote transport be OCI registries, SSH streams, or object
  storage?
- Should compression be mandatory, optional, or selected automatically from
  source disk characteristics?
- Do artifacts carry optional signatures in v1, and which trust roots verify
  them?
- Should `image pull` support resumable range requests in its first delivery?
- Which explicit flag authorizes moving an existing destination tag?
