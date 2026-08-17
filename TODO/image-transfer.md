# Local and OCI registry image transfer

Status: partially complete; local file and stream export/import are implemented
and live-accepted. OCI registry login, push, and pull are planned.

## Motivation

A prepared host can run VMs but cannot join a multi-host workflow until it has
a locally built image. Requiring every runtime host to install Packer and repeat
an image build is slow and produces avoidable drift. Local `.vmi` transfer
solves manual copying, but operators should also be able to publish and retrieve
the same verified artifacts through Docker-compatible registries they already
operate.

## Scope

- Retain export and import of an immutable image version and its metadata as one
  streamable, checksummed `.vmi` artifact.
- Authenticate to OCI Distribution registries through `vm image login` and
  remove stored credentials through `vm image logout`.
- Push and pull `.vmi` artifacts through Docker-compatible registries without
  changing their `vm` content identity.
- Support explicit remote tags for publishing and tags or OCI manifest digests
  for retrieval.
- Preserve local tags as explicit operator choices rather than silently moving
  a local or remote tag.
- Verify OCI descriptor digests and sizes as well as the embedded `.vmi` size,
  digest, format version, and metadata before publishing a pull locally.
- Keep all disk copying, registry traffic, and local registration behind the
  `vm image` command family.
- Keep credentials out of command arguments, `.vmi` artifacts, SQLite state,
  diagnostics, debug artifacts, and ordinary output.
- Continue to allow multiple local name versions to reference one immutable
  artifact when a rebuild, import, or pull produces identical content.

## Non-goals

- Implementing or operating a registry server.
- General-purpose container image build, push, pull, or package management.
- Treating VM images as runnable Linux container images.
- Live migration or copying a running machine's writable disk.
- Synchronizing the state database or automatically distributing stack images.
- Registry-side retention, replication, garbage collection, or authorization
  policy.
- Multi-platform OCI indexes, referrers, signatures, and attestations in the
  first delivery.
- Trusting registry TLS or OCI descriptor verification as a substitute for
  verification of the `.vmi` artifact itself.

## Proposed CLI and data model

The implemented local interface remains:

```sh
vm image export <name-or-hash> --output image.vmi
vm image import image.vmi [--tag <local-name>] [--replace]
```

OCI registry operations add:

```sh
printf '%s' "$REGISTRY_TOKEN" |
  vm image login registry.example.com --username <user> --password-stdin
vm image logout registry.example.com

vm image push <name-or-hash> registry.example.com/team/image:<remote-tag>
vm image push <name-or-hash> registry.example.com/team/image:<remote-tag> --replace
vm image pull registry.example.com/team/image:<remote-tag> [--tag <local-name>] [--replace]
vm image pull registry.example.com/team/image@sha256:<oci-manifest-digest> [--tag <local-name>] [--replace]
```

`login` may prompt for a username and secret only when both input and the
controlling terminal make that safe. Automated use supplies the secret through
`--password-stdin`; there is no password flag or positional password. Registry
credentials are user-scoped rather than state-database objects. The client
uses a credential-provider boundary compatible with native Docker credential
helpers where available. The selected fallback and its security properties
must be documented before implementation. `logout` removes only the selected
registry credential.

Remote references use the OCI Distribution reference grammar. Push requires an
explicit registry, repository, and tag. It refuses to move an existing remote
tag to different content unless `--replace` is supplied. Pull requires an
explicit tag or manifest digest; it does not assume `latest`. Without `--tag`,
pull derives the local name from the final repository component and never uses
the remote tag as an implicit local replacement. Existing local-name conflict
behavior matches `image import`: identical content is idempotent, different
content requires `--replace`, and replacement creates a new local version.

Each published artifact uses an OCI image manifest for compatibility with
Docker registries. The manifest has one small, canonical `vm` config descriptor
and exactly one layer containing the byte-for-byte `.vmi` stream. Versioned
vendor media types distinguish both descriptors from container root filesystems.
The config records the `.vmi` schema version, `vm` artifact hash, architecture,
and layer media type; values duplicated inside the `.vmi` manifest must agree.
The OCI manifest digest identifies the registry object, while the `vm` hash
continues to identify functional disk content and runtime metadata. Commands
print the immutable digest or hash needed to identify their result; progress is
written only to stderr.

The local artifact hash remains calculated from the canonical identity document
described in `docs/image-transfer.md`: it covers disk content and functional
boot/runtime metadata while excluding names, version counters, timestamps,
paths, and internal database identifiers. Pull downloads into owner-only
temporary storage under the selected state directory, verifies every layer of
identity, and creates normal artifact and image-version rows only after atomic
placement. Registry references and credentials are not added to SQLite in the
first delivery; remote source reference and OCI digest may be retained only as
non-identity provenance if a later schema explicitly needs them.

## Implementation phases

1. Preserve the completed identity-v2, `.vmi`, local export/import, and
   deduplicated artifact-storage contracts as the transport foundation.
2. Specify canonical OCI config and manifest documents, vendor media types,
   reference parsing, tag replacement behavior, and the distinction between
   OCI manifest digests and `vm` artifact hashes.
3. Add an OCI Distribution client boundary supporting HTTPS, registry auth
   challenges, bounded uploads/downloads, cancellation, and test doubles; do
   not shell out to Docker, Packer, or lower-level VM tooling.
4. Add `image login` and `image logout`, credential-helper integration, safe
   terminal/stdin handling, redaction, and exact diagnostics for authentication
   and credential-storage failures.
5. Add `image push`, including local verification before upload, blob-existence
   checks, cross-repository-safe blob upload, explicit remote-tag collision
   handling, progress on stderr, and final manifest-digest output.
6. Add `image pull`, including manifest and media-type validation, digest and
   size verification during download, `.vmi` verification, atomic local
   publication, retries, and interruption cleanup.
7. Run authenticated and anonymous acceptance tests against a disposable
   Docker-compatible registry, document the accepted contract, update
   `docs/implementation-status.md`, and remove this TODO.

## Verification strategy

- Round-trip an image through an actual disposable OCI registry and two clean
  state directories; compare its `vm` hash, disk digest, virtual size,
  metadata, and boot behavior.
- Exercise anonymous pulls, basic/bearer challenge flows, token credentials,
  successful logout, expired credentials, denied repositories, and secret
  redaction with exact diagnostic-output tests.
- Assert that secrets supplied through stdin never appear in argv, stdout,
  stderr, SQLite, `.vmi` or OCI metadata, subprocess debug artifacts, or test
  failure output.
- Verify push of an existing blob, idempotent repeat push, remote tag conflict,
  explicit replacement, unknown media types, missing layers, oversized
  descriptors, corrupt blobs, manifest/config disagreement, and digest-pinned
  pulls.
- Interrupt uploads and downloads at each publication boundary and confirm no
  visible local image, corrupt final artifact, or misleading remote tag remains;
  retry the operation successfully.
- Confirm that pull progress and diagnostics never contaminate artifact bytes
  or machine-readable stdout.
- Exercise repository names with ports and nested paths and reject ambiguous,
  tagless, invalid, or insecure references with deterministic diagnostics.
- Launch the pulled image exclusively through the repository-built `vm` CLI.

## Acceptance criteria

- An operator can log in and push a local `vm` image to a supported
  Docker-compatible registry without invoking Docker or copying artifact files.
- A host with no build tooling can log in when required, pull that image, and
  launch it through `vm` with the original content identity intact.
- A digest-pinned pull retrieves exactly the requested OCI manifest, and every
  pull rejects corruption or metadata disagreement before local registration.
- Existing local and remote tags are never moved implicitly; repeated transfer
  of identical content is idempotent.
- Interrupted operations leave no visible partial local image and can be
  retried safely.
- Credentials and tokens do not enter process arguments, SQLite, artifacts,
  normal output, diagnostics, or debug capture.
- The supported registry authentication, TLS, media-type, size-limit, and tag
  replacement contracts are documented and covered by acceptance tests.

## Risks

- VM disks are large, so registry upload protocols, retry behavior, free-space
  checks, sparse-file expansion, cancellation, and progress reporting materially
  affect usability.
- Registry implementations differ in accepted media types, authentication
  challenges, redirects, blob mounting, upload cleanup, and tag mutability.
- A preflight tag check cannot make replacement atomic on registries without a
  conditional manifest-write facility; concurrent publishers can race.
- Archive parsing and decompression require strict size and path validation
  even after OCI descriptor verification succeeds.
- Credential fallback storage may be weaker than a platform keyring, and
  helper behavior varies across headless development hosts.
- Existing identity-v1 artifacts must remain resolvable and exportable without
  renaming backing paths or breaking machine overlays.

## Unresolved decisions

- Which Docker credential helpers and config locations are supported, and does
  login fail or use an owner-only auth-file fallback when no helper is present?
- Which exact vendor media-type names and OCI manifest annotations are stable
  enough to publish as the first external contract?
- Should Docker Hub shorthand be accepted, or should the first version require
  an explicit registry host for deterministic references and diagnostics?
- Which maximum config, manifest, and `.vmi` sizes are enforced before and
  during download?
- Are custom certificate authorities supported only through the system trust
  store, and is plaintext HTTP intentionally unsupported in the first version?
- Should remote source reference and OCI digest become inspectable local
  provenance in a later state migration?
- Should resumable pulls, multi-platform indexes, signatures, or attestations
  follow as separate independently deliverable plans?
