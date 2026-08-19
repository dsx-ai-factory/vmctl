# Show image size in image listings

Status: planned; managed image artifact byte size is already persisted as
`Image.SizeBytes`, but the human image listing does not display it.

Priority: LOW

## Motivation

`vm image list` currently shows hash, name, version, creation time, and whether
the version is current. Users cannot see the relative storage size of images
without locating and inspecting internal artifact files.

Add a size column so users can quickly identify large image versions and make
better deletion and pruning decisions. The value must have an unambiguous
meaning because qcow2 images have distinct artifact length, allocated host
blocks, and virtual guest capacity.

## Scope

- Add a `SIZE` column to the ordinary `vm image list` and `vm images` table.
- Use the persisted `Image.SizeBytes` value for managed image versions.
- Define the displayed value as the immutable disk artifact's byte length, not
  its virtual capacity or current allocated filesystem blocks.
- Format known sizes consistently in a compact human-readable form while
  retaining deterministic output.
- Display an explicit unknown value for legacy image records whose size was not
  recorded.
- Preserve existing ordering, current-version selection, and quiet output.
- Add exact-output tests covering known, zero-length, unknown, and differently
  scaled sizes.
- Document the size definition where image listing and storage behavior are
  described.

## Non-goals

- Reporting writable machine-overlay sizes or total storage used by machines.
- Calculating qcow2 virtual capacity, compression ratio, or filesystem free
  space in the first version.
- Running QEMU image inspection commands during a list operation.
- Walking the state directory or summing shared artifacts on every listing.
- Changing image identity, content hashing, import/export manifests, pruning,
  or deletion behavior.
- Adding sorting or filtering by size in the initial change.
- Changing `-q` or `--quiet`, which must continue printing only image hashes.

## Proposed CLI and data model

The existing command remains unchanged:

```text
vm image list
vm images
vm image list --quiet
```

The human table gains one column:

```text
HASH          NAME             VERSION  SIZE     CREATED               CURRENT
0123456789ab  example/worker   3        2.6 GiB  2026-08-17T12:00:00Z  yes
```

`SIZE` represents `Image.SizeBytes`, the byte length captured when the managed
artifact was published or imported. It does not represent the virtual disk
capacity visible to the guest. Human output should use one documented IEC unit
formatter and stable precision. A missing legacy value should render as `-`;
an explicitly known empty artifact, if valid, should render as `0 B`.

No schema change is expected because `size_bytes` is already stored with image
versions and is included in transfer manifests. The implementation must verify
whether zero currently means unknown for any legacy migration; if known zero
cannot be distinguished from missing data, the data model needs an explicit
presence representation or a deterministic legacy policy before rendering.

## Implementation phases

1. Audit every image publication, import, migration, and legacy registration
   path to establish when `SizeBytes` is populated and what zero means.
2. Define or reuse a deterministic IEC byte formatter with boundary behavior
   for bytes through multi-terabyte artifacts.
3. Add the `SIZE` column to the human listing without changing quiet output,
   row order, or the meaning of existing columns.
4. Add exact-output CLI tests and lower-level formatter tests, including unit
   boundaries and unknown legacy records.
5. Document that listed size is artifact byte length and not qcow2 virtual or
   allocated size.
6. Record the accepted behavior and verification requirements in the image
   contract, and remove this TODO in the completing change.

## Verification strategy

- Test byte formatting at zero, unit boundaries, rounding boundaries, and the
  largest supported artifact size.
- Add exact table-output tests with multiple image names and versions to verify
  column alignment, ordering, current markers, and deterministic timestamps.
- Verify `vm image list -q` and `--quiet` remain byte-for-byte unchanged.
- Publish a managed image and confirm the displayed size equals its persisted
  `SizeBytes` value.
- Import a `.vmi` artifact and confirm the listed size matches the verified
  manifest disk size.
- Exercise a migrated legacy record and confirm it displays the approved
  unknown representation without reading an arbitrary path during listing.
- Verify missing or corrupted artifact files continue to follow existing
  integrity-check boundaries rather than causing ordinary listing to perform
  new filesystem validation.
- Run the normal Go tests, race tests, static analysis, and `git diff --check`.

## Acceptance criteria

- Ordinary image listings include a clearly labeled, deterministic `SIZE`
  column for every version.
- The documented size is the immutable artifact byte length stored in
  `SizeBytes`.
- Known sizes are human-readable and unknown legacy sizes are visibly distinct
  from a known `0 B` artifact.
- Listing performs no QEMU inspection, directory walk, content rehash, or other
  expensive size discovery.
- Quiet output, image ordering, current-version markers, and all existing
  lifecycle behavior remain unchanged.
- Exact-output tests lock the approved header, spacing, units, and unknown
  rendering.
- Durable behavior is documented, accepted verification is recorded, and this
  TODO is removed in the completing change.

## Risks

- Users may interpret artifact length as virtual disk capacity or actual host
  blocks consumed by a sparse qcow2 file.
- A coarse formatter can make nearby image versions look identical, while too
  much precision makes the table noisy.
- Treating every zero as unknown could misreport a valid empty test artifact;
  treating it as known could misreport migrated legacy state.
- Adding a column may affect scripts that incorrectly parse the human table
  instead of using quiet output.
- Re-statting files during listing would introduce races and user-facing errors
  that do not exist when reading persisted metadata alone.

## Unresolved decisions

- Which IEC precision and rounding rules should the table use?
- Should the `SIZE` column appear before or after `CREATED`?
- Does any supported legacy state require a schema-level distinction between
  unknown size and a known zero-byte artifact?
- Should a future structured list format expose artifact bytes, virtual bytes,
  and allocated bytes as separate fields?
- Should `vm image inspect` eventually report qcow2 virtual capacity and sparse
  allocation independently from this list column?
- Is a shared byte formatter already appropriate for future machine disk and
  transfer output, or should this remain local until another consumer exists?
